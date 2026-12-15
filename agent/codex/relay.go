package codex

import (
	"errors"
	"maps"
	"slices"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) RelayExecutionPresets() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	// Profiles, remote app-servers and extra CLI arguments can override the
	// sandbox. Do not advertise a boundary we cannot verify.
	if a.permissionProfile != "" || normalizeAppServerURL(a.appServerURL) != "stdio://" || len(a.cliExtraArgs) != 0 {
		return nil
	}
	if relayProjectConfigPresent(a.workDir) {
		return []string{core.RelayFullAccess}
	}
	return []string{core.RelayReadOnly, core.RelayWorkspace, core.RelayFullAccess}
}

func (a *Agent) NewRelayExecutionAgent(preset string) (core.Agent, error) {
	if !slices.Contains(a.RelayExecutionPresets(), preset) {
		return nil, errors.New("codex: unsupported relay execution boundary")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.permissionProfile != "" || normalizeAppServerURL(a.appServerURL) != "stdio://" || len(a.cliExtraArgs) != 0 || preset != core.RelayFullAccess && relayProjectConfigPresent(a.workDir) {
		return nil, errors.New("codex: relay execution configuration changed")
	}
	mode := "relay-readonly"
	switch preset {
	case core.RelayWorkspace:
		mode = "relay-workspace"
	case core.RelayFullAccess:
		mode = "yolo"
	}
	providers := append([]core.ProviderConfig(nil), a.providers...)
	for i := range providers {
		providers[i].Env = maps.Clone(providers[i].Env)
		providers[i].CodexHTTPHeaders = maps.Clone(providers[i].CodexHTTPHeaders)
		providers[i].Models = append([]core.ModelOption(nil), providers[i].Models...)
	}
	clone := &Agent{
		workDir: a.workDir, model: a.model, reasoningEffort: a.reasoningEffort,
		speedMode: a.speedMode,
		mode:      mode, backend: a.backend, codexHome: a.codexHome,
		systemPrompt: a.systemPrompt, appendPrompt: a.appendPrompt, cmd: a.cmd,
		providers: providers, activeIdx: a.activeIdx,
		configEnv: append([]string(nil), a.configEnv...), sessionEnv: append([]string(nil), a.sessionEnv...),
		requestUserInputTimeout: a.requestUserInputTimeout,
	}
	if preset != core.RelayFullAccess {
		clone.backend = "app_server"
	}
	if err := clone.prepareRelayHome(a.codexHome); err != nil {
		return nil, err
	}
	return clone, nil
}
