package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type queuePolicyPlatform struct {
	*attentionRecordingPlatform
	cards chan *Card
}

func (*queuePolicyPlatform) SupportsCardForms() bool { return true }
func (*queuePolicyPlatform) QueueReplyContext(_, _, message string) (any, error) {
	return message, nil
}
func (p *queuePolicyPlatform) ReplyCard(_ context.Context, _ any, card *Card) error {
	p.cards <- card
	return nil
}
func (p *queuePolicyPlatform) SendCard(ctx context.Context, rc any, card *Card) error {
	return p.ReplyCard(ctx, rc, card)
}

func newQueuePolicyFixture(t *testing.T, cfg AttentionNotifyCfg, agent Agent) (*Engine, *queuePolicyPlatform, queueItem) {
	t.Helper()
	p := &queuePolicyPlatform{attentionRecordingPlatform: &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}, cards: make(chan *Card, 30)}
	if agent == nil {
		agent = &cujAgent{}
	}
	e := NewEngine("queue-policy", agent, []Platform{p}, "", LangEnglish)
	e.SetAttentionNotify(cfg)
	e.SetStreamPreviewCfg(StreamPreviewCfg{})
	e.SetReplyFooterEnabled(false)
	e.markPlatformReady(p)
	t.Cleanup(func() { _ = e.Stop() })
	v := testQueueItem(1)
	v.Conversation = e.sessions.GetOrCreateActive(v.Session).ID
	v.Total, v.Claim, v.Agent = 3, "run", agent.Name()
	v.WorkDir = e.commandWorkDir(agent, v.message(nil))
	e.queue.items = []queueItem{v}
	return e, p, v
}

func TestSessionQueuePolicyPauseConditions(t *testing.T) {
	for _, condition := range []string{queuePauseError, queuePauseSuccess, queuePauseNever} {
		for _, result := range []int32{queueSucceeded, queueFailed, 0, queueNotSent} {
			t.Run(fmt.Sprintf("%s/%d", condition, result), func(t *testing.T) {
				v := testQueueItem(1)
				v.Total, v.Claim, v.PauseOn = 5, "run", condition
				q := sessionQueue{items: []queueItem{v}}
				finished, err := q.finishTurn(v.ID, result)
				require.NoError(t, err)
				require.True(t, finished.Found)
				require.Len(t, q.items, 1)
				row := q.items[0]
				paused := result == 0 || result == queueNotSent || result == queueFailed && condition == queuePauseError || result == queueSucceeded && condition == queuePauseSuccess
				require.Equal(t, paused, row.Paused)
				require.Equal(t, result == 0, row.Uncertain)
				done, failed := 0, 0
				if result == queueSucceeded || result == queueFailed {
					done = 1
				}
				if result == queueFailed {
					failed = 1
				}
				require.Equal(t, done, row.Done)
				require.Equal(t, failed, row.Failed)
				require.Empty(t, row.Claim)
				require.Equal(t, paused, finished.Paused)
			})
		}
	}
	for _, result := range []int32{queueSucceeded, queueFailed} {
		v := testQueueItem(1)
		v.Claim, v.PauseOn = "run", queuePauseSuccess
		q := sessionQueue{items: []queueItem{v}}
		finished, err := q.finishTurn(v.ID, result)
		require.NoError(t, err)
		require.True(t, finished.Completed)
		require.False(t, finished.Paused, "there are no remaining runs to pause")
		require.Equal(t, 1, finished.Item.Done)
		if result == queueFailed {
			require.Equal(t, 1, finished.Item.Failed)
		}
		require.Empty(t, q.items)
	}
}

func TestSessionQueuePolicyCompletionEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		event    Event
		response string
		want     int32
	}{
		{"normal", Event{Type: EventResult, Done: true, Content: "Finished"}, "Finished", queueSucceeded},
		{"streamed", Event{Type: EventResult, Done: true}, "Streamed final reply", queueSucceeded},
		{"empty", Event{Type: EventResult, Done: true}, "", 0},
		{"whitespace", Event{Type: EventResult, Done: true}, " \n\t", 0},
		{"no_reply", Event{Type: EventResult, Done: true, Content: "NO_REPLY"}, "progress text", 0},
		{"synthetic", Event{Type: EventResult, Done: true, Synthetic: true}, "Looks successful", 0},
		{"nonterminal", Event{Type: EventResult}, "partial", 0},
		{"text_is_not_completion", Event{Type: EventText, Done: true}, "partial", 0},
		{"cancelled", Event{Type: EventResult, Done: true, Error: context.Canceled}, "partial", 0},
		{"error_field", Event{Type: EventResult, Done: true, Error: errors.New("failed")}, "partial", queueFailed},
		{"api_error_text", Event{Type: EventResult, Done: true}, " \u274c API Error: unavailable", queueFailed},
		{"error_text", Event{Type: EventResult, Done: true}, "ERROR: unavailable", queueFailed},
		{"chinese_error", Event{Type: EventResult, Done: true}, "\u9519\u8bef\uff1a unavailable", queueFailed},
		{"final_error_over_progress", Event{Type: EventResult, Done: true, Content: "API Error: unavailable"}, "Working... API Error: unavailable", queueFailed},
		{"quoted_error", Event{Type: EventResult, Done: true}, "The test checks an error: example", queueSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, queueCompletionOutcome(tc.event, tc.response))
		})
	}
	st := &interactiveState{queueReceipt: &sessionQueueReceipt{}}
	st.queueReceipt.result.Store(queueFailed)
	st.recordQueueCompletion(Event{Type: EventResult, Done: true, Synthetic: true}, "done")
	require.Zero(t, st.queueReceipt.result.Load())
	st.queueReceipt.result.Store(queueFailed)
	st.recordQueueFailure(Event{Synthetic: true}, nil)
	require.Zero(t, st.queueReceipt.result.Load())
}

func TestSessionQueuePolicySettingsAtomicAndLegacy(t *testing.T) {
	v := testQueueItem(1)
	for _, condition := range []string{queuePauseError, queuePauseSuccess, queuePauseNever} {
		f := map[string]string{"count": "8", "interval": "5s", "pause_on": condition}
		require.True(t, applyQueueSettings(&v, "times", f, time.Now()))
		require.Equal(t, condition, v.pauseCondition())
		require.Equal(t, 8, v.Total)
		require.Equal(t, 5*time.Second, v.Interval)
	}
	for legacy, condition := range map[string]string{"pause": queuePauseError, "continue": queuePauseNever} {
		require.True(t, applyQueueSettings(&v, "times", map[string]string{"count": "8", "failure": legacy}, time.Now()))
		require.Equal(t, condition, v.pauseCondition())
	}
	before := v
	require.False(t, applyQueueSettings(&v, "times", map[string]string{"count": "9", "pause_on": "invalid"}, time.Now()))
	require.Equal(t, before, v)
	fields := map[string]string{"notify_mode": "custom", "notify_events": "failed,succeeded", "mention_mode": "custom", "mention_events": "succeeded"}
	require.True(t, applyQueueNotifications(&v, fields, true))
	require.Equal(t, queueNoticeFailed|queueNoticeSucceeded, v.Notifications.Message.Events)
	require.Equal(t, queueNoticeSucceeded, v.Notifications.Mention.Events)
	before = v
	fields["mention_events"] = "succeeded,invalid"
	require.False(t, applyQueueNotifications(&v, fields, true))
	require.Equal(t, before, v)
	require.False(t, applyQueueNotifications(&v, nil, true))
	require.True(t, applyQueueNotifications(&v, nil, false))
	require.Equal(t, before, v)
	delete(fields, "notify_mode")
	require.False(t, applyQueueNotifications(&v, fields, false))
	for _, mode := range []string{"inherit", "off", "custom"} {
		require.True(t, applyQueueNotifications(&v, map[string]string{"notify_mode": mode, "mention_mode": mode}, true))
		require.Zero(t, v.Notifications.Message.Events)
	}
}

