package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type bindingNoticeGroup struct {
	owner        relaypeer.Owner
	pending      bool
	requested    time.Time
	requests     map[string]bindingNoticeRequest
	legacy       map[string]bool
	legacyScopes map[string]map[string]bool
	legacyAll    map[string]bool
}

type bindingNoticeRequest struct {
	source, target relayProjectRef
	preset         string
}

const bindingNoticeFingerprintVersion = 1

func bindingNoticeKey(owner relaypeer.Owner, batch string) string {
	var value any = owner
	if batch != "" {
		value = struct {
			Batch string
			Owner relaypeer.Owner
		}{batch, owner}
	}
	b, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Notification identity excludes mutable approvals and batch IDs. The actual
// approval form still verifies every intent and authorization snapshot.
func bindingNoticeScope(edge relayManagedEdge) string {
	b, _ := json.Marshal(struct {
		Source, Target relayProjectRef
		Preset         string
	}{
		edge.Intent.Source, edge.Intent.Target, edge.Intent.Preset,
	})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func bindingNoticeLegacyScope(edge relayManagedEdge) string {
	b, _ := json.Marshal(struct {
		Source, Target             relayProjectRef
		Preset, Origin, Generation string
	}{edge.Intent.Source, edge.Intent.Target, edge.Intent.Preset, edge.Origin, edge.OriginGeneration})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func bindingNoticeFingerprint(group bindingNoticeGroup) string {
	var requests []string
	for request := range group.requests {
		requests = append(requests, request)
	}
	sort.Strings(requests)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(requests, "\n"))))
}

func bindingNoticeLegacyFingerprint(requests map[string]bool) string {
	var scopes []string
	for request := range requests {
		scopes = append(scopes, request)
	}
	sort.Strings(scopes)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(scopes, "\n"))))
}

func migratedBindingNotice(group bindingNoticeGroup, state relayManagementState, phase, fingerprint string) pairNoticeReceipt {
	receipt := pairNoticeReceipt{State: phase, Fingerprint: fingerprint, FingerprintVersion: bindingNoticeFingerprintVersion, Sent: true}
	for key, pending := range group.legacy {
		old, ok := state.Notices[key]
		want := "done"
		if pending {
			want = "pending"
		}
		if !ok || !old.Sent || old.State != want || old.Fingerprint != "" && old.Fingerprint != bindingNoticeLegacyFingerprint(group.legacyScopes[key]) {
			receipt.Sent = false
		}
		if old.Updated.After(receipt.Updated) {
			receipt.Updated = old.Updated
		}
	}
	return receipt
}

func bindingNoticeCard(engine *Engine, phase string, group bindingNoticeGroup) *Card {
	card := NewCard().Title(engine.i18n.T("relay_batch"), "blue").Note(engine.i18n.T(MsgKey("relay_notice_" + phase)))
	if phase == "pending" {
		keys := make([]string, 0, len(group.requests))
		for key := range group.requests {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := group.requests[keys[i]], group.requests[keys[j]]
			if a.source.key() != b.source.key() {
				return a.source.key() < b.source.key()
			}
			if a.target.key() != b.target.key() {
				return a.target.key() < b.target.key()
			}
			return a.preset < b.preset
		})
		const visibleRequests = 20
		for _, key := range keys[:min(len(keys), visibleRequests)] {
			request := group.requests[key]
			permission := engine.i18n.T("relay_legacy")
			if request.preset != "" {
				permission = engine.i18n.T(MsgKey("relay_" + request.preset))
			}
			card.Markdown(fmt.Sprintf("**%s → %s**\n%s\n%s: %s", engine.projectRefLabel(request.source), engine.projectRefLabel(request.target), engine.approvalRole(group.owner, request.source), engine.i18n.T("relay_field_preset"), permission))
			card.Divider()
		}
		if len(keys) > visibleRequests {
			card.Note(engine.i18n.Tf("relay_notice_more", len(keys)-visibleRequests))
		}
	}
	return card.ButtonsEqual(DefaultBtn(engine.i18n.T("relay_approvals"), "cmd:/relay manage notice "+bindingNoticeKey(group.owner, ""))).
		ButtonsEqual(DefaultBtn(engine.i18n.T("relay_drafts"), "cmd:/relay manage drafts")).Build()
}

func (rm *RelayManager) bindingNoticeOwner(ref relayProjectRef, approved *relaypeer.Owner) (relaypeer.Owner, bool) {
	if ref.Node != rm.tasks.Node {
		return relaypeer.Owner{}, false
	}
	if approved != nil {
		return *approved, true
	}
	project := rm.localProject(ref.Project)
	rm.mu.RLock()
	inbox, ok := rm.live.Inboxes[project]
	rm.mu.RUnlock()
	if !ok {
		return relaypeer.Owner{}, false
	}
	return relaypeer.Owner{Project: project, Platform: inbox.Platform, Session: inbox.SessionKey, User: inbox.UserID}, true
}

