package core

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type queuePolicyManualSession struct{ *cujAgentSession }

func (s *queuePolicyManualSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sentPrompts = append(s.sentPrompts, prompt)
	s.mu.Unlock()
	return nil
}

func queuePolicyCommand(t *testing.T, e *Engine, p *queuePolicyPlatform, v queueItem, command string, form *CardFormSubmission) *Card {
	t.Helper()
	e.ReceiveMessage(p, &Message{Platform: v.Platform, SessionKey: v.Session, UserID: v.Actor, MessageID: "controls",
		Content: command, Form: form, ReplyCtx: "controls"})
	select {
	case card := <-p.cards:
		return card
	case <-time.After(time.Second):
		t.Fatalf("no card for %s; messages: %v", command, p.getSent())
		return nil
	}
}

func TestSessionQueuePolicyEditDuringRunAndStaleScope(t *testing.T) {
	as := &queuePolicyManualSession{cujAgentSession: newCUJAgentSession()}
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	e, p, v := newQueuePolicyFixture(t, cfg, &controllableAgent{nextSession: as})
	v.Claim = ""
	e.queue.items = []queueItem{v}
	e.tryQueueTurn(v)
	require.Eventually(t, func() bool { return len(as.getSentPrompts()) == 1 }, time.Second, 5*time.Millisecond)
	running := e.queue.view(v.queueScope)[0]
	card := queuePolicyCommand(t, e, p, v, "/queue count "+running.ref(), &CardFormSubmission{})
	form := providerFormFromCard(t, card)
	require.Equal(t, "pause_on", form.Fields[2].Name)
	queuePolicyCommand(t, e, p, v, strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID,
		Values: map[string]string{"count": "5", "interval": "0", "pause_on": queuePauseSuccess}})
	current := e.queue.view(v.queueScope)[0]
	require.Equal(t, "run", current.Claim)
	require.Equal(t, 5, current.Total)
	require.Equal(t, queuePauseSuccess, current.pauseCondition())
	card = queuePolicyCommand(t, e, p, v, "/queue notify "+current.ref(), &CardFormSubmission{})
	form = providerFormFromCard(t, card)
	queuePolicyCommand(t, e, p, v, strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID,
		Values: map[string]string{"notify_mode": "off", "mention_mode": "custom", "mention_events": "succeeded"}})
	_, reason := e.queueAction(v.queueScope, e.queue.view(v.queueScope), strings.Fields("notify-save "+current.ref()), &CardFormSubmission{ID: form.ID})
	require.Equal(t, qStale, reason)
	wrong := v.queueScope
	wrong.Actor = "another-owner"
	_, reason = e.queueAction(wrong, e.queue.view(wrong), strings.Fields("notify "+current.ref()), &CardFormSubmission{})
	require.Equal(t, qStale, reason)
	as.events <- Event{Type: EventResult, Done: true, Content: "Finished the original task."}
	require.Eventually(t, func() bool {
		rows := e.queue.view(v.queueScope)
		return len(rows) == 1 && rows[0].Paused && rows[0].Done == 1 && rows[0].Claim == "" && !e.sessions.FindByID(v.Conversation).Busy()
	}, 3*time.Second, 5*time.Millisecond)
	require.Empty(t, p.getNotifications(), "mention selection cannot bypass disabled messages")
	require.Contains(t, strings.Join(p.getSent(), "\n"), "Finished the original task.")
	require.Len(t, as.getSentPrompts(), 1)
	require.Equal(t, v.Conversation, e.sessions.ActiveSessionID(v.Session))
}

type queuePolicySequenceSession struct{ *cujAgentSession }

func (s *queuePolicySequenceSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sentPrompts = append(s.sentPrompts, prompt)
	count := len(s.sentPrompts)
	s.mu.Unlock()
	if count == 1 {
		s.events <- Event{Type: EventError, Error: errors.New("temporary execution failure")}
	} else {
		s.events <- Event{Type: EventResult, Done: true, Content: "Finished the requested work."}
	}
	return nil
}

