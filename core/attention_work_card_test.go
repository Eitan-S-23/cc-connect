package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type attentionLinkPlatform struct {
	attentionRecordingPlatform
	rich                   stubRichCardSilentPlatform
	updateFails, linkFails bool
}

func (p *attentionLinkPlatform) BuildRichCard(status CardStatus, title string, steps []ToolStep, markdown string, thinking bool, footer string) string {
	return p.rich.BuildRichCard(status, title, steps, markdown, thinking, footer)
}
func (p *attentionLinkPlatform) SendPreviewStart(ctx context.Context, rc any, content string) (any, error) {
	return p.rich.SendPreviewStart(ctx, rc, content)
}
func (p *attentionLinkPlatform) UpdateMessage(ctx context.Context, handle any, content string) error {
	if p.updateFails {
		return errors.New("update failed")
	}
	return p.rich.UpdateMessage(ctx, handle, content)
}
func (p *attentionLinkPlatform) WorkCardLink(_ context.Context, handle any, label string) (string, error) {
	if p.linkFails {
		return "", errors.New("link unavailable")
	}
	return fmt.Sprintf("[%s](https://cards.example/%v)", label, handle), nil
}

func newAttentionLinkPlatform() *attentionLinkPlatform {
	return &attentionLinkPlatform{attentionRecordingPlatform: attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
}

func runAttentionWorkCardJourney(t *testing.T) {
	s := newAttentionControlledSession()
	p := newAttentionLinkPlatform()
	e := NewEngine("links", &attentionControlledAgent{session: s}, []Platform{p}, t.TempDir()+"/sessions.json", LangChinese)
	e.SetDisplayConfig(DisplayCfg{CardMode: "rich", ToolMessages: true})
	e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnTurnComplete: true, OnError: true, MentionUser: true})
	t.Cleanup(func() { _ = e.Stop() })

	// Alice starts; Bob queues. An unrelated card is posted before completion.
	sendAttentionMessage(e, p, "alice", "ou_alice")
	waitAttentionSend(t, s, "alice")
	s.events <- Event{Type: EventText, Content: "Alice is working"}
	liveWait(t, func() bool { starts, _, _, _ := p.rich.snapshot(); return len(starts) == 1 })
	sendAttentionMessage(e, p, "bob", "ou_bob")
	if _, err := p.SendPreviewStart(context.Background(), "relay-event", "Another project's task"); err != nil {
		t.Fatal(err)
	}
	s.events <- Event{Type: EventResult, Done: true, Content: "Alice's result"}
	waitAttentionSend(t, s, "bob")
	s.events <- Event{Type: EventText, Content: "Bob is working"}
	s.events <- Event{Type: EventError, Error: errors.New("provider failed")}
	waitForAttention(t, &p.attentionRecordingPlatform, 2)
	waitAttentionIdle(t, e)

	// Carol starts after the error, with a new card and recipient.
	sendAttentionMessage(e, p, "carol", "ou_carol")
	waitAttentionSend(t, s, "carol")
	s.events <- Event{Type: EventResult, Done: true, Content: "Carol's result"}
	got := waitForAttention(t, &p.attentionRecordingPlatform, 3)
	waitAttentionIdle(t, e)
	if len(got) != 3 {
		t.Fatalf("notifications=%+v", got)
	}
	for i, expected := range []struct {
		user, rc, handle string
		kind             MsgKey
	}{
		{"ou_alice", "alice", "handle-1", MsgAttentionTurnComplete},
		{"ou_bob", "bob", "handle-3", MsgAttentionTurnFailed},
		{"ou_carol", "carol", "handle-4", MsgAttentionTurnComplete},
	} {
		want := e.i18n.T(expected.kind) + "\n[查看本次工作卡片](https://cards.example/" + expected.handle + ")"
		if got[i].userID != expected.user || got[i].replyCtx != expected.rc || got[i].text != want {
			t.Fatalf("work card notice points to another turn: got %+v, want %s", got[i], want)
		}
	}
}

func TestAttentionWorkCardFinalFallbackTracksReplacement(t *testing.T) {
	for _, linkFails := range []bool{false, true} {
		t.Run(fmt.Sprint(linkFails), func(t *testing.T) {
			p := newAttentionLinkPlatform()
			p.updateFails, p.linkFails = true, linkFails
			e := NewEngine("links", &stubAgent{}, []Platform{p}, "", LangEnglish)
			t.Cleanup(e.cancel)
			e.SetDisplayConfig(DisplayCfg{CardMode: "rich"})
			e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnTurnComplete: true, MentionUser: true})
			s := newAttentionControlledSession()
			s.events <- Event{Type: EventText, Content: "Working"}
			s.events <- Event{Type: EventResult, Done: true, Content: "Finished"}
			state := &interactiveState{agentSession: s, platform: p, replyCtx: "ctx", currentUserID: "ou_owner"}
			session := e.sessions.GetOrCreateActive("test:links")
			e.processInteractiveEvents(state, session, e.sessions, "test:links", "m1", time.Now(), nil, nil, "ctx", 0)
			got := p.getNotifications()
			if len(got) != 1 || got[0].userID != "ou_owner" {
				t.Fatalf("missing real mention on link failure: %+v", got)
			}
			if linkFails {
				if got[0].text != e.i18n.T(MsgAttentionTurnComplete) {
					t.Fatal(got)
				}
			} else if !strings.Contains(got[0].text, "https://cards.example/handle-2") || strings.Contains(got[0].text, "handle-1") {
				t.Fatalf("fallback notification retained stale card: %+v", got)
			}
		})
	}
}
