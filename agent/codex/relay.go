package codex

import (
	"errors"
	"maps"
	"slices"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) RelayExecutionCeiling() string { return a.RelayDelegationCeiling() }

func (a *Agent) RelayReviewsInConversation() bool { return true }

func (a *Agent) RelayUnattendedToolConsent() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.relayConfigSupportedLocked() && normalizeMode(a.mode) == "yolo"
}

// These App Server feature switches change tool presentation, not the sandbox.
// Never carry daily arguments into an isolated execution adapter.
func (a *Agent) relayConfigSupportedLocked() bool {
	if a.permissionProfile != "" || normalizeAppServerURL(a.appServerURL) != "stdio://" {
		return false
	}
	if len(a.cliExtraArgs) > 0 && a.backend != "app_server" {
		return false
	}
	for i := 0; i < len(a.cliExtraArgs); i += 2 {
		if i+1 >= len(a.cliExtraArgs) || a.cliExtraArgs[i] != "--enable" {
			return false
		}
		switch a.cliExtraArgs[i+1] {
		case "default_mode_request_user_input", "code_mode":
		default:
			return false
		}
	}
	return true
}

func (a *Agent) RelayDelegationCeiling() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.relayConfigSupportedLocked() {
		return core.RelayReadOnly
	}
	switch normalizeMode(a.mode) {
	case "yolo":
		return core.RelayFullAccess
	case "auto-edit", "full-auto", "relay-workspace":
		return core.RelayWorkspace
	default:
		return core.RelayReadOnly
	}
}

func (a *Agent) NewRelayReviewer() (core.Agent, error) {
	cloned, err := a.NewRelayExecutionAgent(core.RelayReadOnly)
	if err != nil {
		return nil, err
	}
	c := cloned.(*Agent)
	c.sessionEnv, c.systemPrompt, c.appendPrompt = nil, "", ""
	return c, nil
}

func (a *Agent) RelayExecutionPresets() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	// Profiles, remote app-servers and extra CLI arguments can override the
	// sandbox. Do not advertise a boundary we cannot verify.
	if !a.relayConfigSupportedLocked() {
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
	if !a.relayConfigSupportedLocked() || preset != core.RelayFullAccess && relayProjectConfigPresent(a.workDir) {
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
	clone := &Agent{protectionRequired: a.protectionRequired,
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
	if a.protectionRequired != nil && a.protectionRequired() {
		// The protected launcher provisions an empty, scoped CLI home. Never
		// stage a copy of the daily account in a protected workspace.
		return clone, nil
	}
	if err := clone.prepareRelayHome(a.codexHome); err != nil {
		return nil, err
	}
	return clone, nil
}