func (e *Engine) bindingNoticeStatusCard(owner relaypeer.Owner) (*Card, error) {
	state, err := e.relayManager.managementSnapshot()
	if err != nil {
		return nil, err
	}
	if len(e.approvalItems(owner, state, "")) > 0 {
		return e.approvalsCard(owner)
	}
	cb := NewCard().Title(e.i18n.T("relay_approvals"), "blue").Note(e.i18n.T("relay_notice_processed"))
	var ids []string
	for id := range state.Edges {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	seen := map[string]bool{}
	for _, id := range ids {
		edge := state.Edges[id]
		if edge.State == "preview" {
			continue
		}
		involved := false
		for _, role := range []struct {
			ref   relayProjectRef
			owner *relaypeer.Owner
		}{{edge.Intent.Source, edge.SourceOwner}, {edge.Intent.Target, edge.TargetOwner}} {
			actual, ok := e.relayManager.bindingNoticeOwner(role.ref, role.owner)
			involved = involved || ok && actual == owner
		}
		key := bindingNoticeScope(edge) + ":" + edge.State
		if !involved || seen[key] || len(seen) >= 20 {
			continue
		}
		seen[key] = true
		status := e.i18n.T("relay_notice_waiting_other")
		if managedEdgeTerminal(edge.State) {
			status = relayStateText(e.i18n, edge.State)
		}
		if !managedEdgeTerminal(edge.State) && !time.Now().Before(edge.Intent.Expires) {
			status = relayStateText(e.i18n, "expired")
		}
		cb.Markdown(e.projectRefLabel(edge.Intent.Source) + " → " + e.projectRefLabel(edge.Intent.Target) + " · " + status).Divider()
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage notice "+bindingNoticeKey(owner, ""))).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
}

func (rm *RelayManager) deliverBindingNotices() {
	if !rm.managementNoticeMu.TryLock() {
		return
	}
	defer rm.managementNoticeMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	groups := map[string]bindingNoticeGroup{}
	for _, edge := range state.Edges {
		if edge.State == "preview" || edge.Reused {
			continue
		}
		for _, role := range []struct {
			ref   relayProjectRef
			owner *relaypeer.Owner
		}{{edge.Intent.Source, edge.SourceOwner}, {edge.Intent.Target, edge.TargetOwner}} {
			if !managedEdgeTerminal(edge.State) && (edge.Intent.Source.Node == rm.tasks.Node && !edge.ReuseChecked || role.ref == edge.Intent.Target && edge.Intent.Source.Node != rm.tasks.Node && edge.Origin == rm.tasks.Node && !edge.TargetRequested) {
				continue
			}
			owner, ok := rm.bindingNoticeOwner(role.ref, role.owner)
			if !ok {
				continue
			}
			key := bindingNoticeKey(owner, "")
			rm.mu.RLock()
			engine := rm.engines[owner.Project]
			rm.mu.RUnlock()
			if engine == nil {
				continue
			}
			needsApproval := engine.canApproveEdge(owner, edge)
			group := groups[key]
			group.owner = owner
			group.pending = group.pending || needsApproval
			if group.legacyScopes == nil {
				group.legacyScopes = map[string]map[string]bool{}
			}
			if group.legacyAll == nil {
				group.legacyAll = map[string]bool{}
			}
			if group.legacy == nil {
				group.legacy = map[string]bool{}
			}
			legacy := bindingNoticeKey(owner, edge.Intent.Batch)
			group.legacy[legacy] = group.legacy[legacy] || !managedEdgeTerminal(edge.State)
			if group.legacyScopes[legacy] == nil {
				group.legacyScopes[legacy] = map[string]bool{}
			}
			legacyScope := bindingNoticeLegacyScope(edge)
			group.legacyScopes[legacy][legacyScope] = true
			group.legacyAll[legacyScope] = true
			if needsApproval {
				if group.requests == nil {
					group.requests = map[string]bindingNoticeRequest{}
				}
				group.requests[bindingNoticeScope(edge)] = bindingNoticeRequest{source: edge.Intent.Source, target: edge.Intent.Target, preset: edge.Intent.Preset}
				requested := edge.Requested
				if requested.IsZero() {
					requested = edge.Intent.Expires.Add(-24 * time.Hour)
				}
				if requested.After(group.requested) {
					group.requested = requested
				}
			}
			groups[key] = group
		}
	}
	var keys []string
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ctx, cancel := context.WithTimeout(rm.taskCtx, 8*time.Second)
	defer cancel()
	count := 0
	for _, key := range keys {
		if count >= 8 || ctx.Err() != nil {
			return
		}
		group := groups[key]
		phase := "done"
		if group.pending {
			phase = "pending"
		}
		receipt, known := state.Notices[key]
		if !group.pending && !known {
			continue // No approval was requested from this owner.
		}
		fingerprint := bindingNoticeFingerprint(group)
		if !known {
			receipt = migratedBindingNotice(group, state, phase, fingerprint)
			receipt.RequestSeen, receipt.LastNotified = group.requested, receipt.Updated
			if err := rm.updateManagement(func(s *relayManagementState) error { s.Notices[key] = receipt; return nil }); err != nil {
				continue
			}
		}
		if receipt.FingerprintVersion == 0 && receipt.State == phase && receipt.Fingerprint != "" && receipt.Fingerprint == bindingNoticeLegacyFingerprint(group.legacyAll) {
			receipt.Fingerprint = fingerprint
			receipt.FingerprintVersion = bindingNoticeFingerprintVersion
			if err := rm.updateManagement(func(s *relayManagementState) error { s.Notices[key] = receipt; return nil }); err != nil {
				continue
			}
		}
		newRequest := group.requested.After(receipt.RequestSeen)
		lastNotified := receipt.LastNotified
		if lastNotified.IsZero() {
			lastNotified = receipt.Updated // Compatibility with pre-TTL receipts.
		}
		changed := receipt.State != phase || receipt.Fingerprint != fingerprint || receipt.FingerprintVersion != bindingNoticeFingerprintVersion
		remind := group.pending && receipt.Sent && newRequest && !lastNotified.IsZero() && !time.Now().Before(lastNotified.Add(rm.bindingReminderTTL()))
		if changed || remind {
			previous := receipt
			receipt = pairNoticeReceipt{State: phase, Fingerprint: fingerprint, FingerprintVersion: bindingNoticeFingerprintVersion,
				RequestSeen: group.requested, LastNotified: previous.LastNotified}
			if !remind && !newRequest && previous.MessageID != "" {
				// Approval progress updates the old notice. It is not a new request.
				receipt.MessageID, receipt.DeliveryID = previous.MessageID, previous.DeliveryID
			}
		}
		if group.requested.After(receipt.RequestSeen) {
			receipt.RequestSeen = group.requested
			if err := rm.updateManagement(func(s *relayManagementState) error { s.Notices[key] = receipt; return nil }); err != nil {
				continue
			}
		}
		if receipt.Sent || receipt.Attempts >= 5 || time.Now().Before(receipt.Next) {
			continue
		}
		// Server deduplication has a finite lifetime. Do not replay an uncertain
		// creation after a long restart; the approval list remains authoritative.
		if receipt.MessageID == "" && !receipt.FirstAttempt.IsZero() && time.Since(receipt.FirstAttempt) > 30*time.Minute {
			continue
		}
		if rm.authorizeLocalProject(group.owner.Platform, group.owner.User, group.owner.Project) != nil {
			continue
		}
		rm.mu.RLock()
		engine := rm.engines[group.owner.Project]
		rm.mu.RUnlock()
		if engine == nil {
			continue
		}
		platform := engine.platformForName(group.owner.Platform)
		route, ok := platform.(ReplyContextReconstructor)
		if !ok {
			continue
		}
		reply, err := route.ReconstructReplyCtx(group.owner.Session)
		if err != nil {
			continue
		}
		receipt.Attempts++
		receipt.FingerprintVersion = bindingNoticeFingerprintVersion
		if receipt.DeliveryID == "" {
			receipt.DeliveryID = relaytask.NewID()
		}
		if receipt.FirstAttempt.IsZero() {
			receipt.FirstAttempt = time.Now()
		}
		receipt.Updated = time.Now()
		receipt.Next = time.Now().Add(time.Duration(1<<receipt.Attempts) * 5 * time.Second)
		if err := rm.updateManagement(func(s *relayManagementState) error {
			s.Notices[key] = receipt
			return nil
		}); err != nil {
			continue
		}
		count++
		card := bindingNoticeCard(engine, phase, group)
		sendCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		newCard := receipt.MessageID == ""
		if sender, ok := platform.(DurableCardSender); ok {
			receipt.MessageID, err = sender.SendOrUpdateCard(sendCtx, reply, receipt.MessageID, receipt.DeliveryID, card)
		} else if sender, ok := platform.(CardSender); ok {
			err = sender.SendCard(sendCtx, reply, card)
		} else {
			err = platform.Send(sendCtx, reply, card.RenderText())
		}
		stop()
		if err == nil {
			receipt.Sent = true
			if newCard {
				receipt.LastNotified = time.Now()
			}
			_ = rm.updateManagement(func(s *relayManagementState) error {
				if s.Notices[key].State == phase && s.Notices[key].Fingerprint == fingerprint {
					s.Notices[key] = receipt
				}
				return nil
			})
		}
	}
}
