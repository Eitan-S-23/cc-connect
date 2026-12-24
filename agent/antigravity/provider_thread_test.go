package antigravity

import (
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

func agyEnvMap(env []string) map[string]string {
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

func TestAgyStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", APIKey: "key-b", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	a := &Agent{
		workDir:   t.TempDir(),
		model:     "base-model",
		mode:      "plan",
		cmd:       "agy",
		providers: providers,
		activeIdx: 0,
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	as, ok := s.(*antigravitySession)
	if !ok {
		t.Fatalf("session type = %T, want *antigravitySession", s)
	}
	if as.model != "model-b" {
		t.Fatalf("model = %q, want model-b", as.model)
	}
	if got, _ := as.chatID.Load().(string); got != "resume-1" {
		t.Fatalf("resume chatID = %q, want resume-1", got)
	}
	env := agyEnvMap(as.extraEnv)
	if env["GEMINI_API_KEY"] != "key-b" || env["BETA_FLAG"] != "1" {
		t.Fatalf("extraEnv = %v, want beta provider env", env)
	}
	if _, leaked := env["ALPHA_FLAG"]; leaked {
		t.Fatalf("extraEnv leaked active provider env: %v", env)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestAgyStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "agy",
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

func TestAgyPinnedSessionEffortUsesPinnedProviderSnapshot(t *testing.T) {
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", Model: "model-a"},
		{Name: "beta", APIKey: "key-b", Model: "model-b"},
	}
	a := &Agent{
		workDir:   t.TempDir(),
		mode:      "plan",
		cmd:       "agy",
		providers: providers,
		activeIdx: 0,
		effort:    "high",
	}
	// 预置 provider beta 的推理强度缓存；active provider 仍是 alpha。
	a.mu.Lock()
	a.effortModel = "model-b"
	a.effortKey = a.catalogCommandForLocked(1).Key()
	a.effortLevels = []string{"low", "high"}
	a.mu.Unlock()

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	as := s.(*antigravitySession)
	if got := as.resolveEffort(context.Background()); got != "high" {
		t.Fatalf("pinned session effort = %q, want high from provider beta snapshot", got)
	}
	// active provider alpha 的模型不同，不应套用 beta 的推理强度缓存。
	if got := a.turnEffort(context.Background(), "model-b"); got != "" {
		t.Fatalf("active-provider effort lookup = %q, want empty for mismatched model", got)
	}
}