func TestSessionQueuePolicyRestartAndMalformedStorage(t *testing.T) {
	dir := t.TempDir()
	open := func() *Engine {
		e := newTestEngine()
		e.SetDataDir(dir)
		t.Cleanup(e.cancel)
		return e
	}
	e := open()
	require.NoError(t, e.loadSessionQueue())
	v := testQueueItem(1)
	v.Total, v.Continue = 5, true
	require.NoError(t, os.MkdirAll(filepath.Dir(e.queue.path), 0700))
	legacy, err := json.Marshal([]queueItem{v})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(e.queue.path, legacy, 0600))
	e = open()
	require.NoError(t, e.loadSessionQueue())
	require.Equal(t, queuePauseNever, e.queue.items[0].pauseCondition())
	v = e.queue.items[0]
	v.PauseOn = queuePauseSuccess
	v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeSucceeded | queueNoticeFailed}
	v.Notifications.Mention = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeSucceeded}
	require.Empty(t, e.queue.change(v.queueScope, e.queue.view(v.queueScope), []queueItem{v}))
	ok, err := e.queue.claim(v, "run")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, e.queue.finish(v.ID, queueSucceeded))
	reloaded := open()
	require.NoError(t, reloaded.loadSessionQueue())
	row := reloaded.queue.items[0]
	require.True(t, row.Paused)
	require.Equal(t, 1, row.Done)
	require.Equal(t, v.Notifications, row.Notifications)
	row.PauseOn = "invalid"
	bad, err := json.Marshal(queueDiskState{Version: 1, Items: []queueItem{row}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(e.queue.path, bad, 0600))
	require.Error(t, open().loadSessionQueue())
	unchanged, err := os.ReadFile(e.queue.path)
	require.NoError(t, err)
	require.Equal(t, bad, unchanged)
}

func TestSessionQueuePolicyNotificationMatrix(t *testing.T) {
	for _, global := range []bool{false, true} {
		for _, messageMode := range []string{"", queueNoticeOff, queueNoticeCustom} {
			for _, mentionMode := range []string{"", queueNoticeOff, queueNoticeCustom} {
				for _, result := range []int32{queueSucceeded, queueFailed} {
					t.Run(fmt.Sprintf("%t/%s/%s/%d", global, messageMode, mentionMode, result), func(t *testing.T) {
						cfg := DefaultAttentionNotifyCfg()
						cfg.Enabled = global
						e, p, v := newQueuePolicyFixture(t, cfg, nil)
						v.Notifications.Message = queueNoticeSelection{Mode: messageMode, Events: queueNoticeSucceeded | queueNoticeFailed}
						v.Notifications.Mention = queueNoticeSelection{Mode: mentionMode, Events: queueNoticeSucceeded}
						e.queue.items = []queueItem{v}
						receipt := v.message("work").queueReceipt
						receipt.result.Store(result)
						n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: v.Actor, currentUserName: "Owner", queueReceipt: receipt}, "work", time.Now())
						n.finish(result == queueSucceeded, false)
						wantSend := messageMode == queueNoticeCustom || messageMode == "" && global
						wantMention := wantSend && (mentionMode == "" || mentionMode == queueNoticeCustom && result == queueSucceeded)
						if wantMention {
							require.Len(t, p.getNotifications(), 1)
							require.Equal(t, v.Actor, p.getNotifications()[0].userID)
							require.Empty(t, p.getSent())
						} else if wantSend {
							require.Empty(t, p.getNotifications())
							require.Len(t, p.getSent(), 1)
						} else {
							require.Empty(t, p.getNotifications())
							require.Empty(t, p.getSent())
						}
						// A second terminal notification is never sent.
						n.finish(result == queueSucceeded, false)
						require.LessOrEqual(t, len(p.getSent())+len(p.getNotifications()), 1)
					})
				}
			}
		}
	}
}

