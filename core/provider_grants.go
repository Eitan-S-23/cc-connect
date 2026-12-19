package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (e *Engine) providerGrantHelp(target providerSyncTarget, push bool) string {
	name := target.SenderAlias
	if name == "" {
		name = e.i18n.T("provider_grant_sender")
	}
	if push {
		return e.i18n.Tf("provider_push_permission_help", target.Alias, name)
	}
	return e.i18n.Tf("provider_sync_permission_help", target.Alias, name)
}

func providerGrantRevision(peer relaypeer.Peer) string {
	return fmt.Sprintf("%s.%d", peer.Generation, peer.PermissionVersion)
}

func providerGranted(peer relaypeer.Peer, id string) bool {
	for _, g := range peer.Grants {
		if g.BindingID == id && g.Instance && g.Future && g.Source == "*" && g.Target == "*" && slices.Contains(g.Operations, strings.ReplaceAll(id, "-", "_")) {
			return !g.Deny
		}
	}
	return false
}

func (e *Engine) providerGrantSummary(edit, push bool) string {
	state := func(v bool) string {
		if v {
			return e.i18n.T("provider_grant_allowed")
		}
		return e.i18n.T("provider_grant_missing")
	}
	return e.i18n.Tf("provider_grant_status", state(edit), state(push))
}

// Never infer the receiver's permissions from local rules or old pairing data.
func (e *Engine) providerOutboundStatus(peer relaypeer.Peer) string {
	peers := e.relayManager.peers
	if peer.Paused {
		return e.i18n.T("provider_sync_paused")
	}
	if !peers.Online(peer.Node) {
		return e.i18n.T("provider_grant_offline")
	}
	ctx, cancel := context.WithTimeout(e.ctx, 1500*time.Millisecond)
	defer cancel()
	var caps providerSyncCapabilities
	err := peers.Call(ctx, peer.Node, "provider_sync_capabilities", providerSyncWire{ID: relaytask.NewID(), Generation: peer.Generation}, &caps)
	current, ok := peers.Peer(peer.Node)
	if err != nil || !ok || current.Generation != peer.Generation || current.Paused {
		return e.i18n.T("provider_grant_unknown")
	}
	if caps.Paused {
		return e.i18n.T("provider_sync_paused")
	}
	if caps.Version < 2 {
		return e.i18n.T("provider_grant_old")
	}
	summary := e.providerGrantSummary(caps.Authorized, caps.Push)
	if relaypeer.ValidAlias(caps.SenderAlias) {
		summary += "\n" + e.i18n.Tf("provider_grant_alias", caps.SenderAlias)
	}
	return summary
}

func (e *Engine) addProviderGrants(cb *CardBuilder, peer relaypeer.Peer) {
	edit, push := providerGranted(peer, "provider-sync"), providerGranted(peer, "provider-push")
	cb.Markdown(e.i18n.Tf("provider_grant_in", peer.Alias) + "\n" + e.providerGrantSummary(edit, push)).
		Markdown(e.i18n.Tf("provider_grant_out", peer.Alias) + "\n" + e.providerOutboundStatus(peer)).Note(e.i18n.T("provider_grant_scope"))
	for _, id := range []string{"provider-sync", "provider-push"} {
		action, label := id, strings.ReplaceAll(id, "-", "_")+"_grant"
		if providerGranted(peer, id) {
			action += "-revoke"
			label = strings.ReplaceAll(id, "-", "_") + "_revoke"
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgKey(label)), "cmd:/relay manage "+action+"-check "+peer.Node+" "+providerGrantRevision(peer)))
	}
}

func (e *Engine) providerGrantAction(owner relaypeer.Owner, args []string) (*Card, error) {
	rm := e.relayManager
	if len(args) != 3 || !rm.instanceAuthority(owner) {
		return nil, errors.New(e.i18n.T("relay_error_instance_authority"))
	}
	peer, ok := rm.peers.Peer(args[1])
	action := args[0]
	if !ok || peer.Node != args[1] || providerGrantRevision(peer) != args[2] {
		return nil, errors.New(e.i18n.T("provider_grant_stale"))
	}
	base := strings.TrimSuffix(strings.TrimSuffix(action, "-check"), "-confirm")
	id, remove := strings.CutSuffix(base, "-revoke")
	if (id != "provider-sync" && id != "provider-push") || providerGranted(peer, id) != remove {
		return nil, errors.New(e.i18n.T("provider_grant_stale"))
	}
	op := strings.ReplaceAll(id, "-", "_")
	if strings.HasSuffix(action, "-check") {
		title := MsgKey(op + "_grant")
		if remove {
			title = MsgKey(op + "_revoke")
		}
		return NewCard().Title(e.i18n.T(title), "blue").Markdown(e.i18n.Tf("provider_grant_in", peer.Alias) + "\n" + e.i18n.T(title+"_help")).
			ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage "+base+"-confirm "+peer.Node+" "+args[2])).
			ButtonsEqual(DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage node "+peer.Node)).Build(), nil
	}
	if action != base+"-confirm" {
		return nil, errors.New(e.i18n.T("provider_grant_stale"))
	}
	if err := rm.authorizeLocalProject(owner.Platform, owner.User, owner.Project); err != nil {
		return nil, err
	}
	scope := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, Operations: []string{op}, BindingID: id}
	err := rm.peers.EditGrantsAt(peer, []relaypeer.Scope{scope}, remove, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(owner, scopes, false) })
	if err != nil {
		return nil, err
	}
	return e.relayNodeCard(owner, peer.Node)
}
