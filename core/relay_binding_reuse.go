package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// A receiver offering an already approved local link does not need a new
// conversation in the sender's current workspace. This only recognizes the
// original, unchanged grant; creating or replacing one still needs a live route.
func (rm *RelayManager) matchesLocalOffer(edge, old relayManagedEdge, link relayLiveLink) bool {
	i := edge.Intent
	if !i.ReceiverOffered || i.Source.Node != rm.tasks.Node || i.Target.Node != rm.tasks.Node || i.Coordinator != rm.tasks.Node || edge.Origin != rm.tasks.Node ||
		edge.SourceOwner != nil || old.SourceOwner == nil || old.TargetOwner == nil || edge.TargetOwner == nil || *edge.TargetOwner != *old.TargetOwner ||
		link.BindingID != old.Intent.ID || link.Disabled || operationDenied(link.DeniedOperations, "submit") || link.Preset != i.Preset || link.Target != edge.TargetInbox || link.Target != old.TargetInbox {
		return false
	}
	source, ok := rm.bindingNoticeOwner(i.Source, nil)
	if !ok || source != *old.SourceOwner || !strings.HasPrefix(source.Session, source.Platform+":") || link.Source != (relayInbox{Platform: source.Platform, SessionKey: source.Session, UserID: source.User}) ||
		rm.authorizeLocalProject(source.Platform, source.User, source.Project) != nil || rm.localProject(i.Target.Project) != edge.TargetOwner.Project {
		return false
	}
	rm.mu.RLock()
	sender, receiver := rm.engines[source.Project], rm.engines[edge.TargetOwner.Project]
	target := rm.live.Inboxes[edge.TargetOwner.Project]
	rm.mu.RUnlock()
	if sender == nil || receiver == nil || target != link.Target || !receiver.isAdmin(target.UserID) || !slices.Contains(relayExecutionPresets(receiver.agent), i.Preset) {
		return false
	}
	rc, ok := sender.platformForName(source.Platform).(ReplyContextReconstructor)
	if !ok {
		return false
	}
	_, err := rc.ReconstructReplyCtx(source.Session)
	return err == nil
}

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
		localOffer := edge.Intent.ReceiverOffered && edge.Intent.Target.Node == rm.tasks.Node && edge.SourceOwner == nil
		if !localOffer && rm.authorizeManagementRoute(*old.SourceOwner) != nil {
			continue
		}
		for _, binding := range rm.selectionBindings(*old.SourceOwner) {
			if binding.Target != edge.Intent.Target {
				continue
			}
			if binding.Local != nil {
				b := binding.Local
				if localOffer && !rm.matchesLocalOffer(edge, old, *b) {
					continue
				}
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
				if !valid || localOffer && (binding.Local == nil || !rm.matchesLocalOffer(current, s.Edges[old.Intent.ID], *binding.Local)) {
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
	if edge.ReuseChecked {
		return false, nil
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