func TestSessionQueuePolicyNoticeRechecksLiveSettings(t *testing.T) {
	for _, change := range []string{"message", "mention", "scope"} {
		t.Run(change, func(t *testing.T) {
			cfg := DefaultAttentionNotifyCfg()
			e, p, v := newQueuePolicyFixture(t, cfg, nil)
			v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeSucceeded}
			v.Notifications.Mention = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeSucceeded}
			e.queue.items = []queueItem{v}
			receipt := v.message("work").queueReceipt
			receipt.result.Store(queueSucceeded)
			n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: v.Actor, queueReceipt: receipt}, "work", time.Now())
			n.workCard = func(context.Context) (string, error) {
				e.queue.mu.Lock()
				defer e.queue.mu.Unlock()
				switch change {
				case "message":
					e.queue.items[0].Notifications.Message.Mode = queueNoticeOff
				case "mention":
					e.queue.items[0].Notifications.Mention.Mode = queueNoticeOff
				case "scope":
					e.queue.items[0].Actor = "other"
				}
				return "work link", nil
			}
			n.finish(true, false)
			require.Empty(t, p.getNotifications())
			if change == "mention" {
				require.Len(t, p.getSent(), 1)
			} else {
				require.Empty(t, p.getSent())
			}
		})
	}
}

func TestSessionQueuePolicyNoticeFailureNeverRetriesWork(t *testing.T) {
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	e, p, v := newQueuePolicyFixture(t, cfg, nil)
	p.notifyError = errors.New("uncertain delivery")
	receipt := v.message("work").queueReceipt
	receipt.result.Store(queueSucceeded)
	n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: v.Actor, queueReceipt: receipt}, "work", time.Now())
	n.finish(true, false)
	require.Len(t, p.getNotifications(), 1)
	require.Empty(t, p.getSent(), "no second plain-text fallback after an uncertain send")
	require.Equal(t, queueSucceeded, receipt.result.Load())
	require.NoError(t, e.queue.finish(v.ID, receipt.result.Load()))
	require.Equal(t, 1, e.queue.items[0].Done)
	require.False(t, e.queue.items[0].Paused)
}

func TestSessionQueuePolicyLifecycleAndScope(t *testing.T) {
	cfg := DefaultAttentionNotifyCfg()
	cfg.MentionUser = false
	e, p, v := newQueuePolicyFixture(t, cfg, nil)
	v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeAll}
	v.Notifications.Mention = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticeSucceeded | queueNoticeCompleted}
	e.queue.items = []queueItem{v}
	e.sendQueueLifecycle(p, "original", v, queueNoticeAdmitted, "queued", false)
	e.notifyQueueRunStarted(v.message("original").queueReceipt, p, "original")
	require.Len(t, p.getSent(), 2)
	v.PauseOn = queuePauseSuccess
	e.queue.items = []queueItem{v}
	finished, err := e.queue.finishTurn(v.ID, queueSucceeded)
	require.NoError(t, err)
	e.notifyQueueFinished(p, "original", finished, queueSucceeded)
	require.Len(t, p.getSent(), 3)
	require.Empty(t, p.getNotifications())
	row := e.queue.items[0]
	row.Paused, row.Claim, row.Total = false, "run", 2
	e.queue.items = []queueItem{row}
	finished, err = e.queue.finishTurn(v.ID, queueFailed)
	require.NoError(t, err)
	e.notifyQueueFinished(p, "original", finished, queueFailed)
	require.Len(t, p.getNotifications(), 1)
	require.Contains(t, p.getNotifications()[0].text, "1 failed", "finished does not mean all runs succeeded")
	e.sessions.NewSession(v.Session, "other")
	e.notifyQueueFinished(p, "original", finished, queueFailed)
	require.Len(t, p.getNotifications(), 1, "never notify in a switched conversation")
}

func TestSessionQueuePolicyPauseNoticeTiming(t *testing.T) {
	for _, claim := range []string{"", "run"} {
		t.Run("claim="+claim, func(t *testing.T) {
			e, p, v := newQueuePolicyFixture(t, DefaultAttentionNotifyCfg(), nil)
			v.Claim, v.PauseOn = claim, queuePauseNever
			v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticePaused}
			v.Notifications.Mention.Mode = queueNoticeOff
			e.queue.items = []queueItem{v}
			card, reason := e.queueAction(v.queueScope, e.queue.view(v.queueScope), strings.Fields("pause "+v.ref()), &CardFormSubmission{})
			require.Empty(t, reason)
			require.NotNil(t, card, "command feedback remains immediate")
			if claim == "run" {
				require.Never(t, func() bool { return len(p.getSent()) != 0 }, 100*time.Millisecond, 5*time.Millisecond,
					"a running task must settle before its proactive pause notice")
				finished, err := e.queue.finishTurn(v.ID, queueSucceeded)
				require.NoError(t, err)
				require.False(t, finished.Paused, "the manual pause was already persisted")
				require.True(t, finished.Item.Paused)
				e.notifyQueueFinished(p, "original", finished, queueSucceeded)
			}
			require.Eventually(t, func() bool { return len(p.getSent()) == 1 }, time.Second, 5*time.Millisecond)
			require.Contains(t, p.getSent()[0], "paused")
			require.Empty(t, p.getNotifications())
		})
	}
}

