package core

import (
	"errors"
	"slices"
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
	if capable, ok := agent.(RelayExecutionAgent); ok {
		return append([]string(nil), capable.RelayExecutionPresets()...)
	}
	return nil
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
}
