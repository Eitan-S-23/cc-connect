package feishu

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestProviderTransferMenuCallbacksRequireAllowedActor(t *testing.T) {
	for _, command := range []string{"/provider import", "/provider export", "/provider import --force"} {
		for _, tc := range []struct {
			name, actor, allowFrom, allowChat string
			missingOperator, allowed          bool
		}{
			{name: "allowed", actor: "clicker", allowFrom: "clicker", allowed: true},
			{name: "blocked", actor: "guest", allowFrom: "clicker"},
			{name: "empty", allowFrom: "*"},
			{name: "missing", allowFrom: "*", missingOperator: true},
			{name: "wrong-chat", actor: "clicker", allowFrom: "*", allowChat: "other-chat"},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				platform, err := New(map[string]any{
					"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true,
					"allow_from": tc.allowFrom, "allow_chat": tc.allowChat,
				})
				if err != nil {
					t.Fatal(err)
				}
				p := platform.(*interactivePlatform)
				p.userNameCache.Store(tc.actor, "Clicker")
				p.chatNameCache.Store("chat", "Chat")
				messages := make(chan *core.Message, 1)
				p.handler = func(_ core.Platform, msg *core.Message) { messages <- msg }
				var operator *callback.Operator
				if !tc.missingOperator {
					operator = &callback.Operator{OpenID: tc.actor}
				}
				_, err = p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: operator,
					Action: &callback.CallBackAction{Value: map[string]any{
						"action": "cmd:" + command, "session_key": "feishu:chat:card-owner",
					}},
					Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "card"},
				}})
				if err != nil {
					t.Fatal(err)
				}
				if !tc.allowed {
					select {
					case <-messages:
						t.Fatal("unverified/disallowed actor reached Provider transfer")
					case <-time.After(50 * time.Millisecond):
					}
					return
				}
				select {
				case msg := <-messages:
					if msg.Content != command || msg.UserID != "clicker" || msg.SessionKey != "feishu:chat:clicker" {
						t.Fatalf("callback did not use the clicker's identity and conversation: %#v", msg)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("Provider menu command was not dispatched")
				}
			})
		}
	}
}

func TestProviderTransferMenuKeepsSharedAndThreadScopes(t *testing.T) {
	for _, tc := range []struct {
		name, cardKey, wantKey string
		shared, threaded       bool
	}{
		{name: "own-chat", cardKey: "feishu:chat:owner", wantKey: "feishu:chat:clicker"},
		{name: "shared", cardKey: "feishu:chat:owner", wantKey: "feishu:chat", shared: true},
		{name: "thread", cardKey: "feishu:chat:root:thread", wantKey: "feishu:chat:root:thread", threaded: true},
		{name: "forwarded-thread", cardKey: "feishu:other-chat:root:thread", wantKey: "feishu:chat:clicker", threaded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "clicker"})
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*interactivePlatform)
			p.shareSessionInChannel, p.threadIsolation = tc.shared, tc.threaded
			p.userNameCache.Store("clicker", "Clicker")
			p.chatNameCache.Store("chat", "Chat")
			messages := make(chan *core.Message, 1)
			p.handler = func(platform core.Platform, msg *core.Message) {
				if _, ok := platform.(core.FileSender); !ok {
					t.Error("transfer callback lost file delivery capability")
				}
				messages <- msg
			}
			_, err = p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{OpenID: "clicker"},
				Action: &callback.CallBackAction{Value: map[string]any{
					"action": "cmd:/provider import --force", "session_key": tc.cardKey,
				}},
				Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "card"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case msg := <-messages:
				if msg.SessionKey != tc.wantKey || msg.ReplyCtx.(replyContext).sessionKey != tc.wantKey {
					t.Fatalf("wrong transfer scope: %#v", msg)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("force menu command was not dispatched")
			}
		})
	}
}

func TestProviderTransferMenuRenderingKeepsCommandCallbacks(t *testing.T) {
	card := core.NewCard().ButtonsEqual(
		core.DefaultBtn("导入", "cmd:/provider import"),
		core.DefaultBtn("导出", "cmd:/provider export"),
		core.DefaultBtn("强制同步", "cmd:/provider import --force"),
	).Build()
	rendered := renderCardMap(card, "feishu:chat:owner")
	row := rendered["elements"].([]map[string]any)[0]
	columns := row["columns"].([]map[string]any)
	if len(columns) != 3 || row["flex_mode"] != "none" {
		t.Fatal("transfer controls must occupy one equal-width row")
	}
	for _, column := range columns {
		button := column["elements"].([]map[string]any)[0]
		value := button["value"].(map[string]string)
		if !strings.HasPrefix(value["action"], "cmd:/provider ") || value["session_key"] != "feishu:chat:owner" {
			t.Fatal("rendered transfer button lost its command or conversation")
		}
	}
}
