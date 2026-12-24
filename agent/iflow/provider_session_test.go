package iflow

import (
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

func iflowEnvMap(env []string) map[string]string {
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

func TestIflowStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", BaseURL: "https://alpha.example", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", APIKey: "key-b", BaseURL: "https://beta.example", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	a := &Agent{
		workDir:        t.TempDir(),
		model:          "base-model",
		mode:           "default",
		cmd:            "iflow",
		toolTimeoutSec: 42,
		providers:      providers,
		activeIdx:      0,
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	is, ok := s.(*iflowSession)
	if !ok {
		t.Fatalf("session type = %T, want *iflowSession", s)
	}
	if is.model != "model-b" {
		t.Fatalf("model = %q, want model-b", is.model)
	}
	if is.toolTimeoutSec != 42 {
		t.Fatalf("toolTimeoutSec = %d, want 42", is.toolTimeoutSec)
	}
	if got, _ := is.sessionID.Load().(string); got != "resume-1" {
		t.Fatalf("resume sessionID = %q, want resume-1", got)
	}
	env := iflowEnvMap(is.extraEnv)
	if env["IFLOW_API_KEY"] != "key-b" || env["IFLOW_BASE_URL"] != "https://beta.example" || env["BETA_FLAG"] != "1" {
		t.Fatalf("extraEnv = %v, want beta provider env", env)
	}
	if _, leaked := env["ALPHA_FLAG"]; leaked {
		t.Fatalf("extraEnv leaked active provider env: %v", env)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestIflowStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "iflow",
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
