package feishu

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func encryptedCallbackPlatform(t *testing.T) *interactivePlatform {
	t.Helper()
	platform, err := New(map[string]any{
		"app_id": "encrypted-fixture", "app_secret": "fixture", "enable_feishu_card": true,
		"allow_from": "ou_allowed", "reaction_emoji": "none", "done_emoji": "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat": true}
	for _, actor := range []string{"ou_allowed", "ou_guest"} {
		p.userNameCache.Store(actor, actor)
		p.chatNameCache.Store(actor, actor)
	}
	for _, chat := range []string{"chat", "other-chat"} {
		p.chatNameCache.Store(chat, chat)
	}
	return p
}

func TestEncryptedCleanupCardCallbackVerifiedActorAndOriginalRoute(t *testing.T) {
	for _, action := range []string{
		"cmd:/clean-encrypted", "cmd:/clean-encrypted now ~ref @selection",
		"cmd:/clean_encrypted off", "cmd:/clean-encr on", "cmd:/CLEAN_ENCRYPTED now",
		"cmd:\"/clean-encrypted\" on", "cmd:'/clean_encrypted' off",
	} {
		for _, tc := range []struct {
			name            string
			actor           string
			key             string
			missingOperator bool
			missingContext  bool
			missingChat     bool
			missingMessage  bool
			wildcard        bool
			wrongChat       bool
			allowed         bool
		}{
			{name: "valid", actor: "ou_allowed", allowed: true},
			{name: "disallowed", actor: "ou_guest"},
			{name: "empty-actor"},
			{name: "missing-operator", missingOperator: true},
			{name: "wildcard-missing", wildcard: true, missingOperator: true},
			{name: "wildcard-empty", wildcard: true},
			{name: "missing-context", actor: "ou_allowed", missingContext: true},
			{name: "missing-chat", actor: "ou_allowed", missingChat: true},
			{name: "missing-message", actor: "ou_allowed", missingMessage: true},
			{name: "forged-chat", actor: "ou_allowed", wrongChat: true},
			{name: "forged-owner", actor: "ou_allowed", key: "feishu:chat:card-owner"},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				p := encryptedCallbackPlatform(t)
				if tc.wildcard {
					p.allowFrom = "*"
				}
				key := tc.key
				if key == "" {
					key = "feishu:chat:ou_allowed"
				}
				got := make(chan *core.Message, 1)
				p.handler = func(platform core.Platform, msg *core.Message) {
					if platform != p {
						t.Error("callback used an unregistered platform identity")
					}
					got <- msg
				}
				var operator *callback.Operator
				if !tc.missingOperator {
					operator = &callback.Operator{OpenID: tc.actor}
				}
				rc := &callback.Context{OpenChatID: "chat", OpenMessageID: "original-card"}
				if tc.missingContext {
					rc = nil
				} else if tc.missingChat {
					rc.OpenChatID = ""
				} else if tc.missingMessage {
					rc.OpenMessageID = ""
				} else if tc.wrongChat {
					rc.OpenChatID = "other-chat"
				}
				response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: operator, Context: rc,
					Action: &callback.CallBackAction{Value: map[string]any{"action": action, "session_key": key}},
				}})
				if err != nil {
					t.Fatal(err)
				}
				if tc.allowed {
					select {
					case msg := <-got:
						rctx := msg.ReplyCtx.(replyContext)
						if msg.UserID != "ou_allowed" || msg.SessionKey != key || msg.Content != strings.TrimPrefix(action, "cmd:") ||
							rctx.chatID != "chat" || rctx.messageID != "original-card" || rctx.sessionKey != key {
							t.Fatal("callback lost its real actor or original route", msg)
						}
					case <-time.After(time.Second):
						t.Fatal("valid cleanup callback was discarded")
					}
				} else {
					if response != nil {
						t.Fatal("unverified callback received an action response")
					}
					select {
					case <-got:
						t.Fatal("unverified callback reached the engine")
					case <-time.After(30 * time.Millisecond):
					}
				}
			})
		}
	}
}

type encryptedCallbackAgent struct {
	*readinessRelayAgent
	cleaned chan string
}

