package codex

import "github.com/chenhg5/cc-connect/core"

func (a *Agent) ProviderQuotaCredentials(p core.ProviderConfig) (core.QuotaCredentials, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.protectionRequired != nil && a.protectionRequired() {
		return core.QuotaCredentials{}, false
	}
	env := core.MergeEnv(core.MergeEnv(a.configEnv, providerEnv(p)), a.sessionEnv)
	key := p.APIKey
	if key == "" {
		key = core.EnvLast(env, "OPENAI_API_KEY")
	}
	return core.QuotaCredentialsForProvider(p, p.BaseURL, key)
}
