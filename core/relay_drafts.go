package core

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type relayDraftEntry struct {
	id, kind, label, action string
	updated                 time.Time
}

func (e *Engine) relayDraftEntries(owner relaypeer.Owner) ([]relayDraftEntry, error) {
	rm := e.relayManager
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	var entries []relayDraftEntry
	for _, draft := range state.Drafts {
		if draft.Owner == owner && len(draft.Selected) > 0 && time.Since(draft.Updated) < 24*time.Hour {
			entries = append(entries, relayDraftEntry{draft.ID, "selection", e.i18n.T("relay_projects"), "cmd:/relay manage draft-open " + draft.ID, draft.Updated})
		}
	}
	for _, batch := range state.Batches {
		if batch.Owner == owner && batch.State != "cancelled" && batch.State != "ready" {
			entries = append(entries, relayDraftEntry{batch.ID, "batch", e.i18n.T("relay_batch"), "cmd:/relay manage batch " + batch.ID, batch.Created})
		}
	}
	rm.peersMu.Lock()
	for _, form := range rm.peerForms {
		if form.Owner == owner && form.Edited && time.Now().Before(form.Expires) {
			entries = append(entries, relayDraftEntry{form.ID, "peer", e.i18n.T(MsgKey("relay_form_" + form.Kind)), "cmd:/relay peer resume " + form.ID, form.Updated})
		}
	}
	for _, request := range rm.pairRequests {
		if request.Owner == owner && !pairTerminal(request.State) {
			entries = append(entries, relayDraftEntry{request.ID, "request", request.Kind + " · " + e.i18n.T(MsgKey("relay_pair_"+request.State)), "cmd:/relay peer finish " + request.ID, request.Updated})
		}
	}
	rm.peersMu.Unlock()
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].updated.Equal(entries[j].updated) {
			return entries[i].id < entries[j].id
		}
		return entries[i].updated.After(entries[j].updated)
	})
	return entries, nil
}

func (e *Engine) relayDraftsCard(owner relaypeer.Owner, page int) (*Card, error) {
	entries, err := e.relayDraftEntries(owner)
	if err != nil {
		return nil, err
	}
	pages := max(1, (len(entries)+9)/10)
	page = min(max(0, page), pages-1)
	cb := NewCard().Title(e.i18n.T("relay_drafts"), "blue")
	cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_new_batch"), "cmd:/relay manage select-new")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_new_connection"), "cmd:/relay peer new connect"))
	for _, entry := range entries[min(len(entries), page*10):min(len(entries), (page+1)*10)] {
		cb.ButtonsEqual(DefaultBtn(entry.label+" · "+entry.updated.In(e.completionLocation()).Format("01-02 15:04"), entry.action))
		if entry.kind == "peer" || entry.kind == "selection" {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_delete_draft"), "cmd:/relay manage draft-delete "+entry.kind+" "+entry.id))
		}
	}
	if len(entries) == 0 {
		cb.Note(e.i18n.T("relay_empty"))
	}
	if page > 0 {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), fmt.Sprintf("cmd:/relay manage drafts %d", page-1)))
	}
	if page+1 < pages {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), fmt.Sprintf("cmd:/relay manage drafts %d", page+1)))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
}

func (rm *RelayManager) deleteRelayDraft(owner relaypeer.Owner, kind, id string) error {
	if kind == "selection" {
		return rm.updateManagement(func(s *relayManagementState) error {
			d, ok := s.Drafts[id]
			if !ok {
				return nil
			}
			if d.Owner != owner {
				return errors.New("relay: draft owner mismatch")
			}
			delete(s.Drafts, id)
			return nil
		})
	}
	if kind != "peer" {
		return errors.New("relay: unsupported draft kind")
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	form, ok := rm.peerForms[id]
	if !ok {
		return nil
	}
	if form.Owner != owner {
		return errors.New("relay: draft owner mismatch")
	}
	next := make(map[string]peerForm, len(rm.peerForms))
	for key, form := range rm.peerForms {
		if key != id {
			next[key] = form
		}
	}
	if err := rm.tasks.SetMeta("pair_forms", next); err != nil {
		return err
	}
	rm.peerForms = next
	return nil
}
