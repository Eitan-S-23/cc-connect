package claudecode

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestProviderQuotaCredentialsUseNativeUpstreamAndSessionPrecedence(t *testing.T) {
	p := core.ProviderConfig{BaseURL: "https://provider.invalid", APIKey: "provider-key", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://env.invalid", "ANTHROPIC_AUTH_TOKEN": "env-key", "CC_QUOTA_API": "sub2api"}}
	a := &Agent{configEnv: []string{"ANTHROPIC_BASE_URL=https://project.invalid", "ANTHROPIC_AUTH_TOKEN=project-key"}, sessionEnv: []string{"ANTHROPIC_BASE_URL=https://session.invalid", "ANTHROPIC_AUTH_TOKEN=session-key"}}
	c, ok := a.ProviderQuotaCredentials(p)
	if !ok || c.BaseURL != "https://session.invalid" || c.APIKey != "session-key" || c.API != "sub2api" {
		t.Fatal("quota did not use actual native upstream environment")
	}
	a.routerURL = "http://127.0.0.1:3456"
	if _, ok := a.ProviderQuotaCredentials(p); ok {
		t.Fatal("router-owned key was treated as an upstream quota key")
	}
}
