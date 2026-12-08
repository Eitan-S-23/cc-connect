package core

import (
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Show this chat's actual outgoing bindings, including unavailable peers.
// Receiving a result on an existing task does not require a reverse binding.
func (e *Engine) relayBindingsCard(owner relaypeer.Owner, page int) *Card {
	rm := e.relayManager
	bindings := rm.selectionBindings(owner)
	cb := NewCard().Title(e.i18n.T("relay_bindings"), "blue").
		Markdown(e.i18n.Tf("relay_bindings_scope", owner.Project, len(bindings)))
	pages := max(1, (len(bindings)+19)/20)
	page = min(max(0, page), pages-1)
	if len(bindings) == 0 {
		cb.Note(e.i18n.T("relay_bind_first"))
	}
	for _, binding := range bindings[min(len(bindings), page*20):min(len(bindings), (page+1)*20)] {
		preset := ""
		denied := ""
		status := e.i18n.T("relay_binding_saved")
		if binding.Local != nil {
			preset = binding.Local.Preset
			denied = binding.Local.DeniedOperations
			if binding.Local.Disabled {
				status = e.i18n.T("relay_blocked")
			}
		}
		if binding.Remote != nil {
			preset = binding.Remote.Preset
			denied = binding.Remote.DeniedOperations
			if peer, ok := rm.peers.Peer(binding.Target.Node); !ok {
				status = e.i18n.T("relay_pair_required")
			} else if peer.Paused {
				status = e.i18n.T("relay_pause")
			} else if !rm.peers.Online(peer.Node) {
				status = e.i18n.T(MsgRelayPeerOffline)
			}
			if binding.Remote.Disabled {
				status = e.i18n.T("relay_blocked")
			}
		}
		permission := e.i18n.T("relay_legacy")
		if preset != "" {
			permission = e.i18n.T(MsgKey("relay_" + preset))
		}
		cb.Markdown(owner.Project + " → " + e.projectRefLabel(binding.Target) + "\n" + permission + " · " + status)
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
	return cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_bulk_bindings"), "cmd:/relay manage bindings-edit")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), fmt.Sprintf("cmd:/relay manage bindings %d", page))).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
}

func (e *Engine) bindingEditCard(owner relaypeer.Owner) (*Card, error) {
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
	f, err := e.relayManager.newBulkForm(owner, "bindings", "", items)
	return e.bulkCard(f), err
}
