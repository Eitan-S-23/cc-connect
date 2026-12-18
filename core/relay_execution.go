package core

import (
	"errors"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const (
	RelayReadOnly   = "readonly"
	RelayWorkspace  = "workspace"
	RelayFullAccess = "full"
)

func narrowRelay(limits ...string) (string, error) {
	bound := RelayFullAccess
	for _, limit := range limits {
		switch limit {
		case "", RelayFullAccess:
		case RelayWorkspace:
			if bound == RelayFullAccess {
				bound = limit
			}
		case RelayReadOnly:
			bound = limit
		default:
			return "", errors.New("relay: unknown execution boundary")
		}
	}
	return bound, nil
}

// Interactive modes cannot delegate unreviewed shell access.
func delegationMode(a Agent) string {
	if adapter, ok := a.(interface{ RelayDelegationCeiling() string }); ok {
		if cap := adapter.RelayDelegationCeiling(); cap != "" {
			return cap
		}
		return RelayReadOnly
	}
	if mode, ok := a.(interface{ GetMode() string }); ok {
		switch strings.ToLower(mode.GetMode()) {
		case "yolo", "bypasspermissions":
			return RelayFullAccess
		case "relay-workspace", "workspace-write":
			return RelayWorkspace
		}
	}
	return RelayReadOnly
}

// Preset is the binding identity. Ceiling is the independent, immutable
// per-dispatch cap. Never rewrite the binding to accommodate a narrower task.
func (rm *RelayManager) delegationLimit(req RelayRequest, route *relaytask.Route, preset string) (string, error) {
	rm.mu.RLock()
	e := rm.engines[req.From]
	rm.mu.RUnlock()
	if e == nil {
		return "", errors.New("relay: missing supervisor")
	}
	a, _ := e.sessionContextForKey(route.Session)
	limits := []string{delegationMode(a), preset, req.Limit}
	if req.parentTask != "" {
		prev, err := rm.ownedTask(req.From, route.Session, req.parentTask)
		if err != nil {
			return "", err
		}
		limits = append(limits, prev.Ceiling, prev.Preset)
		if route.SupervisorID == "" {
			route.SupervisorID = prev.SourceRoute.SupervisorID
		}
	}
	if route.SupervisorID != "" {
		parent, err := rm.receivedTask(req.From, route.Session, route.SupervisorID)
		if err != nil || parent.State != "running" || parent.StopRequested {
			return "", errors.New("relay: supervising task is inactive")
		}
		limits = append(limits, parent.Ceiling, parent.Preset)
	}
	return narrowRelay(limits...)
}

func relayBoundary(a Agent, r relaytask.Request) (string, error) {
	bound, err := narrowRelay(r.Ceiling, r.Preset)
	if adapter, ok := a.(interface{ RelayExecutionCeiling() string }); ok && err == nil {
		return narrowRelay(bound, adapter.RelayExecutionCeiling())
	}
	if err != nil || bound == RelayFullAccess {
		// The normal session retains its own permission policy.
		return bound, err
	}
	return narrowRelay(bound, delegationMode(a))
}

func (rm *RelayManager) delegationStillAllowed(t *relaytask.Task) bool {
	project := t.SourceRoute.Project
	if project == "" {
		project = t.SourceProject
	}
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil {
		return false
	}
	a, _ := e.sessionContextForKey(t.SourceRoute.Session)
	cap, err := narrowRelay(t.Ceiling, delegationMode(a))
	return err == nil && cap == t.Ceiling
}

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
		if task.SourceNode == rm.tasks.Node && (task.State == "running" || task.State == relayWaitingChildren) && task.Ceiling != "" && !rm.delegationStillAllowed(&task) {
			if task.TargetNode == rm.tasks.Node {
				_, _ = rm.StopTask(task.SourceRoute.Project, task.SourceRoute.Session, task.ID)
			} else {
				_ = rm.tasks.Update(task.ID, func(v *relaytask.Task) error {
					if !v.Terminal() {
						v.StopRequested = true
						v.State = "stop_requested"
					}
					return nil
				})
			}
			continue
		}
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
