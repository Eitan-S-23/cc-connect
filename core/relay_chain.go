package core

import (
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const relayWaitingChildren = "waiting_children"

// Children are recorded only on the delegating instance. A worker can release
// its native turn without sealing the upstream result or holding a chat lock.
func (rm *RelayManager) settleChains(tasks []relaytask.Task) {
	var byID map[string]*relaytask.Task
	for i := range tasks {
		parent := &tasks[i]
		if parent.TargetNode != rm.tasks.Node || parent.State != relayWaitingChildren {
			continue
		}
		if parent.StopRequested {
			if err := rm.stopWaitingParent(parent.ID); err != nil {
				slog.Warn("relay: cannot stop waiting task", "error", err)
			}
			continue
		}
		if byID == nil {
			byID = make(map[string]*relaytask.Task, len(tasks))
			for j := range tasks {
				byID[tasks[j].ID] = &tasks[j]
			}
		}
		state, problem := chainOutcome(parent, byID)
		if state == "" {
			continue
		}
		err := rm.tasks.Update(parent.ID, func(t *relaytask.Task) error {
			if t.State != relayWaitingChildren || t.StopRequested {
				return nil
			}
			t.State, t.Error = state, problem
			return nil
		})
		if err != nil {
			slog.Warn("relay: cannot finalize child results", "task", parent.ID, "error", err)
			continue
		}
		rm.wakeTasks()
	}
}

func chainOutcome(parent *relaytask.Task, byID map[string]*relaytask.Task) (string, string) {
	if time.Now().After(parent.Expires) {
		return "unknown", "relay: child completion not confirmed before expiry"
	}
	state, problem := "completed", ""
	for _, id := range parent.Children {
		child := byID[id]
		if child == nil || child.SourceRoute.SupervisorID != parent.ID {
			state, problem = "unknown", "relay: missing child receipt"
			continue
		}
		if !child.Terminal() {
			return "", ""
		}
		// A synchronous result was already returned to the worker. Only
		// propagate status, never another project's private output or inputs.
		if child.ToolReturned || state == "unknown" {
			continue
		}
		if child.State == "unknown" || child.State == "fenced" {
			state, problem = "unknown", "relay: child execution outcome unconfirmed"
		} else if child.State != "completed" || child.StopRequested {
			state, problem = "interrupted", "relay: child task did not complete ("+child.State+")"
		}
	}
	return state, problem
}

// The original worker process may already have returned. Recheck the exact
// upstream route and grants on every poll, without reviving an agent session.
func (rm *RelayManager) waitingSupervisor(child *relaytask.Task) (*relaytask.Task, error) {
	r := child.SourceRoute
	t, err := rm.receivedTask(r.Project, r.Session, r.SupervisorID)
	if err != nil {
		return nil, err
	}
	if t.State != relayWaitingChildren || t.StopRequested || time.Now().After(t.Expires) || !slices.Contains(t.Children, child.ID) {
		return nil, errors.New("relay: inactive parent task")
	}
	rm.mu.RLock()
	inbox := rm.live.Inboxes[r.Project]
	rm.mu.RUnlock()
	if inbox.SessionKey != r.Session || inbox.UserID != t.TargetRoute.User || inbox.Platform != t.TargetRoute.Platform || !rm.LiveEnabled() {
		return nil, errors.New("relay: changed supervisor inbox")
	}
	if t.SourceNode == rm.tasks.Node {
		if !rm.sourceStillBound(t) || rm.taskOperationAllowed(t, "submit") != nil {
			return nil, errors.New("relay: parent binding revoked")
		}
	} else {
		if t.InboxGeneration != rm.inboxGeneration(r.Project) {
			return nil, errors.New("relay: supervisor inbox changed")
		}
		if err := rm.ensurePeers(); err != nil {
			return nil, err
		}
		if err := rm.peers.CheckBindingExecution(t.SourceNode, t.SourceProject, t.TargetProject, t.Preset, t.BindingID); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (rm *RelayManager) stopWaitingParent(id string) error {
	return rm.tasks.Update(id, func(t *relaytask.Task) error {
		if t.State == relayWaitingChildren {
			t.StopRequested = true
			t.State = "interrupted"
			t.Error = "relay: stopped while waiting for child tasks"
		}
		return nil
	})
}