func TestCUJ_QP1_PauseAfterSuccessAndIndependentQueueNotifications(t *testing.T) {
	as := &queuePolicySequenceSession{cujAgentSession: newCUJAgentSession()}
	cfg := DefaultAttentionNotifyCfg()
	e, p, scope := newQueuePolicyFixture(t, cfg, &controllableAgent{nextSession: as})
	e.queue.items = nil
	require.NoError(t, e.Start())
	creation := queuePolicyCommand(t, e, p, scope, "/queue add", &CardFormSubmission{})
	form := providerFormFromCard(t, creation)
	require.Empty(t, e.queue.view(scope.queueScope))
	require.Empty(t, as.getSentPrompts())
	queuePolicyCommand(t, e, p, scope, strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID,
		Values: map[string]string{"prompt": "Run the original request", "count": "5", "interval": "0", "pause_on": "success", "delay": "idle", "state": "paused",
			"notify_mode": "custom", "notify_events": "failed,succeeded", "mention_mode": "custom", "mention_events": "succeeded"}})
	v := e.queue.view(scope.queueScope)[0]
	require.Empty(t, as.getSentPrompts(), "the paused creation must not execute")
	queuePolicyCommand(t, e, p, v, "/queue resume "+v.ref(), &CardFormSubmission{})
	require.Eventually(t, func() bool {
		rows := e.queue.view(v.queueScope)
		return len(rows) == 1 && rows[0].Done == 2 && rows[0].Paused && rows[0].Claim == "" && !e.sessions.FindByID(v.Conversation).Busy()
	}, 4*time.Second, 5*time.Millisecond)
	v = e.queue.view(v.queueScope)[0]
	require.Equal(t, 1, v.Failed)
	require.Equal(t, 5, v.Total)
	require.Len(t, as.getSentPrompts(), 2, "one failure then success, never a third automatic run")
	require.Eventually(t, func() bool { return len(p.getNotifications()) == 1 }, time.Second, 5*time.Millisecond)
	require.Contains(t, p.getNotifications()[0].text, "succeeded: 2/5")
	require.Equal(t, v.Actor, p.getNotifications()[0].userID)
	require.Contains(t, strings.Join(p.getSent(), "\n"), "failed: 1/5")
	card := queuePolicyCommand(t, e, p, v, "/queue", nil)
	require.Contains(t, card.RenderText(), "2/5")
	require.Contains(t, card.RenderText(), e.i18n.T(qPaused))
	native := e.sessions.FindByID(v.Conversation).GetAgentSessionID()
	card = queuePolicyCommand(t, e, p, v, "/queue notify "+v.ref(), &CardFormSubmission{})
	form = providerFormFromCard(t, card)
	queuePolicyCommand(t, e, p, v, strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID,
		Values: map[string]string{"notify_mode": "off", "mention_mode": "off"}})
	v = e.queue.view(v.queueScope)[0]
	queuePolicyCommand(t, e, p, v, "/queue resume "+v.ref(), &CardFormSubmission{})
	require.Eventually(t, func() bool {
		rows := e.queue.view(v.queueScope)
		return len(rows) == 1 && rows[0].Done == 3 && rows[0].Paused && rows[0].Claim == "" && !e.sessions.FindByID(v.Conversation).Busy()
	}, 3*time.Second, 5*time.Millisecond)
	require.Len(t, p.getNotifications(), 1, "queue messages are off, normal replies still arrive")
	require.Len(t, as.getSentPrompts(), 3)
	require.Equal(t, v.Conversation, e.sessions.ActiveSessionID(v.Session))
	require.Equal(t, native, e.sessions.FindByID(v.Conversation).GetAgentSessionID())
	require.NotContains(t, strings.Join(as.getSentPrompts(), "\n"), "notify_mode")
	require.NotContains(t, strings.Join(as.getSentPrompts(), "\n"), "pause_on")
}

