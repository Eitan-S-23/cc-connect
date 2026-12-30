package antigravity

import (
	"github.com/chenhg5/cc-connect/core"
	"os"
)

func (a *Agent) ProviderQuotaCredentials(p core.ProviderConfig) (core.QuotaCredentials, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	env := core.MergeEnv(core.MergeEnv(core.MergeEnv(os.Environ(), a.configEnv), a.providerEnvForLocked(p)), a.sessionEnv)
	return core.QuotaCredentialsForProvider(p, core.EnvLast(env, "GOOGLE_GEMINI_BASE_URL"), core.EnvLast(env, "GEMINI_API_KEY"))
}
