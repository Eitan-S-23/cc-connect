package codex

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestProviderQuotaCredentialsPinSelectedCodexRouteAndKey(t *testing.T) {
	a := &Agent{configEnv: []string{"OPENAI_API_KEY=project-key"}, sessionEnv: []string{"OPENAI_API_KEY=session-key"}}
	p := core.ProviderConfig{Name: "selected", BaseURL: "https://selected.invalid", APIKey: "selected-key", Env: map[string]string{"CC_QUOTA_API": "newapi"}}
	c, ok := a.ProviderQuotaCredentials(p)
	if !ok || c.BaseURL != p.BaseURL || c.APIKey != p.APIKey || c.API != "newapi" {
		t.Fatal("Codex quota ignored its explicit native route/key")
	}
	p.APIKey = ""
	c, ok = a.ProviderQuotaCredentials(p)
	if !ok || c.APIKey != "session-key" {
		t.Fatal("Codex native environment fallback ignored session precedence")
	}
}
