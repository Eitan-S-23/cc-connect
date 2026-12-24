package cursor

import (
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

func cursorEnvMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[key] = value
	}
	return out
}

func TestCursorStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", APIKey: "key-b", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	a := &Agent{
		workDir:   t.TempDir(),
		model:     "base-model",
		mode:      "default",
		cmd:       "agent",
		providers: providers,
		activeIdx: 0,
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	cs, ok := s.(*cursorSession)
	if !ok {
		t.Fatalf("session type = %T, want *cursorSession", s)
	}
	if cs.model != "model-b" {
		t.Fatalf("model = %q, want model-b", cs.model)
	}
	if got, _ := cs.chatID.Load().(string); got != "resume-1" {
		t.Fatalf("resume chatID = %q, want resume-1", got)
	}
	env := cursorEnvMap(cs.extraEnv)
	if env["CURSOR_API_KEY"] != "key-b" || env["BETA_FLAG"] != "1" {
		t.Fatalf("extraEnv = %v, want beta provider env", env)
	}
	if _, leaked := env["ALPHA_FLAG"]; leaked {
		t.Fatalf("extraEnv leaked active provider env: %v", env)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestCursorStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "agent",
		providers: []core.ProviderConfig{{Name: "alpha", APIKey: "key-a"}},
		activeIdx: 0,
	}
	_, err := a.StartProviderSession(context.Background(), "resume-1", "missing")
	if err == nil || !strings.Contains(err.Error(), `provider "missing" not found`) {
		t.Fatalf("err = %v, want provider not found", err)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed after failed start: %+v", a.GetActiveProvider())
	}
}
