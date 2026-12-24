package kimi

import (
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

func TestKimiStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", APIKey: "key-b", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	a := &Agent{
		workDir:   t.TempDir(),
		model:     "base-model",
		mode:      "default",
		cmd:       "kimi",
		providers: providers,
		activeIdx: 0,
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	ks, ok := s.(*kimiSession)
	if !ok {
		t.Fatalf("session type = %T, want *kimiSession", s)
	}
	if ks.model != "model-b" {
		t.Fatalf("model = %q, want model-b", ks.model)
	}
	if got, _ := ks.sessionID.Load().(string); got != "resume-1" {
		t.Fatalf("resume sessionID = %q, want resume-1", got)
	}
	env := envSliceToMap(ks.extraEnv)
	if env["KIMI_API_KEY"] != "key-b" || env["BETA_FLAG"] != "1" {
		t.Fatalf("extraEnv = %v, want beta provider env", env)
	}
	if _, leaked := env["ALPHA_FLAG"]; leaked {
		t.Fatalf("extraEnv leaked active provider env: %v", env)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestKimiStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "kimi",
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
