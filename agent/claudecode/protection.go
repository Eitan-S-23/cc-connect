package claudecode

import (
	"context"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

var _ core.CredentialProtectionAgent = (*Agent)(nil)

func (a *Agent) SetCredentialProtectionCheck(required func() bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.protectionRequired = required
}

// Host-side probes can otherwise combine a custom endpoint with an unrelated
// key from the daemon environment or start a second unprotected CLI.
func (a *Agent) protectionEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.protectionRequired != nil && a.protectionRequired()
}

func (a *Agent) guardConfigLocked(r core.ProtectionRequest) (credentialguard.Config, error) {
	if a.spawnOpts.IsolationMode() || a.cmdArgsFlag != "" || len(a.cliExtraArgs) != 0 || len(a.pluginDirs) != 0 || a.routerURL != "" || a.routerAPIKey != "" {
		return credentialguard.Config{}, credentialguard.ErrRuntime
	}
	p := r.Provider
	if len(p.Env) != 0 || p.Thinking != "" || len(p.CodexHTTPHeaders) != 0 || p.CodexWireAPI != "" {
		return credentialguard.Config{}, credentialguard.ErrEndpoint
	}
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		base = "https://api.anthropic.com"
	}
	return credentialguard.Config{
		Access:   r.Access,
		Binary:   a.cmd,
		Endpoint: credentialguard.Endpoint{Protocol: credentialguard.Messages, Key: p.APIKey, BaseURL: base, Bearer: p.BaseURL != ""},
		WorkDir:  a.workDir, DataDir: r.DataDir, Scope: r.Scope, PrivatePaths: []string{r.ConfigPath, a.ccDataDir},
	}, nil
}

func (a *Agent) CheckCredentialProtection(ctx context.Context, r core.ProtectionRequest) error {
	a.mu.RLock()
	cfg, err := a.guardConfigLocked(r)
	a.mu.RUnlock()
	if err != nil {
		return err
	}
	return cfg.Check(ctx)
}

func (a *Agent) StartProtectedSession(ctx context.Context, id string, r core.ProtectionRequest) (core.AgentSession, error) {
	a.mu.RLock()
	cfg, err := a.guardConfigLocked(r)
	bin, mode, model, effort := a.cmd, a.mode, a.model, a.reasoningEffort
	prompt, appendPrompt, platformPrompt := a.systemPrompt, a.appendSystemPrompt, a.platformPrompt
	allow, deny := slices.Clone(a.allowedTools), slices.Clone(a.disallowedTools)
	maxTokens, lang := a.maxContextTokens, a.lang
	a.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	if r.Provider.Model != "" {
		model = r.Provider.Model
	}
	proxy, err := credentialguard.Prepare(ctx, cfg)
	if err != nil {
		return nil, err
	}
	appendPrompt = strings.TrimSpace(appendPrompt + "\n" + r.ToolInstructions)
	s, err := newClaudeSession(credentialguard.WithProcess(ctx, proxy), cfg.WorkDir, bin, nil, "", model, effort, id, mode, prompt, appendPrompt, allow, deny, nil, nil, platformPrompt, false, core.SpawnOptions{}, maxTokens, "", lang)
	if err != nil {
		proxy.Close()
		return nil, credentialguard.ErrRuntime
	}
	return s, nil
}
