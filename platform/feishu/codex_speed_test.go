package feishu

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestCodexSpeedNativeCardPreservesConversation(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"exec", "app_server"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			a, err := codex.New(map[string]any{"cmd": bin, "work_dir": dir, "backend": backend})
			if err != nil {
				t.Fatal(err)
			}
			platform, err := New(map[string]any{"app_id": "speed-fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*interactivePlatform)
			p.privateChats = map[string]bool{"chat": true}
			statePath := filepath.Join(dir, "state.json")
			e := core.NewEngine("speed", a, []core.Platform{p}, filepath.Join(dir, "sessions.json"), core.LangEnglish)
			e.SetProjectStateStore(core.NewProjectStateStore(statePath))
			p.handler = e.ReceiveMessage
			e.OnPlatformReady(p)
			t.Cleanup(func() { _ = e.Stop() })
			const key = "feishu:chat:owner"
			session := e.GetSessions().GetOrCreateActive(key)
			session.SetAgentSessionID("original-thread", "codex")
			session.AddHistory("user", "keep context")
			e.GetSessions().Save()
			card := nativeFormJSON(t, renderCardMap(p.authenticatedCardNavHandler("nav:/speed", key, "owner"), key))
			option := nativeFormFind(card, func(item map[string]any) bool { return item["value"] == "act:/speed ultrafast" })
			if option == nil {
				t.Fatal("speed menu lacks ultrafast")
			}
			click := func(actor string) *callback.CardActionTriggerResponse {
				response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: &callback.Operator{OpenID: actor},
					Action:   &callback.CallBackAction{Tag: "select_static", Option: option["value"].(string), Value: map[string]any{"session_key": key}},
					Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "speed-card"},
				}})
				if err != nil {
					t.Fatal(err)
				}
				return response
			}
			if click("outsider") != nil || a.(core.SpeedModeSwitcher).GetSpeedMode() != "" {
				t.Fatal("unauthorized actor changed speed")
			}
			for range 2 {
				if response := click("owner"); response == nil || response.Card == nil {
					t.Fatal("speed callback did not return updated card")
				}
			}
			if a.(core.SpeedModeSwitcher).GetSpeedMode() != "ultrafast" || core.NewProjectStateStore(statePath).AgentPreferences("codex", "").SpeedMode != "ultrafast" {
				t.Fatal("speed callback did not persist ultrafast")
			}
			if session.GetAgentSessionID() != "original-thread" || session.HistoryLen() != 1 {
				t.Fatal("speed callback cleared the conversation")
			}
			if err := os.Remove(statePath); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(statePath, 0o700); err != nil {
				t.Fatal(err)
			}
			p.authenticatedCardNavHandler("act:/speed standard", key, "owner")
			if a.(core.SpeedModeSwitcher).GetSpeedMode() != "ultrafast" {
				t.Fatal("failed save changed speed")
			}
		})
	}
}
