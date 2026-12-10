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
)

type bindingDirectionDisplay struct {
	preset string
	status string
}

func bindingManagedID(binding relayBindingRemoval) string {
	if binding.Local != nil {
		return binding.Local.BindingID
	}
	if binding.Remote != nil {
		return binding.Remote.ManagedID
	}
	return ""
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
		return e.i18n.T("relay_pending_both")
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
			status := e.i18n.T("relay_ready")
			if link.Disabled || operationDenied(link.DeniedOperations, "submit") {
				status = e.i18n.T("relay_blocked")
			}
			return &bindingDirectionDisplay{preset: link.Preset, status: status}, bindingReverseReady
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

	edge, found := reverseManagedEdge(target, ownerRef, state)
	if !found {
		return nil, bindingReverseUnknown
	}
	if edge.CancelPending || edge.CommitPending || edge.GrantCleanupPending || edge.SourceCleanupPending {
		return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReversePending
	}
	if edge.State != "ready" && managedEdgeTerminal(edge.State) {
		return nil, bindingReverseAbsent
	}
	if edge.State != "ready" || edge.TargetOwner == nil || edge.TargetOwner.Project != owner.Project || !hasReverseBindingGrant(e.relayManager, edge, owner.Project) {
		if edge.State == "ready" {
			return nil, bindingReverseUnknown
		}
		return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReversePending
	}
	return &bindingDirectionDisplay{preset: edge.Intent.Preset, status: e.bindingEdgeDisplayStatus(edge, false)}, bindingReverseReady
}

func hasReverseBindingGrant(rm *RelayManager, edge relayManagedEdge, localProject string) bool {
	if rm.peers == nil || edge.TargetPeerGeneration == "" {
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
	allowed, exact, explicit, ceiling := false, false, false, 3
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
			if grant.Deny {
				return false
			}
			if grant.BindingID != "" && grant.BindingID != edge.Intent.ID {
				continue
			}
			if grant.BindingID == edge.Intent.ID {
				exact = true
			}
			allowed = true
			if grant.Preset != "" {
				explicit = true
				ceiling = min(ceiling, bindingPresetRank(grant.Preset))
			}
		}
	}
	preset := bindingPresetRank(edge.Intent.Preset)
	return allowed && exact && preset > 0 && preset <= ceiling && (!explicit || edge.Intent.Preset != "")
}

func bindingPresetRank(preset string) int {
	switch preset {
	case RelayReadOnly:
		return 1
	case RelayWorkspace:
		return 2
	case RelayFullAccess:
		return 3
	default:
		return 0
	}
}
