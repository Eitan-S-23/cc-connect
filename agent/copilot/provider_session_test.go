package copilot

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

func TestCopilotStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	providers := []core.ProviderConfig{
		{Name: "alpha", APIKey: "key-a", BaseURL: "https://alpha.example/v1", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", APIKey: "key-b", BaseURL: "https://beta.example/v1", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	a := &Agent{
		workDir:   t.TempDir(),
		model:     "base-model",
		mode:      "default",
		cmd:       self,
		providers: providers,
		activeIdx: 0,
		configEnv: []string{
			"CC_MOCK_COPILOT_MODE=provider_session",
			"CC_MOCK_EXPECT_SESSION=resume-1",
			"CC_MOCK_EXPECT_MODEL=model-b",
			"CC_MOCK_EXPECT_BASE_URL=https://beta.example/v1",
			"CC_MOCK_EXPECT_API_KEY=key-b",
		},
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	cs, ok := s.(*copilotSession)
	if !ok {
		t.Fatalf("session type = %T, want *copilotSession", s)
	}
	if cs.model != "model-b" {
		t.Fatalf("model = %q, want model-b", cs.model)
	}
	if cs.provider == nil || cs.provider.BaseURL != "https://beta.example/v1" || cs.provider.APIKey != "key-b" {
		t.Fatalf("provider = %+v, want beta wire config", cs.provider)
	}
	if got, _ := cs.sessionID.Load().(string); got != "resume-1" {
		t.Fatalf("resume sessionID = %q, want resume-1", got)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestCopilotStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "copilot",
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
