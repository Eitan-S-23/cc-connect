package core

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (rm *RelayManager) savePeerFormLocked(form peerForm) error {
	next := make(map[string]peerForm, len(rm.peerForms)+1)
	for id, value := range rm.peerForms {
		if time.Now().Before(value.Expires) {
			next[id] = value
		}
	}
	if len(next) >= 64 {
		if _, exists := next[form.ID]; !exists {
			return fmt.Errorf("relay: too many open forms")
		}
	}
	if form.Invite != nil {
		form.ProjectChoices = append([]string(nil), form.Invite.Projects...)
		form.InstanceAllowed = form.Invite.Instances
	}
	next[form.ID] = form
	if err := rm.tasks.SetMeta("pair_forms", next); err != nil {
		return err
	}
	rm.peerForms = next
	return nil
}

func (rm *RelayManager) removePeerFormLocked(id string) {
	next := make(map[string]peerForm, len(rm.peerForms))
	for key, value := range rm.peerForms {
		if key != id {
			next[key] = value
		}
	}
	if err := rm.tasks.SetMeta("pair_forms", next); err != nil {
		slog.Warn("relay: cannot retire form", "error", err)
		return
	}
	rm.peerForms = next
}

func (rm *RelayManager) pairByForm(id string, owner relaypeer.Owner) (peerForm, bool) {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	for _, p := range rm.pairRequests {
		if p.FormID == id && p.Owner == owner {
			return p, true
		}
	}
	return peerForm{}, false
}
