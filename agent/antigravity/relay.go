package antigravity

import (
	"errors"
	"maps"
	"slices"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) RelayUnattendedToolConsent() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mode == "yolo" && len(a.cliExtraArgs) == 0
}

func (a *Agent) RelayExecutionCeiling() string {
	if a.GetMode() == "plan" {
		return core.RelayReadOnly
	}
	return core.RelayFullAccess
}

func (a *Agent) RelayExecutionPresets() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.cliExtraArgs) > 0 {
		return nil
	}
	// Plan mode is not a verified filesystem boundary for this CLI.
	return []string{core.RelayFullAccess}
}

func (a *Agent) NewRelayExecutionAgent(preset string) (core.Agent, error) {
	if preset != core.RelayFullAccess {
		return nil, errors.New("antigravity: restricted relay execution is not supported")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.cliExtraArgs) > 0 {
		return nil, errors.New("antigravity: wrapper arguments cannot guarantee a fresh relay session")
	}
	providers := slices.Clone(a.providers)
	for i := range providers {
		providers[i].Env = maps.Clone(providers[i].Env)
		providers[i].CodexHTTPHeaders = maps.Clone(providers[i].CodexHTTPHeaders)
		providers[i].Models = slices.Clone(providers[i].Models)
	}
	return &Agent{
		relayClone: true, workDir: a.workDir, model: a.model, modelOverride: a.modelOverride,
		modelProvider: a.modelProvider, effort: a.effort, effortModel: a.effortModel,
		effortKey: a.effortKey, effortLevels: slices.Clone(a.effortLevels), effortVerified: a.effortVerified,
		mode: "yolo", cmd: a.cmd, configEnv: slices.Clone(a.configEnv), timeout: a.timeout,
		providers: providers, activeIdx: a.activeIdx, sessionEnv: slices.Clone(a.sessionEnv),
	}, nil
}
