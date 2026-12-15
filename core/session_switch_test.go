package core

import (
	"errors"
	"path/filepath"
	"testing"
)

type fallbackTestAgent struct{ stubModelModeAgent }

func (a *fallbackTestAgent) RestoreModelFallback(model string) { a.SetModel(model) }

func TestWorkspaceKnownModelSaveFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	e, _, p := preferenceTestEngine(t, dir)
	e.SetMultiWorkspace(dir, filepath.Join(dir, "bindings.json"))
	path := normalizeWorkspacePath(t.TempDir())
	e.workspaceBindings.Bind("project:preferences", "channel", "test", path)
	ws := e.workspacePool.GetOrCreate(path)
	agent := &stubModelModeAgent{model: "before"}
	ws.agent, ws.sessions = agent, NewSessionManager("")
	if err := e.projectState.withRememberedModel(modelCatalogScope(agent), "known", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	e.projectState.storePath = dir
	e.cmdModel(p, &Message{SessionKey: "feishu:channel:owner", ReplyCtx: "ctx"}, []string{"known"})
	if agent.GetModel() != "before" || e.projectState.WorkspaceModelOverride(path) != "" {
		t.Fatal("workspace changed despite failed persistence")
	}
}

func TestSelectedModelFallbackAfterRestart(t *testing.T) {
	dir := t.TempDir()
	e, _, _ := preferenceTestEngine(t, dir)
	a := &fallbackTestAgent{}
	e.agent = a
	a.providers = []ProviderConfig{{Name: "first"}, {Name: "second"}}
	a.active = "first"
	for _, model := range []string{"custom/model", "other", "custom/model"} {
		if _, err := e.switchModel(model); err != nil {
			t.Fatal(err)
		}
	}
	e.SetProviderModelSaveFunc(func(string, string) error { return errors.New("cannot save") })
	if _, err := e.switchModel("rejected"); err == nil {
		t.Fatal("save should fail")
	}
	if err := e.applyProviderSelection(e.sessions, "plain:user", "plain:user", a, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.switchModelOnAgent(&stubModelModeAgent{}, "workspace", false); err != nil {
		t.Fatal(err)
	}
	after, _, _ := preferenceTestEngine(t, dir)
	restarted := &fallbackTestAgent{}
	after.agent = restarted
	after.SetProjectStateStore(after.projectState)
	if restarted.GetModel() != "custom/model" {
		t.Fatalf("fallback after restart = %q", restarted.GetModel())
	}
}

func TestBusySwitchPreservesTurn(t *testing.T) {
	for _, action := range []string{"card", "text", "provider", "clear"} {
		t.Run(action, func(t *testing.T) {
			e, a, p := preferenceTestEngine(t, t.TempDir())
			const key = "plain:user"
			s := e.sessions.GetOrCreateActive(key)
			s.SetAgentSessionID("thread-one", a.Name())
			gen, _ := s.TryLock()
			defer s.Unlock(gen)
			state := &interactiveState{agentSession: &stubAgentSession{}, busySession: s, platform: p}
			e.interactiveStates[key] = state
			switch action {
			case "card":
				e.handleCardNav("act:/mode yolo", key)
			case "text":
				e.cmdMode(p, &Message{SessionKey: key}, []string{"yolo"})
			default:
				provider := &cujPinnedProvider{stubProviderAgent{providers: []ProviderConfig{{Name: "alpha"}, {Name: "beta"}}, active: "alpha"}}
				name := "beta"
				if action == "clear" {
					name = ""
				}
				err := e.applyProviderSelection(e.sessions, key, key, provider, name)
				if (action == "clear") != (err != nil) {
					t.Fatalf("unexpected provider result %v", err)
				}
			}
			if e.interactiveStates[key] != state || state.stopped || state.restartAfterTurn != (action != "clear") || s.GetAgentSessionID() != "thread-one" {
				t.Fatal("busy session interrupted or restart not deferred")
			}
		})
	}
}