func TestSessionQueuePolicyOffPreservesPermissionInteraction(t *testing.T) {
	as := &queuePolicyManualSession{cujAgentSession: newCUJAgentSession()}
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	e, p, v := newQueuePolicyFixture(t, cfg, &controllableAgent{nextSession: as})
	v.Claim, v.Total = "", 1
	v.Notifications.Message = queueNoticeSelection{Mode: queueNoticeOff}
	v.Notifications.Mention = queueNoticeSelection{Mode: queueNoticeOff}
	e.queue.items = []queueItem{v}
	e.tryQueueTurn(v)
	require.Eventually(t, func() bool { return len(as.getSentPrompts()) == 1 }, time.Second, 5*time.Millisecond)
	as.events <- Event{Type: EventPermissionRequest, RequestID: "queue-permission", ToolName: "Bash"}
	require.Eventually(t, func() bool { return len(p.getNotifications()) == 1 }, time.Second, 5*time.Millisecond)
	require.Contains(t, p.getNotifications()[0].text, "Bash")
	resolvePendingPermission(t, e, v.Key)
	as.events <- Event{Type: EventResult, Done: true, Content: "Permission was handled; work finished."}
	require.Eventually(t, func() bool {
		return len(e.queue.view(v.queueScope)) == 0 && !e.sessions.FindByID(v.Conversation).Busy()
	}, 3*time.Second, 5*time.Millisecond)
	require.Len(t, p.getNotifications(), 1)
	require.Contains(t, strings.Join(p.getSent(), "\n"), "work finished")
}

func TestSessionQueuePolicyDoesNotLeakToBackgroundOrManualTurns(t *testing.T) {
	as := &queuePolicyManualSession{cujAgentSession: newCUJAgentSession()}
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	e, p, v := newQueuePolicyFixture(t, cfg, &controllableAgent{nextSession: as})
	v.Claim, v.Total = "", 1
	v.Notifications.Message.Mode = queueNoticeOff
	e.queue.items = []queueItem{v}
	e.tryQueueTurn(v)
	require.Eventually(t, func() bool { return len(as.getSentPrompts()) == 1 }, time.Second, 5*time.Millisecond)
	as.events <- Event{Type: EventResult, Done: true, Content: "Queued work completed."}
	session := e.sessions.FindByID(v.Conversation)
	require.Eventually(t, func() bool { return len(e.queue.view(v.queueScope)) == 0 && !session.Busy() }, 3*time.Second, 5*time.Millisecond)
	require.Empty(t, p.getNotifications())
	e.interactiveMu.Lock()
	state := e.interactiveStates[v.Key]
	e.interactiveMu.Unlock()
	require.NotNil(t, state)
	e.startUnsolicitedReader(state, session, e.sessions, v.Key, "")
	as.events <- Event{Type: EventResult, Done: true, Content: "Background task completed."}
	require.Eventually(t, func() bool { return len(p.getNotifications()) == 1 }, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, v.Actor, p.getNotifications()[0].userID)
	require.Contains(t, strings.Join(p.getSent(), "\n"), "Background task completed.")
	require.Len(t, as.getSentPrompts(), 1, "a background update cannot replay queued work")
	e.ReceiveMessage(p, &Message{Platform: v.Platform, SessionKey: v.Session, UserID: "manual-user", UserName: "Manual user",
		MessageID: "manual-after-queue", Content: "Handle this separate manual request", ReplyCtx: "manual-route"})
	require.Eventually(t, func() bool { return len(as.getSentPrompts()) == 2 }, time.Second, 5*time.Millisecond)
	as.events <- Event{Type: EventResult, Done: true, Content: "Manual request completed."}
	require.Eventually(t, func() bool { return len(p.getNotifications()) == 2 && !session.Busy() }, 3*time.Second, 5*time.Millisecond)
	require.Equal(t, "manual-user", p.getNotifications()[1].userID)
	require.Equal(t, "manual-route", p.getNotifications()[1].replyCtx)
	require.Empty(t, e.queue.view(v.queueScope))
	require.Equal(t, v.Conversation, e.sessions.ActiveSessionID(v.Session))
}
