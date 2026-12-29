package feishu

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestHandoffFormMultiSelectionKeepsOriginalChatAndValues(t *testing.T) {
	platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat": true}
	seen := make(chan *core.Message, 1)
	p.handler = func(received core.Platform, msg *core.Message) {
		seen <- msg
		_ = received.Reply(context.Background(), msg.ReplyCtx, "handled")
	}
	_, err = p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "owner"},
		Action: &callback.CallBackAction{
			Value:     map[string]any{"action": "cmd:/handoff select submit", "form_id": "picker:1", "session_key": "feishu:forged:guest"},
			FormValue: map[string]any{"targets": []any{"left", "right"}, "filter": "code"},
		},
		Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "picker-card"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-seen:
		if msg.Form == nil || msg.Form.ID != "picker:1" || msg.Form.Values["targets"] != "left,right" || msg.Form.Values["filter"] != "code" {
			t.Fatal("handoff multi-selection was lost or fell through as conversation content")
		}
		if msg.SessionKey != "feishu:chat:owner" || msg.UserID != "owner" || !p.IsPrivateChat(msg.ReplyCtx) || strings.Contains(msg.Content, "left") {
			t.Fatal("handoff form must preserve the verified actor and original private chat")
		}
	case <-time.After(time.Second):
		t.Fatal("handoff callback did not reach the handler")
	}
}

func TestHandoffFormStacksLongMobileActions(t *testing.T) {
	form := core.CardForm{ID: "mobile", StackButtons: true,
		Fields: []core.CardFormField{{Name: "targets", Label: "Targets", Multi: true, DefaultValue: "one,two",
			Options: []core.CardSelectOption{{Text: "Codex-Test2", Value: "one"}, {Text: "Codex-Test5", Value: "two"}}}},
		Submit:       core.PrimaryBtn("Send handoff invitations", "cmd:/handoff select submit"),
		ExtraSubmits: []core.CardButton{core.DefaultBtn("Clear selection", "cmd:/handoff select clear"), core.DefaultBtn("Refresh target projects", "cmd:/handoff select refresh")},
		Cancel:       core.DefaultBtn("Cancel", "cmd:/handoff select cancel")}
	rendered := renderInputForm(form, "feishu:chat:owner")
	rows := rendered["elements"].([]map[string]any)
	if rows[0]["tag"] != "multi_select_static" || len(rows[0]["selected_values"].([]string)) != 2 {
		t.Fatal("handoff selector is not a native multi-select")
	}
	buttons := 0
	for _, row := range rows {
		if row["tag"] == "column_set" {
			columns := row["columns"].([]map[string]any)
			if len(columns) != 1 {
				t.Fatal("long mobile buttons must occupy an entire row")
			}
			button := columns[0]["elements"].([]map[string]any)[0]
			if button["width"] != "fill" {
				t.Fatal("handoff button is not full width")
			}
			buttons++
		}
	}
	if buttons != 4 {
		t.Fatal("handoff form lost its four explicit actions")
	}
}

func TestHandoffFormRejectsMalformedSelections(t *testing.T) {
	for _, value := range []any{[]any{1}, map[string]any{"target": "one"}} {
		platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.privateChats = map[string]bool{"chat": true}
		p.handler = func(core.Platform, *core.Message) { t.Error("invalid selection reached the engine") }
		response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "cmd:/handoff select submit", "form_id": "picker:1"}, FormValue: map[string]any{"targets": value}},
			Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "picker-card"},
		}})
		if err != nil || response == nil || response.Toast == nil || response.Toast.Type != "error" {
			t.Fatal("malformed handoff selection was not rejected")
		}
	}
}

func TestHandoffFormReverifiesPrivateChatAfterRestart(t *testing.T) {
	for _, mode := range []string{"p2p", "group"} {
		t.Run(mode, func(t *testing.T) {
			var lookups, handled atomic.Int32
			server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
				lookups.Add(1)
				writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": mode}})
			})
			p := privateChatTestPlatform(t, server.URL)
			p.handler = func(received core.Platform, msg *core.Message) {
				if msg.SessionKey != "feishu:original-chat:owner" || msg.UserID != "owner" || msg.Form == nil || p.IsPrivateChat(msg.ReplyCtx) != (mode == "p2p") {
					t.Error("handoff form lost authenticated scope")
				}
				handled.Add(1)
				_ = received.Reply(context.Background(), msg.ReplyCtx, "checked")
			}
			event := privateChatTestEvent("cmd:/handoff select submit")
			event.Event.Action.Value["form_id"] = "picker:1"
			event.Event.Action.FormValue = map[string]any{"targets": []any{"one", "two"}}
			_, err := p.onCardAction(event)
			if err != nil || lookups.Load() != 1 || handled.Load() != 1 {
				t.Fatal("handoff callback did not refresh its authenticated chat metadata", err)
			}
		})
	}
}

func TestHandoffFormRejectsUnknownActorsAndMissingContext(t *testing.T) {
	for _, mode := range []string{"guest", "missing-actor", "missing-chat"} {
		p := privateChatTestPlatform(t, "http://127.0.0.1:1")
		p.handler = func(core.Platform, *core.Message) { t.Error("unverified handoff callback reached the engine") }
		event := privateChatTestEvent("cmd:/handoff select submit")
		event.Event.Action.Value["form_id"] = "picker:1"
		switch mode {
		case "guest":
			event.Event.Operator.OpenID = "guest"
		case "missing-actor":
			event.Event.Operator = nil
		case "missing-chat":
			event.Event.Context = nil
		}
		_, err := p.onCardAction(event)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestHandoffFormDetachKeepsTheOriginalWindow(t *testing.T) {
	p := &interactivePlatform{}
	original := replyContext{chatID: "original-chat", messageID: "original-card", sessionKey: "feishu:original-chat:owner", privateChat: true, formResult: make(chan cardFormResult, 1)}
	detached := p.DetachCardFormReply(original).(replyContext)
	if detached.formResult != nil || detached.chatID != original.chatID || detached.messageID != original.messageID || detached.sessionKey != original.sessionKey || !detached.privateChat {
		t.Fatal("asynchronous handoff receipt changed windows or retained the finished callback channel")
	}
}
