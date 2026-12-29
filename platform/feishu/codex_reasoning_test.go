package feishu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestCodexReasoningNativeCardPreservesConversation(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"exec", "app_server"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			agent, err := codex.New(map[string]any{"cmd": bin, "work_dir": dir, "backend": backend, "reasoning_effort": "low"})
			if err != nil {
				t.Fatal(err)
			}
			platform, err := New(map[string]any{"app_id": "reasoning-fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*interactivePlatform)
			p.privateChats = map[string]bool{"chat": true}
			sessionsPath, statePath := filepath.Join(dir, "sessions.json"), filepath.Join(dir, "state.json")
			e := core.NewEngine("reasoning", agent, []core.Platform{p}, sessionsPath, core.LangEnglish)
			e.SetAdminFrom("owner")
			e.SetProjectStateStore(core.NewProjectStateStore(statePath))
			p.handler = e.ReceiveMessage
			e.OnPlatformReady(p)
			t.Cleanup(func() { _ = e.Stop() })
			const key = "feishu:chat:owner"
			session := e.GetSessions().GetOrCreateActive(key)
			session.SetAgentSessionID("original-codex-thread", "codex")
			session.AddHistory("user", "original question")
			session.AddHistory("assistant", "original answer")
			e.GetSessions().Save()
			card := nativeFormJSON(t, renderCardMap(p.cardNavHandler("nav:/reasoning", key), key))
			option := nativeFormFind(card, func(item map[string]any) bool {
				text, _ := item["text"].(map[string]any)
				value, _ := item["value"].(string)
				return text["content"] == "high" && strings.HasPrefix(value, "act:/reasoning ")
			})
			if option == nil {
				t.Fatal("rendered reasoning menu lacks high action")
			}
			click := func(actor string) *callback.CardActionTriggerResponse {
				t.Helper()
				response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: &callback.Operator{OpenID: actor},
					Action:   &callback.CallBackAction{Tag: "select_static", Option: option["value"].(string), Value: map[string]any{"session_key": key}},
					Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "same-reasoning-card"},
				}})
				if err != nil {
					t.Fatal(err)
				}
				return response
			}
			if click("outsider") != nil || agent.(core.ReasoningEffortSwitcher).GetReasoningEffort() != "low" {
				t.Fatal("disallowed actor changed reasoning")
			}
			for range 2 {
				response := click("owner")
				if response == nil || response.Card == nil {
					t.Fatal("reasoning action did not update its card")
				}
				stored := core.NewSessionManager(sessionsPath).GetOrCreateActive(key)
				if session.GetAgentSessionID() != "original-codex-thread" || session.HistoryLen() != 2 || stored.ID != session.ID || stored.GetAgentSessionID() != "original-codex-thread" || stored.HistoryLen() != 2 {
					t.Fatal("native reasoning callback cleared the original conversation")
				}
			}
			if agent.(core.ReasoningEffortSwitcher).GetReasoningEffort() != "high" || core.NewProjectStateStore(statePath).AgentPreferences("codex", "").ReasoningEffort != "high" {
				t.Fatal("native reasoning callback did not persist high effort")
			}
			if err := os.Remove(statePath); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(statePath, 0700); err != nil {
				t.Fatal(err)
			}
			p.cardNavHandler("act:/reasoning low", key)
			if agent.(core.ReasoningEffortSwitcher).GetReasoningEffort() != "high" || session.GetAgentSessionID() != "original-codex-thread" || session.HistoryLen() != 2 {
				t.Fatal("failed preference save changed the selector or conversation")
			}
		})
	}
}