func TestSessionQueuePolicyPauseNoticeForSafetyHold(t *testing.T) {
	for _, result := range []int32{queueSucceeded, queueFailed} {
		for _, completed := range []bool{false, true} {
			t.Run(fmt.Sprintf("result=%d/completed=%t", result, completed), func(t *testing.T) {
				e, p, v := newQueuePolicyFixture(t, DefaultAttentionNotifyCfg(), nil)
				v.Paused, v.ContextHold, v.PauseOn = true, true, queuePauseNever
				if completed {
					v.Total = 1
				}
				v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeCustom, Events: queueNoticePaused | queueNoticeCompleted}
				v.Notifications.Mention.Mode = queueNoticeOff
				e.queue.items = []queueItem{v}
				finished, err := e.queue.finishTurn(v.ID, result)
				require.NoError(t, err)
				require.Equal(t, completed, finished.Completed)
				require.False(t, finished.Paused, "a protection hold was already persisted")
				e.notifyQueueFinished(p, "original", finished, result)
				text := e.i18n.Tf(qNoticeTaskPaused, 1, v.Total)
				if completed {
					text = e.i18n.Tf(qNoticeTaskCompleted, 1, v.Total, finished.Item.Failed)
				}
				require.Equal(t, []string{text}, p.getSent(), "settlement emits exactly one lifecycle notice")
				require.Empty(t, p.getNotifications())
			})
		}
	}
}

func TestSessionQueuePolicyRuntimeUnknownAndErrorText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []Event
		done   int
		failed int
	}{
		{"empty", []Event{{Type: EventResult, Done: true}}, 0, 0},
		{"synthetic", []Event{{Type: EventResult, Done: true, Synthetic: true, Content: "done"}}, 0, 0},
		{"cancelled", []Event{{Type: EventError, Error: context.Canceled}}, 0, 0},
		{"error_text", []Event{{Type: EventText, Content: "Working..."}, {Type: EventResult, Done: true, Content: "API Error: unavailable"}}, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			as := newCUJAgentSession()
			as.pendingEvents = tc.events
			cfg := DefaultAttentionNotifyCfg()
			cfg.Enabled = true
			e, p, v := newQueuePolicyFixture(t, cfg, &controllableAgent{nextSession: as})
			v.Claim, v.PauseOn = "", queuePauseSuccess
			v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeOff}
			e.queue.items = []queueItem{v}
			e.tryQueueTurn(v)
			require.Eventually(t, func() bool {
				rows := e.queue.view(v.queueScope)
				return len(rows) == 1 && rows[0].Claim == "" && len(as.getSentPrompts()) == 1 && !e.sessions.FindByID(v.Conversation).Busy()
			}, 3*time.Second, 5*time.Millisecond)
			row := e.queue.view(v.queueScope)[0]
			require.Equal(t, tc.done, row.Done)
			require.Equal(t, tc.failed, row.Failed)
			require.Equal(t, tc.done == 0, row.Uncertain)
			require.Equal(t, tc.done == 0, row.Paused)
			require.Empty(t, p.getNotifications())
			if tc.done > 0 {
				require.Contains(t, strings.Join(p.getSent(), "\n"), "API Error", "normal Agent output is not muted")
			}
		})
	}
}

type queuePolicyDetachedPlatform struct{ *queuePolicyPlatform }

func (*queuePolicyDetachedPlatform) DetachCardFormReply(any) any { return "detached-original-route" }