func (a *encryptedCallbackAgent) CleanSessionEncryptedContent(ctx context.Context, id string) (core.EncryptedContentCleanupResult, error) {
	if err := ctx.Err(); err != nil {
		return core.EncryptedContentCleanupResult{}, err
	}
	a.cleaned <- id
	return core.EncryptedContentCleanupResult{Removed: 685, BackupPath: "fixture-backup.jsonl"}, nil
}

func TestEncryptedCleanupRenderedCardReachesEngineAndKeepsSession(t *testing.T) {
	p := encryptedCallbackPlatform(t)
	as := &readinessRelaySession{id: "same-thread", events: make(chan core.Event, 8)}
	a := &encryptedCallbackAgent{readinessRelayAgent: &readinessRelayAgent{session: as}, cleaned: make(chan string, 2)}
	e := core.NewEngine("cleaner", a, []core.Platform{p}, "", core.LangEnglish)
	e.SetAdminFrom("ou_allowed")
	statePath := filepath.Join(t.TempDir(), "state.json")
	e.SetProjectStateStore(core.NewProjectStateStore(statePath))
	t.Cleanup(func() { _ = e.Stop() })
	const key = "feishu:chat:ou_allowed"
	source := e.GetSessions().GetOrCreateActive(key)
	source.SetAgentSessionID("same-thread", a.Name())
	source.AddHistory("user", "keep original readable context")
	results := make(chan cardFormResult, 8)
	routes := make(chan replyContext, 8)
	p.handler = func(platform core.Platform, msg *core.Message) {
		rc := msg.ReplyCtx.(replyContext)
		routes <- rc
		rc.formResult = results
		msg.ReplyCtx = rc
		e.ReceiveMessage(platform, msg)
	}
	e.ReceiveMessage(p, &core.Message{Platform: "feishu", SessionKey: key, UserID: "ou_allowed",
		Content: "/clean-encrypted", ReplyCtx: replyContext{chatID: "chat", sessionKey: key, privateChat: true, formResult: results}})
	awaitCard := func() *core.Card {
		t.Helper()
		select {
		case result := <-results:
			if result.card == nil {
				t.Fatal("command returned no card", result.message)
			}
			return result.card
		case <-time.After(time.Second):
			t.Fatal("no engine receipt")
			return nil
		}
	}
	menu := awaitCard()
	button := func(card *core.Card, prefix string) map[string]any {
		t.Helper()
		rendered := nativeFormJSON(t, renderCardMap(card, key))
		match := nativeFormFind(rendered, func(item map[string]any) bool {
			value, _ := item["value"].(map[string]any)
			action, _ := value["action"].(string)
			return strings.HasPrefix(action, prefix)
		})
		if match == nil {
			t.Fatal("missing rendered cleanup button", prefix)
		}
		return match["value"].(map[string]any)
	}
	click := func(value map[string]any) *core.Card {
		t.Helper()
		_, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_allowed"}, Action: &callback.CallBackAction{Value: value},
			Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original-card"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		card := awaitCard()
		route := <-routes
		if route.chatID != "chat" || route.messageID != "original-card" || route.sessionKey != key {
			t.Fatal("engine receipt used another chat or reply")
		}
		return card
	}
	receipt := click(button(menu, "cmd:/clean-encrypted now "))
	if text := receipt.RenderText(); !strings.Contains(text, "685") || !strings.Contains(text, "fixture-backup.jsonl") {
		t.Fatal("missing actual cleanup receipt", text)
	}
	if id := <-a.cleaned; id != "same-thread" || source.GetAgentSessionID() != id ||
		e.GetSessions().GetOrCreateActive(key) != source || source.HistoryLen() != 1 || as.turns.Load() != 0 {
		t.Fatal("manual button changed native/context binding or invoked a model")
	}
	on := click(button(menu, "cmd:/clean-encrypted on"))
	if !core.NewProjectStateStore(statePath).EncryptedCleanupAutoEnabled() || !strings.Contains(on.RenderText(), "ON") {
		t.Fatal("rendered toggle did not persist")
	}
	off := click(button(on, "cmd:/clean-encrypted off"))
	if core.NewProjectStateStore(statePath).EncryptedCleanupAutoEnabled() || !strings.Contains(off.RenderText(), "OFF") {
		t.Fatal("rendered OFF toggle did not persist")
	}
}
