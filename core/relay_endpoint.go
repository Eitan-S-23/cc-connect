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
	if err = p.Send(ctx, reply, e.i18n.Tf(MsgRelayCertificate, status.Identifier, relayStateText(e.i18n, status.State), status.NotAfter.UTC().Format(time.RFC3339), status.LastError)); err != nil {
		slog.Warn("relay: certificate notification failed; status remains queryable", "state", status.State, "error", err)
	}
}
