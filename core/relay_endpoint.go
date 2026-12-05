package core

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaycert"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (rm *RelayManager) notifyCertificate(status relaycert.Status) {
	var owner relaypeer.Owner
	if err := rm.tasks.Meta("endpoint_owner", &owner); err != nil {
		slog.Warn("relay: certificate event has no notification route", "state", status.State)
		return
	}
	rm.mu.RLock()
	e := rm.engines[owner.Project]
	rm.mu.RUnlock()
	if e == nil {
		return
	}
	if !e.isAdmin(owner.User) || e.relayCommandDisabled("relay", owner.User) {
		return
	}
	p := e.platformForName(owner.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	reply, err := rc.ReconstructReplyCtx(owner.Session)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	if status.State == "ready" {
		rm.deliverPendingInvitation()
	}
	if err = p.Send(ctx, reply, e.i18n.Tf(MsgRelayCertificate, status.Identifier, relayStateText(e.i18n, status.State), status.NotAfter.UTC().Format(time.RFC3339), status.LastError)); err != nil {
		slog.Warn("relay: certificate notification failed; status remains queryable", "state", status.State, "error", err)
	}
}

func (rm *RelayManager) deliverPendingInvitation() {
	if !rm.endpointMu.TryLock() {
		return
	}
	defer rm.endpointMu.Unlock()
	var pending bool
	if rm.tasks.Meta("endpoint_invitation_pending", &pending) != nil || !pending {
		return
	}
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	status := peers.CertificateStatus()
	if status == nil || status.State != "ready" {
		return
	}
	var delivery struct {
		Attempts int
		Next     time.Time
	}
	_ = rm.tasks.Meta("endpoint_invitation_delivery", &delivery)
	if delivery.Attempts >= 5 || time.Now().Before(delivery.Next) {
		return
	}
	delivery.Attempts++
	delivery.Next = time.Now().Add(time.Duration(1<<delivery.Attempts) * 5 * time.Second)
	if err := rm.tasks.SetMeta("endpoint_invitation_delivery", delivery); err != nil {
		return
	}
	var owner relaypeer.Owner
	if rm.tasks.Meta("endpoint_owner", &owner) != nil {
		return
	}
	rm.mu.RLock()
	e := rm.engines[owner.Project]
	rm.mu.RUnlock()
	if e == nil || !e.isAdmin(owner.User) || e.relayCommandDisabled("relay", owner.User) {
		return
	}
	p := e.platformForName(owner.Platform)
	route, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	reply, err := route.ReconstructReplyCtx(owner.Session)
	if err != nil {
		return
	}
	if err = e.sendPeerInvite(p, &Message{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User, ReplyCtx: reply}); err != nil {
		slog.Warn("relay: ready invitation delivery failed", "attempt", delivery.Attempts)
		return
	}
	if err = rm.tasks.SetMeta("endpoint_invitation_pending", false); err != nil {
		slog.Warn("relay: cannot persist invitation receipt", "error", err)
	}
}
