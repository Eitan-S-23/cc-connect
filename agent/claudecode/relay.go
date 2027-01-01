package claudecode

import (
	"errors"
	"maps"
	"os"
	"slices"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) RelayExecutionCeiling() string {
	switch a.GetMode() {
	case "plan", "dontAsk":
		return core.RelayReadOnly
	default:
		return core.RelayFullAccess
	}
}

// Full means retaining the receiver's native policy, not bypassing permissions.
func (a *Agent) RelayDelegationCeiling() string { return a.RelayExecutionCeiling() }

func (a *Agent) RelayReviewsInConversation() bool { return true }

func (a *Agent) RelayUnattendedToolConsent() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mode == "bypassPermissions" && os.Geteuid() != 0 && len(a.cliExtraArgs) == 0 && a.cmdArgsFlag == ""
}

// Reviewing an exact delegated request does not change native permission mode.
func (a *Agent) RelayToolReviewAutomatic() bool {
	switch a.GetMode() {
	case "", "default", "auto", "acceptEdits", "bypassPermissions":
		return true
	default:
		return false
	}
}

func (a *Agent) NewRelayReviewer() (core.Agent, error) {
	cloned, err := a.NewRelayExecutionAgent(core.RelayFullAccess)
	if err != nil {
		return nil, err
	}
	c := cloned.(*Agent)
	c.mode = "dontAsk"
	c.allowedTools, c.pluginDirs, c.sessionEnv = nil, nil, nil
	c.systemPrompt, c.appendSystemPrompt, c.platformPrompt = "", "", ""
	c.cliExtraArgs = []string{"--tools", "", "--strict-mcp-config", "--no-session-persistence"}
	return c, nil
}

func (a *Agent) RelayExecutionPresets() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.cliExtraArgs) > 0 || a.cmdArgsFlag != "" {
		return nil
	}
	// Claude permission modes do not provide an OS filesystem boundary.
	return []string{core.RelayFullAccess}
}

func (a *Agent) NewRelayExecutionAgent(preset string) (core.Agent, error) {
	if preset != core.RelayFullAccess {
		return nil, errors.New("claudecode: restricted relay execution is not supported")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.cliExtraArgs) > 0 || a.cmdArgsFlag != "" {
		return nil, errors.New("claudecode: wrapper arguments cannot guarantee an isolated relay session")
	}
	providers := slices.Clone(a.providers)
	for i := range providers {
		providers[i].Env = maps.Clone(providers[i].Env)
		providers[i].CodexHTTPHeaders = maps.Clone(providers[i].CodexHTTPHeaders)
		providers[i].Models = slices.Clone(providers[i].Models)
	}
	spawn := a.spawnOpts
	spawn.EnvAllowlist = slices.Clone(spawn.EnvAllowlist)
	return &Agent{protectionRequired: a.protectionRequired, relayClone: true, workDir: a.workDir, cmd: a.cmd, configEnv: slices.Clone(a.configEnv), model: a.model, reasoningEffort: a.reasoningEffort, mode: a.mode,
		allowedTools: slices.Clone(a.allowedTools), disallowedTools: slices.Clone(a.disallowedTools), maxContextTokens: a.maxContextTokens, providers: providers, activeIdx: a.activeIdx, sessionEnv: slices.Clone(a.sessionEnv),
		routerURL: a.routerURL, routerAPIKey: a.routerAPIKey, systemPrompt: a.systemPrompt, pluginDirs: slices.Clone(a.pluginDirs), appendSystemPrompt: a.appendSystemPrompt, lang: a.lang, platformPrompt: a.platformPrompt, ccDataDir: a.ccDataDir, spawnOpts: spawn}, nil
}
