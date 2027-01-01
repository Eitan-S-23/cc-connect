package claudecode

import (
	"github.com/chenhg5/cc-connect/core"
	"os"
)

func (a *Agent) ProviderQuotaCredentials(p core.ProviderConfig) (core.QuotaCredentials, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.protectionRequired != nil && a.protectionRequired() {
		return core.QuotaCredentials{}, false
	}
	// Resolve the upstream, not the local thinking-rewrite proxy.
	env := append([]string(nil), a.configEnv...)
	if p.BaseURL != "" {
		env = append(env, "ANTHROPIC_BASE_URL="+p.BaseURL)
	}
	if p.APIKey != "" {
		env = append(env, "ANTHROPIC_AUTH_TOKEN="+p.APIKey, "ANTHROPIC_API_KEY=")
	}
	for name, value := range p.Env {
		env = append(env, name+"="+value)
	}
	env = core.MergeEnv(core.MergeEnv(os.Environ(), env), a.sessionEnv)
	baseURL := core.EnvLast(env, "ANTHROPIC_BASE_URL")
	key := core.EnvLast(env, "ANTHROPIC_AUTH_TOKEN")
	if key == "" {
		key = core.EnvLast(env, "ANTHROPIC_API_KEY")
	}
	if a.routerURL != "" || a.routerAPIKey != "" {
		return core.QuotaCredentials{}, false
	}
	return core.QuotaCredentialsForProvider(p, baseURL, key)
}
