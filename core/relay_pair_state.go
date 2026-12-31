package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func pairTerminal(state string) bool {
	switch state {
	case "approved", "connected", "rejected", "cancelled", "expired", "failed":
		return true
	default:
		return false
	}
}

func (rm *RelayManager) savePairLocked(p peerForm) error {
	next := make(map[string]peerForm, len(rm.pairRequests)+1)
	for id, value := range rm.pairRequests {
		next[id] = value
	}
	next[p.ID] = p
	if err := rm.tasks.SetMeta("pair_requests", next); err != nil {
		return err
	}
	rm.pairRequests = next
	return nil
}

func (rm *RelayManager) schedulePairRequests() {
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	online := map[string]bool{}
	for _, peer := range peers.Peers() {
		online[peer.Node] = peers.Online(peer.Node)
	}
	rm.peersMu.Lock()
	if rm.taskCtx.Err() != nil {
		rm.peersMu.Unlock()
		return
	}
	if rm.pairFlights == nil {
		rm.pairFlights = map[string]context.CancelFunc{}
		rm.pairTargetNext = map[string]time.Time{}
	}
	now := time.Now()
	var requests []peerForm
	for _, p := range rm.pairRequests {
		requests = append(requests, p)
	}
	sort.Slice(requests, func(i, j int) bool { return requests[i].Next.Before(requests[j].Next) })
	var notices []peerForm
	for _, p := range requests {
		if p.State == "approved" && p.Invite != nil && online[p.Invite.Node] {
			p.State, p.Notified = "connected", false
			p.NoticeAttempts, p.NoticeNext = 0, time.Time{}
			if err := rm.savePairLocked(p); err != nil {
				continue
			}
		}
		if pairTerminal(p.State) && !p.Notified && p.NoticeAttempts < 5 && !now.Before(p.NoticeNext) {
			notices = append(notices, p)
		}
		if p.Invite == nil || now.Before(p.Next) {
			continue
		}
		if p.State == "needs_attention" {
			continue
		}
		if !pairTerminal(p.State) && (now.After(p.Expires) || p.Attempts >= 180 || p.Failures >= 8) {
			p.State, p.Reason, p.Finished, p.CancelPending = "expired", "budget_exhausted", now, true
			if err := rm.savePairLocked(p); err != nil {
				slog.Warn("relay: cannot persist pairing timeout", "request", p.ID)
				continue
			}
			notices = append(notices, p)
		}
		if pairTerminal(p.State) && (!p.CancelPending || p.CancelAttempts >= 4) {
			continue
		}
		if len(rm.pairFlights) >= 4 || rm.pairFlights[p.Invite.Node] != nil || now.Before(rm.pairTargetNext[p.Invite.Node]) {
			continue
		}
		ctx, cancel := context.WithTimeout(rm.taskCtx, 25*time.Second)
		rm.pairFlights[p.Invite.Node] = cancel
		rm.pairTargetNext[p.Invite.Node] = now.Add(3 * time.Second)
		rm.pairWorkers.Add(1)
		go rm.runPairRequest(ctx, cancel, p)
	}
	rm.peersMu.Unlock()
	for _, p := range notices {
		rm.notifyPairOutcome(p)
	}
}

func (rm *RelayManager) runPairRequest(ctx context.Context, cancel context.CancelFunc, p peerForm) {
	defer rm.pairWorkers.Done()
	var status string
	var err error
	if p.CancelPending {
		status, err = rm.peers.CancelPair(ctx, *p.Invite)
		if err == nil && status == "approved" {
			status, err = rm.peers.CompletePair(ctx, *p.Invite, p.Kind)
		}
	} else {
		status, err = rm.peers.WaitPair(ctx, *p.Invite, p.Kind)
	}
	cancel()
	rm.peersMu.Lock()
	delete(rm.pairFlights, p.Invite.Node)
	current, ok := rm.pairRequests[p.ID]
	if !ok {
		rm.peersMu.Unlock()
		return
	}
	if current.CancelPending && !p.CancelPending {
		current.Next = time.Now()
		_ = rm.savePairLocked(current)
		rm.peersMu.Unlock()
		return
	}
	current.Attempts++
	if p.CancelPending {
		current.CancelAttempts++
	}
	delay := 3*time.Second + time.Duration(rand.IntN(2000))*time.Millisecond
	if err != nil {
		current.Failures++
		current.Reason = "network"
		delay = time.Duration(1<<min(current.Failures, 6)) * time.Second
		var detail *relaypeer.Error
		if errors.As(err, &detail) {
			current.Reason = detail.Kind
			if detail.RetryAfter > delay {
				delay = detail.RetryAfter
			}
			if !detail.Temporary && !p.CancelPending {
				current.State, current.Finished = "failed", time.Now()
			}
		}
	} else {
		current.Failures, current.Reason = 0, ""
		if p.CancelPending {
			current.CancelPending = false
			if status == "approved" {
				current.State, current.Reason = "approved", "cancel_too_late"
				current.Notified, current.NoticeAttempts, current.NoticeNext = false, 0, time.Time{}
			}
		} else {
			if current.State != status {
				current.Notified, current.NoticeAttempts, current.NoticeNext = false, 0, time.Time{}
			}
			current.State = status
			if status == "needs_attention" {
				current.Reason = "concurrent_scope_review"
			}
			if pairTerminal(status) {
				current.Finished, current.Notified = time.Now(), false
			}
		}
	}
	if current.CancelAttempts >= 4 {
		current.CancelPending = false
	}
	current.Next = time.Now().Add(delay)
	rm.pairTargetNext[p.Invite.Node] = current.Next
	if saveErr := rm.savePairLocked(current); saveErr != nil {
		slog.Warn("relay: cannot persist pairing progress", "request", p.ID)
	}
	rm.peersMu.Unlock()
	slog.Debug("relay: pairing progress", "request", p.ID, "state", current.State, "attempts", current.Attempts, "reason", current.Reason)
	if pairTerminal(current.State) {
		rm.notifyPairOutcome(current)
	}
}

