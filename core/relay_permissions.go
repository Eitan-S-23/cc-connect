package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (e *Engine) incomingBindings(owner relaypeer.Owner) (*Card, error) {
	rm := e.relayManager
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return nil, err
	}
	target, err := rm.externalProject(owner.Project)
	if err != nil {
		return nil, err
	}
	var items []relayBulkItem
	for _, peer := range rm.peers.Peers() {
		for _, g := range peer.Grants {
			if g.Target != target || g.Instance || g.Deny || g.BindingID == "" || !slices.Contains(g.Operations, "submit") {
				continue
			}
			review := relaypeer.ReviewSnapshot(peer, g)
			policy := rm.peers.ExecutionPolicy(peer.Node, g.Source, g.Target, g.Preset, g.BindingID)
			label := g.Source + "@" + peer.Alias + " → " + target + " · " + e.i18n.T(MsgKey("relay_"+g.Preset))
			if policy.Reason == "preset_mismatch" {
				label += " · " + e.i18n.T("relay_history_conflict")
			}
			label += " · " + e.bindingPolicyStatus(policy)
			items = append(items, relayBulkItem{ID: bindingValueSnapshot(review), Label: label, Incoming: &review})
		}
	}
	slices.SortFunc(items, func(a, b relayBulkItem) int { return strings.Compare(a.Label, b.Label) })
	form, err := rm.newBulkForm(owner, "incoming", "", items)
	if err != nil {
		return nil, err
	}
	return e.bulkCard(form), nil
}

func (e *Engine) applyIncomingBindings(f relayBulkForm) error {
	rm := e.relayManager
	target, err := rm.externalProject(f.Owner.Project)
	if err != nil {
		return err
	}
	if f.Action != "revoke" && !slices.Contains(relayExecutionPresets(e.agent), f.Value) {
		return errors.New("relay: unsupported execution preset")
	}
	var reviews []relaypeer.BindingReview
	for _, item := range f.Items {
		if !slices.Contains(f.Selected, item.ID) {
			continue
		}
		if item.Incoming == nil || item.Incoming.Target != target || item.ID != bindingValueSnapshot(*item.Incoming) {
			return errors.New("relay: binding changed")
		}
		reviews = append(reviews, *item.Incoming)
	}
	if len(reviews) != len(f.Selected) {
		return errors.New("relay: selection changed")
	}
	return rm.peers.ReviewBindings(reviews, f.Value, f.Action == "revoke", rm.instanceAuthority(f.Owner))
}

func peerScopeID(scope relaypeer.Scope) string {
	b, _ := json.Marshal(scope)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (e *Engine) peerScopeText(scope relaypeer.Scope) string {
	source, target := scope.Source, scope.Target
	if scope.Instance && !scope.Future {
		source = strings.Join(scope.Sources, ", ")
		target = strings.Join(scope.Targets, ", ")
	}
	direction := " -> "
	if scope.Bidirectional {
		direction = " <-> "
	}
	var ops []string
	for _, op := range scope.Operations {
		ops = append(ops, e.i18n.T(MsgKey("relay_operation_"+op)))
	}
	text := source + direction + target + "\n" + strings.Join(ops, ", ")
	preset := scope.Preset
	if preset == "" {
		preset = "legacy"
	}
	if !scope.Deny {
		text += "\n" + e.i18n.T(MsgKey("relay_"+preset))
	}
	if scope.Instance {
		text = e.i18n.T("relay_pair_instance") + "\n" + text
		future := MsgKey("relay_future_no")
		if scope.Future {
			future = "relay_future_yes"
		}
		text += "\n" + e.i18n.T(future)
	}
	if scope.Deny {
		text = e.i18n.T("relay_grant_denied") + "\n" + text
	}
	return text
}
