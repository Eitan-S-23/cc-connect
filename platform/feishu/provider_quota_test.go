package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestProviderQuotaNativeSettingsSaveRefreshAndRejectStaleActor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "quota-fixture-token"})
			return
		}
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "quota-message"}})
	}))
	defer server.Close()
	platform, err := New(map[string]any{"app_id": "quota-fixture", "app_secret": "fixture", "domain": server.URL, "enable_feishu_card": true, "allow_from": "admin-a"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat-a": true}
	a := &providerNativeAgent{}
	e := core.NewEngine("quota", a, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
	e.SetAdminFrom("admin-a")
	ps := core.NewProjectStateStore(filepath.Join(t.TempDir(), "state.json"))
	e.SetProjectStateStore(ps)
	p.handler = e.ReceiveMessage
	t.Cleanup(func() { _ = e.Stop() })
	f := &nativeFormFixture{p: p, engine: e, key: "feishu:chat-a:admin-a"}
	card := f.command(t, "/usage quota")
	button := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/usage quota save ")
	})
	if button == nil {
		t.Fatal("quota native card has no save button")
	}
	action := strings.TrimPrefix(button["value"].(map[string]any)["action"].(string), "cmd:")
	if !core.IsNativeFormCommand(action) {
		t.Fatal("quota random token was not recognized as native form")
	}
	response := f.click(t, card, action, map[string]any{"show": "on", "auto": "on", "interval": "120"})
	if response.Card == nil || ps.ProviderQuotaSettings() != (core.ProviderQuotaSettings{Show: true, AutoRefresh: true, IntervalSeconds: 120}) {
		t.Fatal("native quota form lost controls", response.Toast)
	}
	serialized, _ := json.Marshal(response)
	if strings.Contains(string(serialized), "fixture-token") {
		t.Fatal("settings leaked credentials")
	}
	stale := f.click(t, card, action, map[string]any{"show": "off", "auto": "off", "interval": "30"})
	if stale.Toast == nil || stale.Toast.Type != "error" || !ps.ProviderQuotaSettings().Show {
		t.Fatal("stale form executed twice")
	}
	newCard := nativeFormJSON(t, response.Card.Data)
	saved := f.click(t, newCard, "/usage refresh", nil)
	if saved.Card == nil {
		t.Fatal("quota refresh fell into ordinary conversation", saved.Toast)
	}
	current := f.command(t, "/usage quota")
	button = nativeFormFind(current, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		text, _ := value["action"].(string)
		return strings.HasPrefix(text, "cmd:/usage quota save ")
	})
	guest, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "guest"}, Action: &callback.CallBackAction{Value: button["value"].(map[string]any), FormValue: map[string]any{"show": "off", "auto": "off", "interval": "30"}}, Context: &callback.Context{OpenChatID: "chat-a", OpenMessageID: "quota-card"}}})
	if err != nil || guest != nil && (guest.Toast == nil || guest.Toast.Type != "error") || !ps.ProviderQuotaSettings().Show {
		t.Fatal("unverified actor changed quota settings", err)
	}
}

func TestProviderQuotaCallbackRejectsForgedWindowAndPreservesClicker(t *testing.T) {
	p := privateChatTestPlatform(t, "http://127.0.0.1:1")
	p.privateChats = map[string]bool{"original-chat": true}
	seen := make(chan *core.Message, 1)
	p.handler = func(platform core.Platform, msg *core.Message) {
		seen <- msg
		_ = platform.Reply(context.Background(), msg.ReplyCtx, "checked")
	}
	event := privateChatTestEvent("cmd:/usage refresh")
	event.Event.Action.Value["session_key"] = "feishu:forged:guest"
	response, err := p.onCardAction(event)
	if err != nil {
		t.Fatal(err)
	}
	if response != nil || len(seen) != 0 {
		t.Fatal("forged quota route reached the engine")
	}
	delete(event.Event.Action.Value, "session_key")
	if _, err := p.onCardAction(event); err != nil {
		t.Fatal(err)
	}
	var msg *core.Message
	select {
	case msg = <-seen:
	case <-time.After(time.Second):
		t.Fatal("quota callback did not reach the verified original chat")
	}
	if msg.UserID != "owner" || msg.SessionKey != "feishu:original-chat:owner" || !p.IsPrivateChat(msg.ReplyCtx) {
		t.Fatal("quota callback trusted forged owner/chat")
	}
}