func TestSessionQueuePolicyCreationNoticeDetachedAndIdempotent(t *testing.T) {
	e, base, v := newQueuePolicyFixture(t, DefaultAttentionNotifyCfg(), nil)
	e.queue.items = nil
	p := &queuePolicyDetachedPlatform{queuePolicyPlatform: base}
	msg := &Message{SessionKey: v.Session, Platform: v.Platform, UserID: v.Actor, MessageID: "creation-card", ReplyCtx: "form-callback"}
	card, reason := e.queueCreationAction(p, msg, []string{"add"})
	require.Empty(t, reason)
	form := providerFormFromCard(t, card)
	require.Empty(t, p.getNotifications())
	msg.Form = &CardFormSubmission{ID: form.ID, Values: map[string]string{
		"prompt": "original task", "count": "2", "interval": "0", "pause_on": "success", "delay": "idle", "state": "paused",
		"notify_mode": "custom", "notify_events": "admitted", "mention_mode": "custom", "mention_events": "admitted",
	}}
	args := strings.Fields(strings.TrimPrefix(form.Submit.Value, "cmd:/queue "))
	_, reason = e.queueCreationAction(p, msg, args)
	require.Empty(t, reason)
	require.Eventually(t, func() bool { return len(p.getNotifications()) == 1 }, time.Second, 5*time.Millisecond)
	require.Equal(t, "detached-original-route", p.getNotifications()[0].replyCtx)
	require.Equal(t, v.Actor, p.getNotifications()[0].userID)
	_, reason = e.queueCreationAction(p, msg, args)
	require.Empty(t, reason)
	require.Len(t, p.getNotifications(), 1)
	require.Len(t, e.queue.view(v.queueScope), 1)
	require.Empty(t, e.sessions.FindByID(v.Conversation).GetHistory(20))
}

func TestSessionQueuePolicySettingsWriteFailureDoesNotPublish(t *testing.T) {
	e, p, v := newQueuePolicyFixture(t, DefaultAttentionNotifyCfg(), nil)
	file := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(file, []byte("blocked"), 0600))
	e.queue.path = filepath.Join(file, "queue.json")
	_, reason := e.queueAction(v.queueScope, e.queue.view(v.queueScope), strings.Fields("notify-save "+v.ref()), &CardFormSubmission{ID: v.Revision,
		Values: map[string]string{"notify_mode": "custom", "notify_events": "paused,succeeded", "mention_mode": "custom", "mention_events": "succeeded"}})
	require.Equal(t, qWriteError, reason)
	require.Equal(t, v, e.queue.view(v.queueScope)[0])
	require.Empty(t, p.getNotifications())
	require.Empty(t, p.getSent())
}

func TestSessionQueuePolicyInheritedDurationAndEmptyCustomSelection(t *testing.T) {
	for _, mode := range []string{"", queueNoticeCustom} {
		for _, events := range []queueNoticeEvent{0, queueNoticeSucceeded} {
			cfg := DefaultAttentionNotifyCfg()
			cfg.Enabled, cfg.MinDuration = true, time.Hour
			e, p, v := newQueuePolicyFixture(t, cfg, nil)
			v.Notifications.Message = queueNoticeSelection{Mode: mode, Events: events}
			v.Notifications.Mention.Mode = queueNoticeOff
			e.queue.items = []queueItem{v}
			receipt := v.message("work").queueReceipt
			receipt.result.Store(queueSucceeded)
			n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: v.Actor, queueReceipt: receipt}, "work", time.Now())
			n.finish(true, false)
			if mode == queueNoticeCustom && events == queueNoticeSucceeded {
				require.Len(t, p.getSent(), 1, "explicit child settings override the parent's duration gate")
			} else {
				require.Empty(t, p.getSent())
			}
			require.Empty(t, p.getNotifications())
		}
	}
	e, p, v := newQueuePolicyFixture(t, DefaultAttentionNotifyCfg(), nil)
	finished, err := e.queue.finishTurn(v.ID, 0)
	require.NoError(t, err)
	e.notifyQueueFinished(p, "original", finished, 0)
	require.Equal(t, []string{e.i18n.T(qUnknown)}, p.getSent())
	require.Empty(t, p.getNotifications(), "the inherited unknown-result notice remains plain")
}
