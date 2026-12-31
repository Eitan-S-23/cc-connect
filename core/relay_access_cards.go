package core

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (e *Engine) localInstanceCard(owner relaypeer.Owner) *Card {
	return NewCard().Title(e.i18n.T("relay_local"), "blue").
		ButtonsEqual(PrimaryBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_access"), "cmd:/relay manage access")).
		ButtonsEqual(DefaultBtn(e.i18n.T("relay_instances"), "cmd:/relay manage instances")).Build()
}

func (e *Engine) accessCard(owner relaypeer.Owner) *Card {
	rm := e.relayManager
	cb := NewCard().Title(e.i18n.T("relay_access"), "blue").Note(e.i18n.T("relay_access_help"))
	admin, directory := rm.instanceAuthority(owner), rm.directoryAuthority(owner)
	role := "relay_project_admin"
	if directory {
		role = "relay_directory"
	}
	if admin {
		role = "relay_administrator"
	}
	cb.Markdown(e.i18n.T(MsgKey(role)))
	rm.mu.RLock()
	var own []relayAccessRequest
	for _, request := range rm.access.Requests {
		if request.Owner == owner {
			own = append(own, request)
		}
	}
	rm.mu.RUnlock()
	state, _ := rm.managementSnapshot()
	for _, request := range own {
		cb.Markdown(e.i18n.T(MsgKey("relay_"+request.Role)) + " · " + e.i18n.T(MsgKey("relay_access_"+request.State)))
		for _, target := range request.Notify {
			status := "relay_access_notify_selected"
			if !rm.accessTargetAvailable(target) {
				status = "relay_access_notify_unavailable"
			} else {
				key := "access:" + bindingValueSnapshot(struct {
					ID, State string
					Owner     relaypeer.Owner
				}{request.ID, "pending", target.Owner})
				receipt := state.Notices[key]
				if receipt.Sent {
					status = "relay_access_notify_sent"
				} else if receipt.Attempts > 0 {
					status = "relay_access_notify_unsent"
				}
			}
			cb.Note(target.Owner.Project + " · " + e.i18n.T(MsgKey(status)))
		}
	}
	if admin {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_access_edit"), "cmd:/relay manage access-edit"))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_access_requests"), "cmd:/relay manage access-requests"))
	} else {
		if !directory {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_request_directory"), "cmd:/relay manage access-request directory"))
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_request_admin"), "cmd:/relay manage access-request administrator"))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage access")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_instances"), "cmd:/relay manage instances")).Build()
}

func (e *Engine) accessNotificationCard(owner relaypeer.Owner, role string) (*Card, error) {
	if !slices.Contains([]string{"directory", "administrator"}, role) {
		return nil, errors.New("relay: invalid instance role")
	}
	rm := e.relayManager
	var items []relayBulkItem
	for _, candidate := range rm.accessNotificationTargets() {
		target := candidate
		snapshot := bindingValueSnapshot(target)
		items = append(items, relayBulkItem{ID: snapshot, Label: target.Owner.Project + " · " + target.Owner.Platform, Snapshot: snapshot, Notice: &target})
	}
	if len(items) == 0 {
		return NewCard().Title(e.i18n.T("relay_bulk_access-notify"), "orange").Note(e.i18n.T("relay_access_notify_empty")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_access"), "cmd:/relay manage access")).Build(), nil
	}
	f, err := rm.newBulkForm(owner, "access-notify", role, items)
	return e.bulkCard(f), err
}

func (e *Engine) accessFormCard(owner relaypeer.Owner, requests bool) (*Card, error) {
	rm := e.relayManager
	if !rm.instanceAuthority(owner) {
		return nil, errors.New("relay: instance administrator required")
	}
	candidates := rm.accessCandidates(owner.Platform)
	rm.mu.RLock()
	revision := strconv.FormatUint(rm.access.Revision, 10)
	var pending []relayAccessRequest
	for _, r := range rm.access.Requests {
		if r.State == "pending" {
			pending = append(pending, r)
		}
	}
	rm.mu.RUnlock()
	var items []relayBulkItem
	counts := map[string]int{}
	for _, p := range candidates {
		principal := p
		counts[p.Project]++
		label := fmt.Sprintf("%s · %s %d", p.Project, e.i18n.T("relay_project_admin"), counts[p.Project])
		if requests {
			for _, r := range pending {
				if r.Owner.Project == p.Project && r.Owner.Platform == p.Platform && r.Owner.User == p.User {
					items = append(items, relayBulkItem{ID: r.ID, Label: label + " · " + e.i18n.T(MsgKey("relay_"+r.Role)), Snapshot: bindingValueSnapshot(r), Principal: &principal})
				}
			}
		} else {
			role := "relay_project_admin"
			candidate := relaypeer.Owner{Project: p.Project, Platform: p.Platform, User: p.User}
			if rm.directoryAuthority(candidate) {
				role = "relay_directory"
			}
			if rm.instanceAuthority(candidate) {
				role = "relay_administrator"
			}
			items = append(items, relayBulkItem{ID: bindingValueSnapshot(p), Label: label + " · " + e.i18n.T(MsgKey(role)), Principal: &principal})
		}
	}
	slices.SortFunc(items, func(a, b relayBulkItem) int {
		if a.Label < b.Label {
			return -1
		}
		if a.Label > b.Label {
			return 1
		}
		return 0
	})
	kind := "access"
	if requests {
		kind = "requests"
	}
	f, err := rm.newBulkForm(owner, kind, revision, items)
	return e.bulkCard(f), err
}
