package core

import (
	"errors"
	"slices"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const (
	RelayReadOnly   = "readonly"
	RelayWorkspace  = "workspace"
	RelayFullAccess = "full"
)

// RelayExecutionAgent creates a new adapter with an enforced task boundary.
// Neither the normal chat's mode nor its existing session may be reused.
type RelayExecutionAgent interface {
	RelayExecutionPresets() []string
	NewRelayExecutionAgent(preset string) (Agent, error)
}

func relayExecutionAgent(agent Agent, preset string) (Agent, error) {
	capable, ok := agent.(RelayExecutionAgent)
	if !ok || !slices.Contains(capable.RelayExecutionPresets(), preset) {
		return nil, errors.New("relay: execution preset is not supported by this agent")
	}
	return capable.NewRelayExecutionAgent(preset)
}

func relayExecutionPresets(agent Agent) []string {
	// Continuing a normal session uses its existing permission policy. Only
	// narrower, isolated execution requires an adapter capability contract.
	var presets []string
	if capable, ok := agent.(RelayExecutionAgent); ok {
		for _, preset := range capable.RelayExecutionPresets() {
			if !slices.Contains(presets, preset) {
				presets = append(presets, preset)
			}
		}
	}
	if !slices.Contains(presets, RelayFullAccess) {
		presets = append(presets, RelayFullAccess)
	}
	return presets
}

func (rm *RelayManager) enforceRelayExecution() {
	rm.tasksMu.Lock()
	turns := make([]*relayTurn, 0, len(rm.turns))
	for _, turn := range rm.turns {
		turns = append(turns, turn)
	}
	rm.tasksMu.Unlock()
	for _, turn := range turns {
		if turn.authorize == nil || turn.authorize() == nil || !turn.active() {
			continue
		}
		turn.mu.Lock()
		key := turn.key
		turn.mu.Unlock()
		if !turn.engine.stopInteractiveSessionTask(key, false, turn) {
			turn.requestStop()
		}
	}
	tasks, err := rm.tasks.List()
	if err != nil {
		return
	}
	for _, task := range tasks {
		if task.SourceNode != rm.tasks.Node || task.TargetNode == rm.tasks.Node || task.SourceRoute.Session == "" || task.Terminal() || task.State == "stop_requested" {
			continue
		}
		project := task.SourceRoute.Project
		if project == "" {
			project = task.SourceProject
		}
		valid := false
		rm.peersMu.Lock()
		for _, binding := range rm.remote.Bindings[relaySourceKey(project, task.SourceRoute.Session)] {
			if !binding.Disabled && !operationDenied(binding.DeniedOperations, "submit") && binding.Node == task.TargetNode && binding.Project == task.TargetProject && binding.Preset == task.Preset && binding.BindingID == task.BindingID {
				valid = true
				break
			}
		}
		rm.peersMu.Unlock()
		if !valid {
			_ = rm.tasks.Update(task.ID, func(current *relaytask.Task) error {
				if !current.Terminal() {
					current.State = "stop_requested"
				}
				return nil
			})
		}
	}
}