func (rm *RelayManager) cancelPairRequest(id string, owner relaypeer.Owner) error {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	p, ok := rm.pairRequests[id]
	if !ok || p.Owner != owner {
		return errors.New("relay: request unavailable for this actor")
	}
	if pairTerminal(p.State) {
		return nil
	}
	p.State, p.Finished, p.CancelPending, p.Notified, p.Next = "cancelled", time.Now(), true, false, time.Now()
	if err := rm.savePairLocked(p); err != nil {
		return err
	}
	if p.Invite != nil && rm.pairFlights[p.Invite.Node] != nil {
		rm.pairFlights[p.Invite.Node]()
	}
	return nil
}

func (e *Engine) pairRequestCard(p peerForm) *Card {
	state := p.State
	if state == "" {
		state = "pending"
	}
	if state == "approved" && p.Invite != nil && e.relayManager.peers.Online(p.Invite.Node) {
		state = "connected"
	}
	cb := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue").Markdown(p.Kind + "\n" + e.i18n.T(MsgKey("relay_pair_"+state)))
	if p.Reason != "" {
		cb.Note(e.i18n.T(MsgKey("relay_error_" + p.Reason)))
	}
	if p.Reason == "concurrent_scope_review" {
		for _, scope := range p.Scopes {
			cb.Markdown(e.peerScopeText(scope))
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select"))
	}
	if !pairTerminal(p.State) {
		cb.Note(p.Expires.Local().Format(time.RFC3339))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerCancel), "cmd:/relay peer cancel-request "+p.ID))
	}
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPairRefresh), "cmd:/relay peer finish "+p.ID))
	return cb.Build()
}

