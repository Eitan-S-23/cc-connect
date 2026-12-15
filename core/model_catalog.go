package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Each project owns its store. Agent/provider names isolate catalogs without
// storing endpoints or credentials; a missing provider has a distinct key.
func modelCatalogScope(agent Agent) string {
	parts := []string{agent.Name()}
	if providers, ok := agent.(ProviderSwitcher); ok {
		if active := providers.GetActiveProvider(); active != nil {
			parts = append(parts, active.Name)
		}
	}
	key, _ := json.Marshal(parts)
	return string(key)
}

func (e *Engine) modelCatalogStore() *ProjectStateStore {
	if e.projectState != nil {
		return e.projectState
	}
	return e.transientModelCatalog
}

func (ps *ProjectStateStore) rememberedModels(scope string) []string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return append([]string(nil), ps.state.RememberedModels[scope]...)
}

func (ps *ProjectStateStore) withRememberedModel(scope, model string, apply func() error) error {
	return ps.withModelSelection(scope, model, "", "", apply)
}

// The catalog and selection are one state update, even on re-selection of a
// known model. Clone only changed maps so we can undo a failed config write.
// apply must not re-enter ps.
func (ps *ProjectStateStore) withModelSelection(scope, model, fallbackAgent, workspace string, apply func() error) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state
	known := previous.RememberedModels[scope]
	found := slices.ContainsFunc(known, func(m string) bool { return strings.EqualFold(m, model) })
	updateFallback := fallbackAgent != "" && previous.AgentPreferences[fallbackAgent][""].FallbackModel != model
	updateWorkspace := workspace != "" && previous.WorkspaceModelOverrides[workspace] != model
	if found && !updateFallback && !updateWorkspace {
		return apply()
	}
	if !found {
		ps.state.RememberedModels = maps.Clone(previous.RememberedModels)
		if ps.state.RememberedModels == nil {
			ps.state.RememberedModels = make(map[string][]string)
		}
		ps.state.RememberedModels[scope] = append(slices.Clone(known), model)
	}
	if updateFallback {
		ps.updateAgentPreferencesLocked(fallbackAgent, "", func(p *AgentPreferences) { p.FallbackModel = model })
	}
	if updateWorkspace {
		ps.state.WorkspaceModelOverrides = maps.Clone(previous.WorkspaceModelOverrides)
		if ps.state.WorkspaceModelOverrides == nil {
			ps.state.WorkspaceModelOverrides = make(map[string]string)
		}
		ps.state.WorkspaceModelOverrides[workspace] = model
	}
	if err := ps.saveLocked(); err != nil {
		ps.state = previous
		return fmt.Errorf("save model catalog: %w", err)
	}
	if err := apply(); err != nil {
		updated := ps.state
		ps.state = previous
		if rollbackErr := ps.saveLocked(); rollbackErr != nil {
			ps.state = updated
			return fmt.Errorf("%w; model catalog rollback failed: %v", err, rollbackErr)
		}
		return err
	}
	return nil
}

func (e *Engine) availableModels(ctx context.Context, agent Agent) []ModelOption {
	switcher, ok := agent.(ModelSwitcher)
	if !ok {
		return nil
	}
	var discovered []ModelOption
	if refresher, ok := agent.(ModelRefresher); ok {
		if store := e.modelCatalogStore(); store != nil {
			discovered = store.refreshedModels(modelRefreshScope(agent, refresher)).Models
		}
	}
	if len(discovered) == 0 {
		discovered = switcher.AvailableModels(ctx)
	}
	var remembered []string
	if store := e.modelCatalogStore(); store != nil {
		remembered = store.rememberedModels(modelCatalogScope(agent))
	}
	return mergeModelCatalog(discovered, remembered, switcher.GetModel())
}

// Preserve discovery order, aliases and descriptions, then append remembered
// models and the current selection. Numbered choices use this same list.
func mergeModelCatalog(discovered []ModelOption, remembered []string, current string) []ModelOption {
	result := make([]ModelOption, 0, len(discovered)+len(remembered)+1)
	seen := make(map[string]bool)
	add := func(model ModelOption) {
		model.Name = strings.TrimSpace(model.Name)
		key := strings.ToLower(model.Name)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		result = append(result, model)
	}
	for _, model := range discovered {
		add(model)
	}
	for _, name := range remembered {
		add(ModelOption{Name: name})
	}
	add(ModelOption{Name: current})
	return result
}

func (e *Engine) switchModelOnAgent(agent Agent, target string, persistConfig bool) (string, error) {
	return e.selectModel(agent, target, persistConfig, "")
}

func (e *Engine) switchModelForSession(agent Agent, target, interactiveKey, sessionKey string) (string, error) {
	workspace := ""
	if e.projectState != nil && e.multiWorkspace && agent != e.agent {
		workspace = workspaceModelOverrideKey(interactiveKey, sessionKey, agent)
		if workspace == "" {
			return "", fmt.Errorf("cannot resolve workspace for model selection")
		}
	}
	return e.selectModel(agent, target, agent == e.agent, workspace)
}

func (e *Engine) selectModel(agent Agent, target string, persistConfig bool, workspace string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("model name is empty")
	}
	if _, ok := agent.(ModelSwitcher); !ok {
		return target, nil
	}
	resolved := target
	apply := func() error {
		var err error
		resolved, err = e.applyModelOnAgent(agent, target, persistConfig)
		return err
	}
	if store := e.modelCatalogStore(); store != nil {
		fallbackAgent := ""
		if _, supported := agent.(ModelFallbackRestorer); supported && persistConfig && agent == e.agent {
			fallbackAgent = agent.Name()
		}
		if err := store.withModelSelection(modelCatalogScope(agent), target, fallbackAgent, workspace, apply); err != nil {
			return "", err
		}
	} else if err := apply(); err != nil {
		return "", err
	}
	return resolved, nil
}
