package core

import (
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func TestScheduledAttentionRestoresOwner(t *testing.T) {
	for _, kind := range []string{"timer", "cron"} {
		for _, mode := range []string{"reuse", "new_per_run"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				e, p := newHeartbeatAttentionEngine(t, &cujAgent{nextSessionEvents: []Event{
					{Type: EventToolUse, RequestID: "q", ToolName: "AskUserQuestion"},
					{Type: EventToolUse, RequestID: "q", ToolName: "AskUserQuestion"},
					{Type: EventResult, Done: true, Content: "Work complete."},
				}})
				const key = "test:owner"
				var err error
				if kind == "timer" {
					err = e.ExecuteTimerJob(&TimerJob{ID: "one", SessionKey: key, SessionMode: mode, Prompt: "Continue."})
				} else {
					err = e.ExecuteCronJob(&CronJob{ID: "one", SessionKey: key, SessionMode: mode, Prompt: "Continue."})
				}
				if err != nil {
					t.Fatal(err)
				}
				got := p.getNotifications()
				if len(got) != 2 {
					t.Fatalf("want one question and one completion, got %+v", got)
				}
				for i, msg := range []MsgKey{MsgAttentionBlockedQuestion, MsgAttentionTurnComplete} {
					if got[i].replyCtx != key || got[i].userID != "ou_owner" || got[i].userName != "Owner" || got[i].text != e.i18n.T(msg) {
						t.Errorf("wrong scheduled alert %d: %+v", i, got[i])
					}
				}
			})
		}
	}
}

func TestScheduledAttentionAmbiguousOwnerNeverMentions(t *testing.T) {
	for _, withError := range []bool{true, false} {
		e, p := newHeartbeatAttentionEngine(t, &cujAgent{nextSessionEvents: []Event{
			{Type: EventToolUse, RequestID: "ask", ToolName: "request_user_input"},
			{Type: EventError, Error: errors.New("worker stopped")},
		}})
		if withError {
			p.recipientErr = errors.New("shared chat")
		} else {
			p.recipient = ""
		}
		if err := e.ExecuteTimerJob(&TimerJob{ID: "shared", SessionKey: "test:shared", Prompt: "Resume."}); err != nil {
			t.Fatal(err)
		}
		if got := p.getNotifications(); len(got) != 0 {
			t.Errorf("ambiguous recipient was mentioned: %+v", got)
		}
		for _, msg := range []MsgKey{MsgAttentionBlockedQuestion, MsgAttentionTurnFailed} {
			if heartbeatPlainNoticeCount(p, e.i18n.T(msg)) != 1 {
				t.Errorf("expected one plain %s, got %v", msg, p.getSent())
			}
		}
	}
}

func TestScheduledAttentionPermissionAndFailure(t *testing.T) {
	s := newAttentionControlledSession()
	e, p := newHeartbeatAttentionEngine(t, &attentionControlledAgent{session: s})
	const key = "test:attention"
	done := make(chan error, 1)
	go func() { done <- e.ExecuteTimerJob(&TimerJob{ID: "approval", SessionKey: key, Prompt: "Continue."}) }()
	waitAttentionSend(t, s, "")
	s.events <- Event{Type: EventPermissionRequest, RequestID: "read", ToolName: "Read"}
	waitForAttention(t, &p.attentionRecordingPlatform, 1)
	resolvePendingPermission(t, e, key)
	s.events <- Event{Type: EventError, Error: errors.New("worker stopped")}
	waitHeartbeatDone(t, done)
	got := p.getNotifications()
	if len(got) != 2 || got[0].text != e.attentionBlockedPermissionText("Read") || got[1].text != e.i18n.T(MsgAttentionTurnFailed) {
		t.Fatalf("expected permission then failure, got %+v", got)
	}
	for _, notice := range got {
		if notice.userID != "ou_owner" || notice.replyCtx != key {
			t.Errorf("wrong scheduled recipient: %+v", notice)
		}
	}
}

func TestScheduledAttentionHonorsNotificationSettings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   AttentionNotifyCfg
		mute  bool
		plain int
	}{
		{"disabled", AttentionNotifyCfg{}, false, 0},
		{"muted", AttentionNotifyCfg{Enabled: true, OnTurnComplete: true, MentionUser: true}, true, 0},
		{"short", AttentionNotifyCfg{Enabled: true, OnTurnComplete: true, MentionUser: true, MinDuration: time.Hour}, false, 0},
		{"plain", AttentionNotifyCfg{Enabled: true, OnTurnComplete: true}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := newHeartbeatAttentionEngine(t, &cujAgent{nextSessionEvents: []Event{{Type: EventResult, Done: true, Content: "Done."}}})
			e.SetAttentionNotify(tc.cfg)
			if err := e.ExecuteCronJob(&CronJob{ID: "settings", SessionKey: "test:owner", Prompt: "Continue.", Mute: tc.mute}); err != nil {
				t.Fatal(err)
			}
			if len(p.getNotifications()) != 0 || heartbeatPlainNoticeCount(p, e.i18n.T(MsgAttentionTurnComplete)) != tc.plain {
				t.Fatalf("unexpected notices: %+v, sent: %v", p.getNotifications(), p.getSent())
			}
		})
	}
}

func TestScheduledAttentionLogsAreScopedAndRedacted(t *testing.T) {
	logFile, err := os.CreateTemp(t.TempDir(), "attention-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := logFile.Close(); err != nil {
			t.Error(err)
		}
	}()
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logFile, nil)))
	defer slog.SetDefault(old)
	for _, shared := range []bool{false, true} {
		e, p := newHeartbeatAttentionEngine(t, &cujAgent{nextSessionEvents: []Event{
			{Type: EventToolUse, RequestID: "q", ToolName: "AskUserQuestion"},
			{Type: EventResult, Done: true, Content: "Finished."},
		}})
		if shared {
			p.recipientErr = errors.New("private resolver detail")
		} else {
			p.notifyError = errors.New("private transport detail")
		}
		if err := e.ExecuteCronJob(&CronJob{ID: "nightly", SessionKey: "test:private-chat", Prompt: "private prompt"}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	var alerts []string
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, "attention notify sent") && !strings.Contains(line, "attention notify failed") {
			continue
		}
		alerts = append(alerts, line)
		for _, field := range []string{"project=heartbeat-attention", "source=cron", "job_id=nightly", "platform=test"} {
			if !strings.Contains(line, field) {
				t.Errorf("missing %q in alert log: %s", field, line)
			}
		}
		if strings.Contains(line, "ou_owner") || strings.Contains(line, "private") || strings.Contains(line, "Owner") {
			t.Error("sensitive data in attention log")
		}
	}
	if len(alerts) != 4 || !strings.Contains(alerts[0], "kind=attention_blocked_question") || !strings.Contains(alerts[1], "kind=attention_turn_complete") ||
		!strings.Contains(alerts[0], "mention_requested=true") || !strings.Contains(alerts[0], "reason=send_failed") ||
		!strings.Contains(alerts[2], "recipient=unresolved") || !strings.Contains(alerts[3], "mention_requested=false") {
		t.Fatalf("missing delivery or fallback diagnostics: %v", alerts)
	}
}