func (rm *RelayManager) notifyPairOutcome(p peerForm) {
	rm.peersMu.Lock()
	current, exists := rm.pairRequests[p.ID]
	if !exists || current.Notified || current.NoticeAttempts >= 5 || time.Now().Before(current.NoticeNext) || current.State != p.State {
		rm.peersMu.Unlock()
		return
	}
	current.NoticeAttempts++
	current.NoticeNext = time.Now().Add(time.Duration(1<<current.NoticeAttempts) * 5 * time.Second)
	err := rm.savePairLocked(current)
	rm.peersMu.Unlock()
	if err != nil {
		return
	}
	rm.mu.RLock()
	e := rm.engines[p.Owner.Project]
	rm.mu.RUnlock()
	if e == nil || !e.isAdmin(p.Owner.User) {
		return
	}
	platform := e.platformForName(p.Owner.Platform)
	route, ok := platform.(ReplyContextReconstructor)
	if !ok {
		return
	}
	reply, err := route.ReconstructReplyCtx(p.Owner.Session)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	if sender, ok := platform.(CardSender); ok {
		err = sender.SendCard(ctx, reply, e.pairRequestCard(p))
	} else {
		err = platform.Send(ctx, reply, e.pairRequestCard(p).RenderText())
	}
	if err != nil {
		slog.Warn("relay: pairing outcome notification failed", "request", p.ID)
		return
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	current, ok = rm.pairRequests[p.ID]
	if ok && current.State == p.State {
		current.Notified = true
		if err := rm.savePairLocked(current); err != nil {
			slog.Warn("relay: pairing notice receipt failed", "request", p.ID)
		}
	}
}

func (rm *RelayManager) notifyPeerConnected(node string) {
	rm.peersMu.Lock()
	var requests []peerForm
	for _, p := range rm.pairRequests {
		if p.Invite != nil && p.Invite.Node == node && p.State == "approved" {
			p.State, p.Notified = "connected", false
			p.NoticeAttempts, p.NoticeNext = 0, time.Time{}
			if rm.savePairLocked(p) == nil {
				requests = append(requests, p)
			}
		}
	}
	rm.peersMu.Unlock()
	if err := rm.resumeBindingReconciliation(node); err != nil {
		slog.Warn("relay: cannot resume binding reconciliation", "error", err)
	}
	for _, p := range requests {
		rm.notifyPairOutcome(p)
	}
	for _, i := range rm.peers.PeerRequests(node) {
		i.State = "connected"
		rm.deliverDurablePairNotice(i)
	}
}

func (e *Engine) relayPairError(err error) string {
	var project *relayProjectError
	if errors.As(err, &project) {
		return e.i18n.Tf(MsgKey("relay_project_"+project.Kind), project.Project)
	}
	var detail *relaypeer.Error
	if errors.As(err, &detail) {
		key := MsgKey("relay_error_" + detail.Kind)
		if msg := e.i18n.T(key); msg != string(key) {
			return msg
		}
		return e.i18n.T("relay_error_failed")
	}
	switch {
	case errors.Is(err, relaypeer.ErrOffline):
		return e.i18n.T(MsgRelayPeerOffline)
	case errors.Is(err, relaypeer.ErrDisconnected), errors.Is(err, context.DeadlineExceeded):
		return e.i18n.T(MsgRelayCheckStatus)
	case errors.Is(err, relaypeer.ErrCallLimit), errors.Is(err, errRemoteSubmitBusy):
		return e.i18n.T(MsgRelayRequestBusy)
	}
	switch err.Error() {
	case "relay: select an approval notification project":
		return e.i18n.T("relay_access_notify_required")
	case "relay: approval notification target changed":
		return e.i18n.T("relay_access_notify_changed")
	case "relay: access request already pending":
		return e.i18n.T("relay_access_notify_pending")
	case "relay: peer already paired; change permissions explicitly":
		return e.i18n.T(MsgRelayAlreadyPaired)
	case "relay: select 1-100 other projects":
		return e.i18n.T(MsgRelaySelectProjects)
	case "relay: add at most eleven projects at a time":
		return e.i18n.T(MsgRelayAddProjectsLimit)
	case "relay: too many new directions in one batch":
		return e.i18n.T(MsgRelayBatchDirectionsLimit)
	case "relay: select between 1 and 32 sharing projects":
		return e.i18n.T(MsgRelaySharingCount)
	case "relay: select at least one project", "relay: no binding changes selected", "relay: no selected bindings":
		return e.i18n.T(MsgRelayNoBindingChanges)
	case "relay: request unavailable for this actor", "relay: request unavailable":
		return e.i18n.T(MsgRelayPairNotFound)
	case "relay: selected execution preset is unavailable":
		return e.i18n.T("relay_unsupported_preset")
	case "relay: unknown peer", "relay: unknown instance selection", "relay: instance unavailable", "relay: instance is not paired":
		return e.i18n.T(MsgRelayInstanceUnavailable)
	case "relay: old instance action; refresh first", "relay: access changed; refresh before confirming",
		"relay: approval changed; reopen the approval list", "relay: binding changed", "relay: binding changed after preview",
		"relay: binding changed after permission preview", "relay: instruction card expired; reopen /relay",
		"relay: retained binding changed; reopen project selection", "relay: selection already submitted or changed; reopen project selection":
		return e.i18n.T(MsgRelayActionChanged)
	case "relay: draft unavailable", "relay: directory form expired", "relay: sharing form expired", "relay: stale sharing preview":
		return e.i18n.T(MsgRelayPeerFormExpired)
	}
	if strings.HasPrefix(err.Error(), "relay: invalid ") || strings.HasSuffix(err.Error(), " form required") {
		return e.i18n.T(MsgNativeFormInvalid)
	}
	for _, item := range []struct{ match, key string }{
		{"not authorized", "relay_permission_needed"}, {"explicitly denied", "relay_permission_needed"},
		{"cannot enforce", "relay_boundary_unavailable"}, {"does not support", "relay_boundary_unavailable"}, {"unsupported execution", "relay_boundary_unavailable"},
		{"inbox changed", "relay_inbox_changed"}, {"direct connection", "relay_pair_required"},
		{"stale selection", "relay_old_form"}, {"old form", "relay_old_form"}, {"peer paused", "relay_paused_hint"},
	} {
		if strings.Contains(err.Error(), item.match) {
			return e.i18n.T(MsgKey(item.key))
		}
	}
	return e.i18n.Tf(MsgError, err)
}

type relayProjectError struct{ Project, Kind string }

func (e *relayProjectError) Error() string {
	return fmt.Sprintf("relay: project %s: %s permission required", e.Project, e.Kind)
}
