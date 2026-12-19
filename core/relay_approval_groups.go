package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type relayBulkApproval struct {
	ID       string
	Snapshot string
}

// Only display-equivalent intents are grouped. Each original intent remains in
// the form with its exact snapshot and is independently checked at confirmation.
func approvalGroupKey(edge relayManagedEdge) string {
	b, _ := json.Marshal(struct {
		Source, Target                                                                           relayProjectRef
		Preset, Origin, OriginGeneration, TargetGeneration, TargetPeerGeneration, SourceSnapshot string
		PermissionVersion                                                                        uint64
		SourceOwner, TargetOwner                                                                 *relaypeer.Owner
	}{edge.Intent.Source, edge.Intent.Target, edge.Intent.Preset, edge.Origin, edge.OriginGeneration, edge.TargetGeneration, edge.TargetPeerGeneration, edge.SourceSnapshot, edge.TargetPermissionVersion, edge.SourceOwner, edge.TargetOwner})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (e *Engine) approvalRole(owner relaypeer.Owner, source relayProjectRef) string {
	if source.Node == e.relayManager.tasks.Node && e.relayManager.localProject(source.Project) == owner.Project {
		return e.i18n.T("relay_confirm_outgoing")
	}
	return e.i18n.T("relay_confirm_incoming")
}

func (e *Engine) approvalItems(owner relaypeer.Owner, state relayManagementState, batch string) []relayBulkItem {
	groups := map[string][]relayManagedEdge{}
	for _, edge := range state.Edges {
		if (batch == "" || edge.Intent.Batch == batch) && e.canApproveEdge(owner, edge) {
			key := approvalGroupKey(edge)
			groups[key] = append(groups[key], edge)
		}
	}
	var items []relayBulkItem
	for _, edges := range groups {
		slices.SortFunc(edges, func(a, b relayManagedEdge) int { return strings.Compare(a.Intent.ID, b.Intent.ID) })
		first := edges[0]
		label := e.approvalRole(owner, first.Intent.Source) + ": " + e.projectRefLabel(first.Intent.Source) + " -> " + e.projectRefLabel(first.Intent.Target) + " · " + e.i18n.T(MsgKey("relay_"+first.Intent.Preset))
		if len(edges) > 1 {
			label += " · " + e.i18n.Tf("relay_linked_requests", len(edges))
		}
		item := relayBulkItem{ID: first.Intent.ID, Label: label, Snapshot: bindingValueSnapshot(first.Intent)}
		for _, edge := range edges {
			item.Approvals = append(item.Approvals, relayBulkApproval{ID: edge.Intent.ID, Snapshot: bindingValueSnapshot(edge.Intent)})
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b relayBulkItem) int { return strings.Compare(a.Label, b.Label) })
	return items
}
