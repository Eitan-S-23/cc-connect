package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Show this chat's actual outgoing bindings, including unavailable peers.
// Receiving a result on an existing task does not require a reverse binding.
func (e *Engine) relayBindingsCard(owner relaypeer.Owner, page int, refresh ...bool) *Card {
	rm := e.relayManager
	bindings := rm.selectionBindings(owner)
	state, err := rm.managementSnapshot()
	if err != nil {
		state = relayManagementState{}
	}
	cb := NewCard().Title(e.i18n.T("relay_bindings"), "blue").
		Markdown(e.i18n.Tf("relay_bindings_scope", owner.Project, len(bindings)))
	pages := max(1, (len(bindings)+19)/20)
	page = min(max(0, page), pages-1)
	if len(bindings) == 0 {
		cb.Note(e.i18n.T("relay_bind_first"))
	}
	visible := bindings[min(len(bindings), page*20):min(len(bindings), (page+1)*20)]
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	inspections := rm.bindingInspectionPage(ctx, visible, len(refresh) > 0 && refresh[0])
	cb.Note(e.i18n.T("relay_policy_check_note"))
	for _, binding := range visible {
		preset := ""
		denied := ""
		disabled := false
		status := e.i18n.T("relay_ready")
		var inspection *bindingInspection
		forwardReady := false
		if binding.Local != nil {
			preset = binding.Local.Preset
			denied = binding.Local.DeniedOperations
			disabled = binding.Local.Disabled
			status, forwardReady = e.localBindingStatus(owner.Project, rm.localProject(binding.Target.Project), *binding.Local)
		}
		if binding.Remote != nil {
			preset = binding.Remote.Preset
			denied = binding.Remote.DeniedOperations
			disabled = binding.Remote.Disabled
			status = e.i18n.T("relay_policy_unverified")
			if checked, ok := inspections[bindingInspectionKey(binding.Remote.Node, bindingQuery(*binding.Remote))]; ok {
				inspection = &checked
				status = e.bindingPolicyStatus(checked.Policy)
				forwardReady = checked.Policy.Allowed
			}
			if !e.relayPeerAvailable(binding.Target.Node, binding.Remote.PeerGeneration) {
				status, forwardReady, inspection = e.relayPeerStatus(binding.Target.Node), false, nil
			} else if !rm.LiveEnabled() || rm.sourceAuthorized(owner.Project, binding.Remote.Source) != nil {
				status, forwardReady, inspection = e.i18n.T("relay_receiver_unavailable"), false, nil
			}
		}
		blocked := disabled || operationDenied(denied, "submit")
		if blocked {
			status = e.i18n.T("relay_blocked")
			forwardReady = false
		}
		permission := e.i18n.T("relay_legacy")
		if preset != "" {
			permission = e.i18n.T(MsgKey("relay_" + preset))
		}
		ownerRef := bindingOwnerRef(rm, owner)
		reverse, reverseState := e.reverseBindingDirectionChecked(owner, ownerRef, binding.Target, state, inspection)
		if reverseState == bindingReverseReady && !forwardReady {
			reverseState = bindingReverseBlocked
		}
		arrow := "→"
		relationLabel, relationColor := e.i18n.T(MsgKey(reverseState)), "blue"
		switch reverseState {
		case bindingReverseReady:
			arrow = "↔"
			relationColor = "green"
		case bindingReversePending, bindingReverseBlocked:
			relationColor = "orange"
		case bindingReverseUnknown:
			relationColor = "grey"
		}
		currentLabel, targetLabel := e.projectRefLabel(ownerRef), e.projectRefLabel(binding.Target)
		cb.Markdown(fmt.Sprintf("%s **%s %s %s**", cardTextTag(relationColor, relationLabel), currentLabel, arrow, targetLabel))
		cb.Markdown(fmt.Sprintf("**%s → %s**\n%s: %s · %s: %s", currentLabel, targetLabel,
			e.i18n.T("relay_field_preset"), permission, e.i18n.T("relay_binding_status"), status))
		if reverse != nil {
			reversePermission := e.i18n.T("relay_legacy")
			if reverse.preset != "" {
				reversePermission = e.i18n.T(MsgKey("relay_" + reverse.preset))
			}
			cb.Markdown(fmt.Sprintf("**%s → %s**\n%s: %s · %s: %s", targetLabel, currentLabel,
				e.i18n.T("relay_field_preset"), reversePermission, e.i18n.T("relay_binding_status"), reverse.status))
		} else {
			cb.Markdown(fmt.Sprintf("**%s → %s** · %s", targetLabel, currentLabel, e.i18n.T(MsgKey(reverseState))))
		}
		cb.Divider()
		for _, op := range strings.Fields(denied) {
			cb.Note(e.i18n.T(MsgKey("relay_operation_"+op)) + ": " + e.i18n.T("relay_decision_deny"))
		}
	}
	if page > 0 {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), fmt.Sprintf("cmd:/relay manage bindings %d", page-1)))
	}
	if page+1 < pages {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), fmt.Sprintf("cmd:/relay manage bindings %d", page+1)))
	}
	return cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_bulk_execution"), "cmd:/relay manage execution")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_bulk_incoming"), "cmd:/relay manage incoming")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_bulk_bindings"), "cmd:/relay manage bindings-edit")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), fmt.Sprintf("cmd:/relay manage bindings %d refresh", page))).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
}

func (e *Engine) bindingEditCard(owner relaypeer.Owner, kinds ...string) (*Card, error) {
	var items []relayBulkItem
	for _, binding := range e.relayManager.selectionBindings(owner) {
		b := binding
		preset := ""
		if b.Local != nil {
			preset = b.Local.Preset
		} else {
			preset = b.Remote.Preset
		}
		if preset == "" {
			preset = "legacy"
		}
		items = append(items, relayBulkItem{ID: projectChoiceID(b.Target), Label: e.projectRefLabel(b.Target) + " · " + e.i18n.T(MsgKey("relay_"+preset)), Snapshot: bindingValueSnapshot(b), Binding: &b})
	}
	kind := "bindings"
	if len(kinds) > 0 {
		kind = kinds[0]
	}
	f, err := e.relayManager.newBulkForm(owner, kind, "", items)
	return e.bulkCard(f), err
}
