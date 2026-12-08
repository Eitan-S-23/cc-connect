package core

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

var relayBindingOperations = []string{"submit", "query", "stop", "input", "artifact", "read"}

func operationDenied(denied, operation string) bool {
	return slices.Contains(strings.Fields(denied), operation)
}

func setOperationDenied(current, operation string, deny bool) string {
	ops := strings.Fields(current)
	ops = slices.DeleteFunc(ops, func(op string) bool { return op == operation })
	if deny {
		ops = append(ops, operation)
	}
	sort.Strings(ops)
	return strings.Join(slices.Compact(ops), " ")
}

func sameLiveExecutionLink(current, expected relayLiveLink) bool {
	if current.Disabled || operationDenied(current.DeniedOperations, "submit") {
		return false
	}
	current.ChangeID, expected.ChangeID = "", ""
	current.DeniedOperations, expected.DeniedOperations = "", ""
	return current == expected
}

// These are source-chat restrictions, intersected with receiver grants. Clearing
// one restriction never grants a remote share or expands the receiving Agent.
func (rm *RelayManager) taskOperationAllowed(task *relaytask.Task, operation string) error {
	project := task.SourceRoute.Project
	if project == "" {
		project = task.SourceProject
	}
	key := relaySourceKey(project, task.SourceRoute.Session)
	denied := ""
	if task.TargetNode == rm.tasks.Node {
		target := rm.localProject(task.TargetProject)
		rm.mu.RLock()
		binding, ok := rm.live.Links[key][target]
		rm.mu.RUnlock()
		if ok && binding.BindingID == task.BindingID {
			denied = binding.DeniedOperations
		}
	} else {
		rm.peersMu.Lock()
		for _, binding := range rm.remote.Bindings[key] {
			if binding.Node == task.TargetNode && binding.Project == task.TargetProject && binding.BindingID == task.BindingID {
				denied = binding.DeniedOperations
				break
			}
		}
		rm.peersMu.Unlock()
	}
	if operationDenied(denied, operation) {
		return fmt.Errorf("relay: %s is blocked for this project binding; review /relay project bindings", operation)
	}
	return nil
}
