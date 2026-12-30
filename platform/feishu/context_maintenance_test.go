package feishu

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestContextMaintenanceCardCallbackRequiresVerifiedActorAndChat(t *testing.T) {
	for _, action := range []string{"cmd:/clean-context", "cmd:/clean-context confirm preview @selection", "cmd:/clean_context resume", "cmd:/CLEAN-CONTEXT continue", `cmd:"/clean-context" analyze`} {
		for _, scenario := range []string{"valid", "guest", "missing-operator", "empty-actor", "missing-context", "missing-chat", "missing-message", "forged-owner", "forged-chat"} {
			t.Run(action+"/"+scenario, func(t *testing.T) {
				p := encryptedCallbackPlatform(t)
				operator := &callback.Operator{OpenID: "ou_allowed"}
				ctx := &callback.Context{OpenChatID: "chat", OpenMessageID: "context-card"}
				key := "feishu:chat:ou_allowed"
				switch scenario {
				case "guest":
					operator.OpenID = "ou_guest"
					key = "feishu:chat:ou_guest"
				case "missing-operator":
					operator = nil
					p.allowFrom = "*"
				case "empty-actor":
					operator.OpenID = ""
					p.allowFrom = "*"
				case "missing-context":
					ctx = nil
				case "missing-chat":
					ctx.OpenChatID = ""
				case "missing-message":
					ctx.OpenMessageID = ""
				case "forged-owner":
					key = "feishu:chat:somebody-else"
				case "forged-chat":
					ctx.OpenChatID = "other-chat"
				}
				messages := make(chan *core.Message, 1)
				p.handler = func(platform core.Platform, msg *core.Message) {
					if platform != p {
						t.Error("unregistered dispatch identity")
					}
					messages <- msg
				}
				response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: operator, Context: ctx, Action: &callback.CallBackAction{Value: map[string]any{"action": action, "session_key": key}}}})
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "valid" {
					select {
					case msg := <-messages:
						route := msg.ReplyCtx.(replyContext)
						if msg.UserID != "ou_allowed" || msg.SessionKey != key || msg.Content != strings.TrimPrefix(action, "cmd:") || route.chatID != "chat" || route.messageID != "context-card" {
							t.Fatal("lost original actor, chat or message route")
						}
					case <-time.After(time.Second):
						t.Fatal("valid maintenance button was ignored")
					}
				} else {
					if response != nil {
						t.Fatal("unverified maintenance action got a receipt")
					}
					select {
					case <-messages:
						t.Fatal("unverified maintenance action reached the engine")
					case <-time.After(20 * time.Millisecond):
					}
				}
			})
		}
	}
}

type contextCallbackAgent struct {
	*readinessRelayAgent
	analyzed, cleaned chan string
}

func (a *contextCallbackAgent) AnalyzeSessionContext(_ context.Context, id string) (core.ContextCleanupPlan, error) {
	a.analyzed <- id
	return core.ContextCleanupPlan{Revision: "native-history-revision", DuplicateSnapshots: 88, Messages: 90, TextBytesBefore: 1000000, TextBytesAfter: 100000}, nil
}

func (a *contextCallbackAgent) CleanSessionContext(_ context.Context, id, revision string) (core.ContextCleanupResult, error) {
	if revision != "native-history-revision" {
		panic("confirmation lost history revision")
	}
	a.cleaned <- id
	return core.ContextCleanupResult{ContextCleanupPlan: core.ContextCleanupPlan{DuplicateSnapshots: 88, Messages: 90, TextBytesBefore: 1000000, TextBytesAfter: 100000}, BackupPath: "native-context-backup.jsonl"}, nil
}

func TestContextMaintenanceNativePreviewConfirmationPreservesOriginalWindow(t *testing.T) {
	p := encryptedCallbackPlatform(t)
	as := &readinessRelaySession{id: "same-thread", events: make(chan core.Event, 8)}
	a := &contextCallbackAgent{&readinessRelayAgent{session: as}, make(chan string, 4), make(chan string, 4)}
	e := core.NewEngine("context-maintenance", a, []core.Platform{p}, "", core.LangEnglish)
	e.SetAdminFrom("ou_allowed")
	t.Cleanup(func() { _ = e.Stop() })
	const key = "feishu:chat:ou_allowed"
	session := e.GetSessions().GetOrCreateActive(key)
	session.SetAgentSessionID("same-thread", a.Name())
	session.AddHistory("user", "keep all actual requirements")
	results := make(chan cardFormResult, 8)
	routes := make(chan replyContext, 8)
	p.handler = func(platform core.Platform, msg *core.Message) {
		route := msg.ReplyCtx.(replyContext)
		routes <- route
		route.formResult = results
		msg.ReplyCtx = route
		e.ReceiveMessage(platform, msg)
	}
	e.ReceiveMessage(p, &core.Message{Platform: "feishu", SessionKey: key, UserID: "ou_allowed", Content: "/clean-context", ReplyCtx: replyContext{chatID: "chat", sessionKey: key, privateChat: true, formResult: results}})
	await := func() *core.Card {
		t.Helper()
		select {
		case result := <-results:
			if result.card == nil {
				t.Fatal("missing native maintenance card", result.message)
			}
			return result.card
		case <-time.After(2 * time.Second):
			t.Fatal("maintenance receipt timed out")
			return nil
		}
	}
	preview := await()
	if !strings.Contains(preview.RenderText(), "1000000") || <-a.analyzed != "same-thread" || len(a.cleaned) != 0 {
		t.Fatal("preview did not remain read-only")
	}
	rendered := nativeFormJSON(t, renderCardMap(preview, key))
	button := nativeFormFind(rendered, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/clean-context confirm ")
	})
	if button == nil {
		t.Fatal("native preview has no confirmation button")
	}
	value := button["value"].(map[string]any)
	_, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "ou_allowed"}, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "preview-card"}, Action: &callback.CallBackAction{Value: value}}})
	if err != nil {
		t.Fatal(err)
	}
	result := await()
	route := <-routes
	if route.chatID != "chat" || route.sessionKey != key || route.messageID != "preview-card" || <-a.cleaned != "same-thread" || !strings.Contains(result.RenderText(), "native-context-backup.jsonl") {
		t.Fatal("confirmation left the original chat or omitted its backup")
	}
	if session.GetAgentSessionID() != "same-thread" || e.GetSessions().GetOrCreateActive(key) != session || session.HistoryLen() != 1 || as.turns.Load() != 0 {
		t.Fatal("maintenance changed the binding, user history, or invoked the agent")
	}
	for _, element := range preview.Elements {
		if row, ok := element.(core.CardActions); ok && len(row.Buttons) != 1 {
			t.Fatal("long maintenance buttons do not have separate mobile rows")
		}
	}
}
