package core

import (
	"errors"
	"slices"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Submission grants only the initiating receiver's own scope. It does not
// choose a source conversation or approve any third-party receiver.
func (rm *RelayManager) prepareBindingTarget(edge *relayManagedEdge, owner relaypeer.Owner) error {
	if edge.Intent.Target.Node != rm.tasks.Node || rm.localProject(edge.Intent.Target.Project) != owner.Project {
		return errors.New("relay: receiver consent belongs to another project")
	}
	rm.mu.RLock()
	engine := rm.engines[owner.Project]
	inbox := rm.live.Inboxes[owner.Project]
	rm.mu.RUnlock()
	if engine == nil || !slices.Contains(relayExecutionPresets(engine.agent), edge.Intent.Preset) {
		return errors.New("relay: target cannot enforce the requested execution preset")
	}
	if inbox.UserID == "" {
		inbox = relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}
		if err := rm.registerInbox(owner.Project, inbox); err != nil {
			return err
		}
	}
	if !engine.isAdmin(inbox.UserID) {
		return errors.New("relay: receiver inbox authority changed")
	}
	var peer relaypeer.Peer
	if edge.Intent.Source.Node != rm.tasks.Node {
		var paired bool
		peer, paired = rm.peers.Peer(edge.Intent.Source.Node)
		if !paired || peer.Paused {
			return errors.New("relay: direct connection required before approval")
		}
	}
	copy := owner
	edge.TargetOwner, edge.TargetInbox = &copy, inbox
	edge.TargetPeerGeneration, edge.TargetPermissionVersion = peer.Generation, peer.PermissionVersion
	return nil
}

func (rm *RelayManager) acceptOfferedBindingSource(edge *relayManagedEdge) error {
	i := edge.Intent
	if !i.ReceiverOffered || i.Coordinator != i.Target.Node || i.Source.Node != rm.tasks.Node {
		return errors.New("relay: invalid receiver offer")
	}
	// For a remote offer, the authenticated origin must be the receiver itself.
	if i.Target.Node != rm.tasks.Node && edge.Origin != i.Target.Node {
		return errors.New("relay: receiver offer has another origin")
	}
	owner, ok := rm.bindingNoticeOwner(i.Source, nil)
	if !ok {
		return nil // The source's own administrator must first confirm its inbox.
	}
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	err := rm.updateManagement(func(state *relayManagementState) error {
		current := state.Edges[i.ID]
		if current.State == "preview" || managedEdgeTerminal(current.State) || current.SourceOwner != nil {
			return nil
		}
		// A recovered sender may still need to confirm a different grant.
		// Clear the obsolete route error without recording its consent.
		if current.Problem == "waiting_for_authority_or_connection" {
			current.Problem = ""
			state.Edges[i.ID] = current
		}
		current.SourceOwner = &owner
		current.SourceSnapshot = rm.bindingSourceSnapshot(current)
		if current.SourceSnapshot != bindingValueSnapshot(nil) {
			// Receiver consent may add access, but cannot silently replace the
			// source administrator's existing restrictions or another binding.
			return nil
		}
		state.Edges[i.ID] = current
		*edge = current
		return nil
	})
	return err
}
