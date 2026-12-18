package core

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (rm *RelayManager) peerImpact(node string) ([]string, int, int, error) {
	projects := map[string]bool{}
	bindings := 0
	rm.peersMu.Lock()
	for _, group := range rm.remote.Bindings {
		for _, binding := range group {
			if binding.Node == node {
				bindings++
				projects[binding.SourceProject] = true
			}
		}
	}
	rm.peersMu.Unlock()
	tasks, err := rm.tasks.List()
	if err != nil {
		return nil, 0, 0, err
	}
	running := 0
	for _, task := range tasks {
		if !task.Terminal() && (task.SourceNode == node || task.TargetNode == node) {
			running++
			if task.SourceNode == node {
				projects[task.TargetProject] = true
			} else {
				projects[task.SourceProject] = true
			}
		}
	}
	var names []string
	for name := range projects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, bindings, running, nil
}

func (rm *RelayManager) requestPeerTaskStops(node string) {
	tasks, err := rm.tasks.List()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(rm.taskCtx, 5*time.Second)
	defer cancel()
	for _, task := range tasks {
		if task.Terminal() || task.SourceNode != node && task.TargetNode != node {
			continue
		}
		if task.TargetNode == rm.tasks.Node && task.State == relayWaitingChildren {
			if err := rm.stopWaitingParent(task.ID); err != nil {
				slog.Warn("relay: unable to stop waiting parent", "error", err)
			}
			continue
		}
		_ = rm.tasks.Update(task.ID, func(t *relaytask.Task) error {
			if !t.Terminal() {
				t.State = "stop_requested"
			}
			return nil
		})
		if task.TargetNode == rm.tasks.Node {
			rm.tasksMu.Lock()
			turn := rm.turns[task.ID]
			rm.tasksMu.Unlock()
			if turn != nil {
				turn.mu.Lock()
				key := turn.key
				turn.mu.Unlock()
				if !turn.engine.stopInteractiveSessionTask(key, false, turn) {
					turn.requestStop()
				}
			}
		} else if ctx.Err() == nil {
			var result relayWireResult
			if rm.peers.Call(ctx, node, "stop", relayWireRequest{Source: task.SourceProject, Target: task.TargetProject, ID: task.ID}, &result) == nil {
				_ = rm.receiveRemoteResult(result)
			}
		}
	}
}

func (rm *RelayManager) pauseManagedPeer(node string, paused bool) error {
	if err := rm.peers.PausePeer(node, paused); err != nil {
		return err
	}
	if paused {
		rm.requestPeerTaskStops(node)
	} else {
		return rm.resumeBindingReconciliation(node)
	}
	return nil
}

func (rm *RelayManager) unpairManagedPeer(node string) error {
	if err := rm.peers.PausePeer(node, true); err != nil {
		return err
	}
	if err := rm.updateManagement(func(s *relayManagementState) error {
		for id, edge := range s.Edges {
			if edge.Intent.Source.Node == node || edge.Intent.Target.Node == node {
				edge.State, edge.CancelPending, edge.CommitPending = "unpaired", false, false
				edge.SourceCleanupPending = edge.Intent.Source.Node == rm.tasks.Node
				s.Edges[id] = edge
			} else if edge.Origin == node {
				// A third-party coordinator does not own an effective S -> T link.
				rm.cancelBindingEdge(&edge, false)
				s.Edges[id] = edge
			}
		}
		return nil
	}); err != nil {
		return err
	}
	rm.requestPeerTaskStops(node)
	if err := rm.peers.Unpair(node); err != nil {
		return err
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	for _, bindings := range next.Bindings {
		for name, binding := range bindings {
			if binding.Node == node {
				delete(bindings, name)
			}
		}
	}
	var shares []relaySharedRoot
	for _, share := range next.Shares {
		if share.Node != node {
			shares = append(shares, share)
		}
	}
	next.Shares = shares
	if err := rm.saveRemoteLocked(next); err != nil {
		return err
	}
	for _, request := range rm.pairRequests {
		if request.Invite != nil && request.Invite.Node == node && !pairTerminal(request.State) {
			request.State, request.Reason, request.Finished = "cancelled", "peer_unpaired", time.Now()
			if cancel := rm.pairFlights[request.ID]; cancel != nil {
				cancel()
			}
			if err := rm.savePairLocked(request); err != nil {
				return err
			}
		}
	}
	return nil
}
