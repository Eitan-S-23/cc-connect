package antigravity

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestProviderQuotaCredentialsMatchAGYEffectiveNativeEnvironment(t *testing.T) {
	p := core.ProviderConfig{Name: "selected", BaseURL: "https://selected.invalid", APIKey: "selected-key", Env: map[string]string{"GOOGLE_GEMINI_BASE_URL": "https://env.invalid", "GEMINI_API_KEY": "env-key", "CC_QUOTA_API": "sub2api"}}
	a := &Agent{configEnv: []string{"GEMINI_API_KEY=project-key"}, sessionEnv: []string{"GEMINI_API_KEY=session-key"}}
	c, ok := a.ProviderQuotaCredentials(p)
	if !ok || c.BaseURL != "https://env.invalid" || c.APIKey != "session-key" || c.API != "sub2api" {
		t.Fatal("AGY quota did not use selected native environment")
	}
}
