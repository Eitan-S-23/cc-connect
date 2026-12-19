package core

import (
	"fmt"
	"slices"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

const (
	bindingReverseReady   = "relay_direction_bidirectional"
	bindingReversePending = "relay_direction_reverse_pending"
	bindingReverseUnknown = "relay_direction_unknown"
	bindingReverseAbsent  = "relay_direction_one_way"
	bindingReverseBlocked = "relay_direction_blocked"
)

type bindingDirectionDisplay struct {
	preset string
	status string
}

func bindingOwnerRef(rm *RelayManager, owner relaypeer.Owner) relayProjectRef {
	project, err := rm.externalProject(owner.Project)
	if err != nil {
		project = owner.Project
	}
	return relayProjectRef{Node: rm.tasks.Node, Project: project}
}

func cardTextTag(color, text string) string {
	return fmt.Sprintf("<text_tag color='%s'>%s</text_tag>", color, text)
}

func (e *Engine) pendingBindingStatus(edge relayManagedEdge) string {
	if edge.State != "preview" && edge.Intent.ReceiverOffered && edge.SourceOwner == nil && edge.Intent.Source.Node == e.relayManager.tasks.Node {
		if !edge.ReuseChecked || edge.Problem != "" {
			return e.i18n.T("relay_check_outgoing")
		}
		return e.i18n.T("relay_pending_outgoing")
	}
	return e.i18n.T("relay_pending_both")
}

func (e *Engine) bindingEdgeDisplayStatus(edge relayManagedEdge, disabled bool) string {
	if edge.CancelPending {
		return e.i18n.T("relay_cancel_unconfirmed")
	}
	if edge.CommitPending || edge.GrantCleanupPending || edge.SourceCleanupPending {
		return e.i18n.T("relay_sync_pending")
	}
	if disabled {
		return e.i18n.T("relay_blocked")
	}
	if edge.Problem == "needs_pairing" {
		return e.i18n.T("relay_pair_required")
	}
	if edge.State != "ready" {
		if managedEdgeTerminal(edge.State) {
			return relayStateText(e.i18n, edge.State)
		}
		return e.pendingBindingStatus(edge)
	}
	if edge.Intent.Source.Node != e.relayManager.tasks.Node {
		if !e.relayPeerAvailable(edge.Intent.Source.Node, edge.TargetPeerGeneration) {
			return e.relayPeerStatus(edge.Intent.Source.Node)
		}
	} else if edge.Intent.Target.Node != e.relayManager.tasks.Node {
		if !e.relayPeerAvailable(edge.Intent.Target.Node, edge.SentGeneration) {
			return e.relayPeerStatus(edge.Intent.Target.Node)
		}
	}
	if edge.Reused {
		return e.i18n.T("relay_reused")
	}
	return e.i18n.T("relay_ready")
}

func (e *Engine) relayPeerAvailable(node, generation string) bool {
	peers := e.relayManager.peers
	if peers == nil {
		return false
	}
	peer, ok := peers.Peer(node)
	return ok && !peer.Paused && peers.Online(node) && (generation == "" || peer.Generation == generation)
}

func (e *Engine) relayPeerStatus(node string) string {
	peers := e.relayManager.peers
	if peers == nil {
		return e.i18n.T("relay_pair_required")
	}
	peer, ok := peers.Peer(node)
	if !ok {
		return e.i18n.T("relay_pair_required")
	}
	if peer.Paused {
		return e.i18n.T("relay_pause")
	}
	if !peers.Online(node) {
		return e.i18n.T(MsgRelayPeerOffline)
	}
	return e.i18n.T("relay_pair_required")
}

func reverseManagedEdge(source, target relayProjectRef, state relayManagementState) (relayManagedEdge, bool) {
	var selected relayManagedEdge
	found := false
	for _, edge := range state.Edges {
		if edge.Intent.Source != source || edge.Intent.Target != target || edge.State == "preview" || edge.Reused {
			continue
		}
		if !found || edge.Intent.Expires.After(selected.Intent.Expires) {
			selected, found = edge, true
		}
	}
	return selected, found
}

func (e *Engine) reverseBindingDirection(owner relaypeer.Owner, ownerRef, target relayProjectRef, state relayManagementState) (*bindingDirectionDisplay, string) {
	return e.reverseBindingDirectionChecked(owner, ownerRef, target, state, nil)
}

func (e *Engine) reverseBindingDirectionChecked(owner relaypeer.Owner, ownerRef, target relayProjectRef, state relayManagementState, inspection *bindingInspection) (*bindingDirectionDisplay, string) {
	if inspection != nil && !inspection.ReverseChecked {
		inspection = nil
	}
	if target.Node == e.relayManager.tasks.Node {
		sourceProject := e.relayManager.localProject(target.Project)
		targetProject := e.relayManager.localProject(ownerRef.Project)
		if sourceProject == "" || targetProject == "" {
			return nil, bindingReverseUnknown
		}
		rm := e.relayManager
		rm.mu.RLock()
		sourceInbox, sourceOK := rm.live.Inboxes[sourceProject]
		targetInbox, targetOK := rm.live.Inboxes[targetProject]
		var link relayLiveLink
		var linked bool
		if sourceOK {
			link, linked = rm.live.Links[relaySourceKey(sourceProject, sourceInbox.SessionKey)][targetProject]
		}
		rm.mu.RUnlock()
		if linked && sourceOK && targetOK && link.Source == sourceInbox && link.Target == targetInbox {
			status, ready := e.localBindingStatus(sourceProject, targetProject, link)
			relation := bindingReverseReady
			if !ready {
				relation = bindingReverseBlocked
			}
			return &bindingDirectionDisplay{preset: link.Preset, status: status}, relation
		}
		edge, found := reverseManagedEdge(target, ownerRef, state)
		if found && !managedEdgeTerminal(edge.State) {
			return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReversePending
		}
		if found && edge.State == "ready" {
			return nil, bindingReverseUnknown
		}
		if !sourceOK || !targetOK {
			return nil, bindingReverseUnknown
		}
		return nil, bindingReverseAbsent
	}

	rm := e.relayManager
	// The receiver reports the current source binding ID, which survives reuse.
	// Journal timestamps alone cannot establish or retire an effective binding.
	if inspection != nil && inspection.ReverseBound {
		rm.mu.RLock()
		inbox, registered := rm.live.Inboxes[owner.Project]
		generation := rm.live.InboxGenerations[owner.Project]
		receiver := rm.engines[owner.Project]
		rm.mu.RUnlock()
		if !registered || generation != inspection.ReverseInbox || rm.sourceAuthorized(owner.Project, inbox) != nil || !rm.LiveEnabled() {
			return &bindingDirectionDisplay{preset: inspection.ReversePreset, status: e.i18n.T("relay_receiver_unavailable")}, bindingReverseBlocked
		}
		policy := rm.peers.ExecutionPolicy(target.Node, target.Project, ownerRef.Project, inspection.ReversePreset, inspection.ReverseID)
		if receiver == nil || inspection.ReversePreset != "" && !slices.Contains(relayExecutionPresets(receiver.agent), inspection.ReversePreset) {
			policy = relaypeer.ExecutionPolicy{Reason: "unsupported_preset"}
		}
		if !e.relayPeerAvailable(target.Node, "") {
			return nil, bindingReverseUnknown
		}
		if inspection.ReverseDisabled {
			return &bindingDirectionDisplay{preset: inspection.ReversePreset, status: e.i18n.T("relay_blocked")}, bindingReverseBlocked
		}
		relation := bindingReverseReady
		if !policy.Allowed {
			relation = bindingReverseBlocked
		}
		return &bindingDirectionDisplay{preset: inspection.ReversePreset, status: e.bindingPolicyStatus(policy)}, relation
	}

	// Preserve pending requests, but an expired newer attempt must not hide a
	// current, exact receiver grant from an earlier successful request.
	var effective *relayManagedEdge
	for _, candidate := range state.Edges {
		if candidate.Intent.Source == target && candidate.Intent.Target == ownerRef && candidate.State == "ready" &&
			candidate.TargetOwner != nil && candidate.TargetOwner.Project == owner.Project && hasReverseBindingGrant(rm, candidate, owner.Project) &&
			(effective == nil || candidate.Intent.Expires.After(effective.Intent.Expires)) {
			copy := candidate
			effective = &copy
		}
	}
	if effective != nil && inspection == nil {
		return &bindingDirectionDisplay{preset: effective.Intent.Preset, status: e.i18n.T("relay_policy_unverified")}, bindingReverseUnknown
	}
	edge, found := reverseManagedEdge(target, ownerRef, state)
	if !found {
		if inspection != nil {
			return nil, bindingReverseAbsent
		}
		return nil, bindingReverseUnknown
	}
	if edge.CancelPending || edge.CommitPending || edge.GrantCleanupPending || edge.SourceCleanupPending {
		return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReversePending
	}
	if edge.State != "ready" && !managedEdgeTerminal(edge.State) {
		return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReversePending
	}
	if inspection != nil {
		return nil, bindingReverseAbsent
	}
	return nil, bindingReverseUnknown
}

func hasReverseBindingGrant(rm *RelayManager, edge relayManagedEdge, localProject string) bool {
	if rm.peers == nil {
		return false
	}
	rm.mu.RLock()
	inbox, hasInbox := rm.live.Inboxes[localProject]
	rm.mu.RUnlock()
	if !hasInbox || inbox != edge.TargetInbox {
		return false
	}
	peer, ok := rm.peers.Peer(edge.Intent.Source.Node)
	if !ok || peer.Generation != edge.TargetPeerGeneration {
		return false
	}
	for _, grant := range peer.Grants {
		matches := !grant.Instance && grant.Source == edge.Intent.Source.Project && grant.Target == edge.Intent.Target.Project ||
			grant.Instance && (grant.Future || slices.Contains(grant.Sources, edge.Intent.Source.Project) && slices.Contains(grant.Targets, edge.Intent.Target.Project))
		if !matches {
			continue
		}
		for _, operation := range grant.Operations {
			if operation != "submit" {
				continue
			}
			if !grant.Deny && edge.Intent.ID != "" && grant.BindingID == edge.Intent.ID {
				return true
			}
		}
	}
	return false
}

func (e *Engine) bindingPolicyStatus(policy relaypeer.ExecutionPolicy) string {
	if policy.Allowed {
		return e.i18n.T("relay_ready")
	}
	if policy.Reason == "preset_mismatch" && policy.Ceiling != "" {
		return e.i18n.Tf("relay_policy_ceiling", e.i18n.T(MsgKey("relay_"+policy.Ceiling)))
	}
	switch policy.Reason {
	case "denied":
		return e.i18n.T("relay_policy_denied")
	case "missing":
		return e.i18n.T("relay_policy_missing")
	case "receiver_unavailable", "inbox_changed", "unsupported_preset", "inspect_timeout", "inspect_unsupported":
		return e.i18n.T(MsgKey("relay_" + policy.Reason))
	default:
		return e.i18n.T("relay_policy_unverified")
	}
}

func (e *Engine) localBindingStatus(source, target string, link relayLiveLink) (string, bool) {
	rm := e.relayManager
	if link.Disabled || operationDenied(link.DeniedOperations, "submit") {
		return e.i18n.T("relay_blocked"), false
	}
	rm.mu.RLock()
	inbox, registered := rm.live.Inboxes[target]
	targetEngine := rm.engines[target]
	rm.mu.RUnlock()
	if !registered || inbox != link.Target || targetEngine == nil || !rm.LiveEnabled() ||
		rm.sourceAuthorized(source, link.Source) != nil || rm.sourceAuthorized(target, inbox) != nil {
		return e.i18n.T("relay_receiver_unavailable"), false
	}
	if link.Preset != "" && !slices.Contains(relayExecutionPresets(targetEngine.agent), link.Preset) {
		return e.i18n.T("relay_unsupported_preset"), false
	}
	return e.i18n.T("relay_ready"), true
}
