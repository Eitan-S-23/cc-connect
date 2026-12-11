package core

import (
	"context"
	"errors"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Only the actual source can validate and reuse its relationship. A coordinator
// never infers consent or third-party routes from a selected project name.
func (rm *RelayManager) tryReuseBinding(ctx context.Context, edge relayManagedEdge) (bool, error) {
	state, err := rm.managementSnapshot()
	if err != nil {
		return false, err
	}
	for _, old := range state.Edges {
		if old.Intent.ID == edge.Intent.ID || old.State != "ready" || old.Reused || old.CommitPending || old.SourceOwner == nil ||
			old.Intent.Source != edge.Intent.Source || old.Intent.Target != edge.Intent.Target || old.Intent.Preset != edge.Intent.Preset ||
			old.Intent.Coordinator != edge.Intent.Coordinator || edge.SourceOwner != nil && *edge.SourceOwner != *old.SourceOwner {
			continue
		}
		if rm.authorizeManagementRoute(*old.SourceOwner) != nil {
			continue
		}
		for _, binding := range rm.selectionBindings(*old.SourceOwner) {
			if binding.Target != edge.Intent.Target {
				continue
			}
			if binding.Local != nil {
				b := binding.Local
				if b.Disabled || b.BindingID != old.Intent.ID || b.Preset != edge.Intent.Preset || old.TargetOwner == nil {
					continue
				}
				rm.mu.RLock()
				inbox := rm.live.Inboxes[old.TargetOwner.Project]
				rm.mu.RUnlock()
				if inbox != b.Target || rm.authorizeManagementRoute(*old.TargetOwner) != nil {
					continue
				}
			} else {
				b := binding.Remote
				peer, ok := rm.peers.Peer(b.Node)
				if b.Disabled || b.ManagedID != old.Intent.ID || b.Preset != edge.Intent.Preset || !ok || peer.Paused || peer.Generation != b.PeerGeneration {
					continue
				}
				var description remoteDescription
				if err := rm.peers.Call(ctx, b.Node, "execution_check", relayWireRequest{Source: b.SourceProject, Target: b.Project, Preset: b.Preset, BindingID: b.BindingID}, &description); err != nil {
					// An offline peer does not prove a revoked grant. Keep waiting
					// without sending a new approval storm.
					if !rm.peers.Online(b.Node) {
						return false, err
					}
					continue
				}
				if description.Node != b.Node || description.Project != b.Project || description.Inbox != b.Inbox {
					continue
				}
			}
			snapshot := bindingValueSnapshot(binding)
			err = rm.updateManagement(func(s *relayManagementState) error {
				current := s.Edges[edge.Intent.ID]
				if managedEdgeTerminal(current.State) || current.State == "preview" {
					return nil
				}
				if !time.Now().Before(current.Intent.Expires) {
					return errors.New("relay: binding request expired")
				}
				valid := false
				for _, now := range rm.selectionBindings(*old.SourceOwner) {
					valid = valid || bindingValueSnapshot(now) == snapshot
				}
				if !valid {
					return errors.New("relay: existing binding changed during reuse")
				}
				current.State, current.Reused, current.ReuseChecked = "ready", true, true
				if current.Submitted && current.SentNode == current.Intent.Target.Node && current.Intent.Target.Node != rm.tasks.Node {
					// Retire only this redundant receiver proposal/grant. The
					// existing effective binding keeps its original identity.
					current.CancelPending = true
					current.Next = time.Time{}
				}
				owner := *old.SourceOwner
				current.SourceOwner = &owner
				current.Problem = ""
				s.Edges[edge.Intent.ID] = current
				return nil
			})
			return err == nil, err
		}
	}
	err = rm.updateManagedEdge(edge.Intent.ID, func(e *relayManagedEdge) { e.ReuseChecked = true })
	return false, err
}

func (e *Engine) edgeRoleReady(owner relaypeer.Owner, edge relayManagedEdge) bool {
	rm := e.relayManager
	if edge.Intent.Source.Node == rm.tasks.Node && !edge.ReuseChecked {
		return false
	}
	if edge.Intent.Source.Node != rm.tasks.Node && edge.Intent.Target.Node == rm.tasks.Node && edge.Origin == rm.tasks.Node && !edge.TargetRequested {
		return false
	}
	if edge.Intent.ReceiverOffered && edge.Intent.Source.Node == rm.tasks.Node && rm.localProject(edge.Intent.Source.Project) == owner.Project && edge.SourceOwner == nil {
		candidate := edge
		candidate.SourceOwner = &owner
		if rm.bindingSourceSnapshot(candidate) == bindingValueSnapshot(nil) {
			return false // The poll worker can accept this offer without a permission prompt.
		}
	}
	return edge.Intent.Source.Node == rm.tasks.Node && rm.localProject(edge.Intent.Source.Project) == owner.Project && edge.SourceOwner == nil ||
		edge.Intent.Target.Node == rm.tasks.Node && rm.localProject(edge.Intent.Target.Project) == owner.Project && edge.TargetOwner == nil
}
