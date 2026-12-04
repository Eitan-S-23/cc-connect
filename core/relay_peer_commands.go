package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type peerForm struct {
	ID, Kind string
	Owner    relaypeer.Owner
	Expires  time.Time
	Fields   []string
	Invite   *relaypeer.Invite
}

// Attachments and quoted attachments must be intercepted before debug logs,
// hooks, attachment persistence or model prompts, just like pasted invites.
func hasRelayInvitation(msg *Message) bool {
	if strings.Contains(msg.Content, "ccx1.") || strings.Contains(msg.ExtraContent, "ccx1.") {
		return true
	}
	for _, file := range msg.Files {
		if strings.EqualFold(filepath.Base(file.FileName), "cc-connect-invitation.txt") || bytes.Contains(file.Data, []byte("ccx1.")) {
			return true
		}
	}
	return false
}

func (e *Engine) peerOwner(msg *Message) relaypeer.Owner {
	return relaypeer.Owner{Project: e.name, Platform: msg.Platform, Session: msg.SessionKey, User: msg.UserID}
}
func (e *Engine) peerAuthority(p Platform, msg *Message) error {
	d, ok := p.(PrivateChatDetector)
	if !ok || !d.IsPrivateChat(msg.ReplyCtx) {
		return errors.New(e.i18n.T(MsgRelayLivePrivateOnly))
	}
	if msg.UserID == "" || !e.isAdmin(msg.UserID) || e.relayCommandDisabled("relay", msg.UserID) || e.relayCommandDisabled("bind", msg.UserID) {
		return errors.New(e.i18n.Tf(MsgAdminRequired, "/relay"))
	}
	return nil
}
func (e *Engine) cmdRelayPeer(p Platform, msg *Message, args []string) {
	if err := e.peerAuthority(p, msg); err != nil {
		e.reply(p, msg.ReplyCtx, err.Error())
		return
	}
	rm := e.relayManager
	if rm == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayNotAvailable))
		return
	}
	if err := rm.ensurePeers(); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
		return
	}
	if len(args) == 0 {
		e.replyWithCard(p, msg.ReplyCtx, e.peerMenu())
		return
	}
	var err error
	switch args[0] {
	case "listen", "connect", "grant", "share", "alias", "address", "approval":
		e.openPeerForm(p, msg, args[0], nil, "")
		return
	case "submit", "cancel":
		err = e.submitPeerForm(p, msg, args[0])
		if err == nil {
			return
		}
	case "invite":
		if rm.peers.Listener().URL == "" {
			e.openPeerForm(p, msg, "listen_invite", nil, e.i18n.T(MsgRelayPeerSetupInvite))
			return
		}
		err = e.sendPeerInvite(p, msg)
		if err == nil {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayPeerInviteSent))
			return
		}
	case "approve", "reject":
		if len(args) != 3 {
			err = errors.New(e.i18n.T(MsgRelayPeerApprovalUsage))
			break
		}
		err = rm.peers.Approve(args[1], args[2], args[0] == "approve", func(owner relaypeer.Owner, scopes []relaypeer.Scope) error {
			if owner != e.peerOwner(msg) {
				return errors.New(e.i18n.T(MsgRelayPeerOwner))
			}
			return rm.authorizePeerTargets(msg.Platform, msg.UserID, scopes)
		})
	case "finish":
		if len(args) != 2 {
			err = errors.New(e.i18n.T(MsgRelayPeerRequestID))
			break
		}
		rm.peersMu.Lock()
		pending, ok := rm.pairRequests[args[1]]
		rm.peersMu.Unlock()
		if !ok || pending.Owner != e.peerOwner(msg) || pending.Invite == nil {
			err = errors.New(e.i18n.T(MsgRelayPeerFormExpired))
			break
		}
		var status string
		status, err = rm.peers.CompletePair(e.ctx, *pending.Invite, pending.Kind)
		if err == nil {
			e.reply(p, msg.ReplyCtx, relayStateText(e.i18n, status))
			return
		}
	default:
		err = errors.New(e.i18n.T(MsgRelayPeerSecureCLI))
	}
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, e.peerMenu())
}

func (e *Engine) sendPeerInvite(p Platform, msg *Message) error {
	sender, ok := p.(FileSender)
	if !ok {
		return errors.New(e.i18n.T(MsgRelayPeerSecureCLI))
	}
	encoded, err := e.relayManager.peers.Invite(e.peerOwner(msg))
	if err != nil {
		return err
	}
	return sender.SendFile(e.ctx, msg.ReplyCtx, FileAttachment{FileName: "cc-connect-invitation.txt", Data: []byte(encoded)})
}

func (e *Engine) peerMenu() *Card {
	rm := e.relayManager
	cb := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue")
	cfg := rm.peers.Listener()
	cb.Markdown(fmt.Sprintf("%s\n%s\n%s", rm.peers.Alias(), rm.peers.Node(), cfg.URL))
	if cfg.URL == "" {
		cb.Note(e.i18n.T(MsgRelayPeerSetupRequired))
	} else {
		cb.Note(e.i18n.T(MsgRelayPeerCandidate))
	}
	for _, p := range rm.peers.Peers() {
		status := MsgRelayPeerOffline
		if rm.peers.Online(p.Node) {
			status = MsgRelayPeerOnline
		}
		cb.Markdown(p.Alias + " · " + e.i18n.T(status))
	}
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerListen), "cmd:/relay peer listen"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerConnect), "cmd:/relay peer connect"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerInvite), "cmd:/relay peer invite"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerPermissions), "cmd:/relay peer grant"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerShare), "cmd:/relay peer share"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerAlias), "cmd:/relay peer alias"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerAddress), "cmd:/relay peer address"))
	for _, i := range rm.peers.Pending() {
		b, _ := json.Marshal(i.Request)
		cb.Markdown(fmt.Sprintf("%s\n%s\n%s\n%s", i.ID, i.Applicant, i.Code, b))
		cb.Buttons(DefaultBtn(e.i18n.T(MsgRelayPeerConfirm), "cmd:/relay peer approval"))
	}
	return cb.Build()
}

func (e *Engine) openPeerForm(p Platform, msg *Message, kind string, invite *relaypeer.Invite, heading string) {
	forms, ok := p.(CardFormSender)
	if !ok || !forms.SupportsCardForms() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayPeerSecureCLI))
		return
	}
	fields := map[string][]string{
		"listen":        {"alias", "mode", "port", "url", "certificate", "key"},
		"listen_invite": {"alias", "mode", "port", "url", "certificate", "key"},
		"connect":       {"invitation"},
		"request":       {"alias", "source_project", "target_project", "operations"},
		"grant":         {"peer", "source_project", "target_project", "operations"},
		"share":         {"peer", "source_project", "target_project", "share", "path"},
		"alias":         {"alias", "project"},
		"address":       {"peer", "url"},
		"approval":      {"request_id", "alias", "decision"},
	}[kind]
	rm := e.relayManager
	form := peerForm{ID: relaytask.NewID(), Kind: kind, Owner: e.peerOwner(msg), Expires: time.Now().Add(10 * time.Minute), Fields: fields, Invite: invite}
	rm.peersMu.Lock()
	if rm.peerForms == nil {
		rm.peerForms = map[string]peerForm{}
	}
	for id, f := range rm.peerForms {
		if time.Now().After(f.Expires) {
			delete(rm.peerForms, id)
		}
	}
	if len(rm.peerForms) >= 64 {
		rm.peersMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayPeerFormExpired))
		return
	}
	rm.peerForms[form.ID] = form
	rm.peersMu.Unlock()
	native := CardForm{ID: form.ID, Submit: PrimaryBtn(e.i18n.T(MsgRelayPeerConfirm), "cmd:/relay peer submit"), Cancel: DefaultBtn(e.i18n.T(MsgRelayPeerCancel), "cmd:/relay peer cancel")}
	defaults := map[string]string{}
	if kind == "listen" || kind == "listen_invite" {
		defaults["alias"] = rm.peers.Alias()
		defaults["port"] = "9000"
		if _, err := relaypeer.CloudStudioURL(os.Getenv, 9000); err == nil {
			defaults["mode"] = "cloudstudio"
		}
	}
	for _, f := range fields {
		max := 256
		secret := f == "invitation"
		if secret {
			max = relaypeer.InviteLimit
		}
		required := f != "url" && f != "certificate" && f != "key"
		native.Fields = append(native.Fields, CardFormField{Name: f, Label: e.i18n.T(MsgKey("relay_field_" + f)), DefaultValue: defaults[f], Required: required, Secret: secret, MaxLength: max})
	}
	cb := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue")
	if heading != "" {
		cb.Markdown(heading)
	}
	cb.Form(native)
	e.replyWithCard(p, msg.ReplyCtx, cb.Build())
}

func (e *Engine) submitPeerForm(p Platform, msg *Message, action string) error {
	rm := e.relayManager
	if msg.Form == nil {
		return errors.New(e.i18n.T(MsgRelayPeerFormExpired))
	}
	rm.peersMu.Lock()
	form, ok := rm.peerForms[msg.Form.ID]
	rm.peersMu.Unlock()
	if !ok || form.Owner != e.peerOwner(msg) || time.Now().After(form.Expires) {
		return errors.New(e.i18n.T(MsgRelayPeerFormExpired))
	}
	if action == "cancel" {
		rm.peersMu.Lock()
		delete(rm.peerForms, form.ID)
		rm.peersMu.Unlock()
		e.replyWithCard(p, msg.ReplyCtx, e.peerMenu())
		return nil
	}
	values := msg.Form.Values
	for name, v := range values {
		found := false
		for _, allowed := range form.Fields {
			if name == allowed {
				found = true
			}
		}
		if !found || len(v) > 1000 {
			return errors.New(e.i18n.T(MsgRelayPeerInvalidField))
		}
	}
	var err error
	switch form.Kind {
	case "connect":
		var invite relaypeer.Invite
		invite, err = rm.peers.Probe(e.ctx, values["invitation"])
		if err == nil {
			rm.peersMu.Lock()
			delete(rm.peerForms, form.ID)
			rm.peersMu.Unlock()
			e.openPeerForm(p, msg, "request", &invite, e.i18n.T(MsgRelayPeerVerified)+"\n"+invite.Node)
			return nil
		}
	case "request":
		if form.Invite == nil {
			return errors.New(e.i18n.T(MsgRelayPeerFormExpired))
		}
		source := values["source_project"]
		if err = rm.authorizeLocalProject(msg.Platform, msg.UserID, rm.localProject(source)); err != nil {
			return err
		}
		scopes := []relaypeer.Scope{{Source: source, Target: values["target_project"], Operations: strings.Split(values["operations"], ",")}}
		if !relaypeer.ValidAlias(values["alias"]) {
			return errors.New(e.i18n.T(MsgRelayPeerInvalidAlias))
		}
		var code string
		code, err = rm.peers.Claim(e.ctx, *form.Invite, scopes)
		if err == nil {
			rm.peersMu.Lock()
			err = rm.rememberPairRequestLocked(form, values["alias"])
			if err == nil {
				delete(rm.peerForms, form.ID)
			}
			rm.peersMu.Unlock()
			if err != nil {
				return err
			}
			card := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue").Markdown(code).Note(e.i18n.T(MsgRelayPeerPending)).
				Buttons(DefaultBtn(e.i18n.T(MsgRelayPeerConfirm), "cmd:/relay peer finish "+form.Invite.ID)).Build()
			e.replyWithCard(p, msg.ReplyCtx, card)
			return nil
		}
	case "approval":
		if values["decision"] != "approve" && values["decision"] != "reject" {
			return errors.New(e.i18n.T(MsgRelayPeerDecision))
		}
		err = rm.peers.Approve(values["request_id"], values["alias"], values["decision"] == "approve", func(owner relaypeer.Owner, scopes []relaypeer.Scope) error {
			if owner != e.peerOwner(msg) {
				return errors.New(e.i18n.T(MsgRelayPeerOwner))
			}
			return rm.authorizePeerTargets(msg.Platform, msg.UserID, scopes)
		})
	case "listen", "listen_invite":
		err = rm.peers.SetAlias(values["alias"])
		if err != nil {
			return err
		}
		port, parseErr := strconv.Atoi(values["port"])
		if parseErr != nil || port < 1 || port > 65535 {
			return errors.New(e.i18n.T(MsgRelayPeerPort))
		}
		url := values["url"]
		mode := values["mode"]
		if mode == "cloudstudio" && url == "" {
			url, err = relaypeer.CloudStudioURL(os.Getenv, port)
			if err != nil {
				return err
			}
		}
		if mode != "cloudstudio" && mode != "proxy" && mode != "certificate" {
			return errors.New(e.i18n.T(MsgRelayPeerMode))
		}
		if err = rm.tasks.SetMeta("endpoint_owner", e.peerOwner(msg)); err != nil {
			return err
		}
		err = rm.peers.StartListener(relaypeer.ListenerConfig{Listen: fmt.Sprintf("0.0.0.0:%d", port), URL: url, TrustedProxy: mode != "certificate", CertFile: values["certificate"], KeyFile: values["key"]})
	case "grant":
		peer, ok := rm.peers.Peer(values["peer"])
		if !ok {
			return errors.New(e.i18n.T(MsgRelayPeerUnknown))
		}
		scopes := []relaypeer.Scope{{Source: values["source_project"], Target: values["target_project"], Operations: strings.Split(values["operations"], ",")}}
		if values["operations"] == "revoke" {
			scopes = nil
		}
		err = rm.peers.SetGrants(peer.Node, scopes, func(scopes []relaypeer.Scope) error { return rm.authorizePeerTargets(msg.Platform, msg.UserID, scopes) })
	case "share":
		peer, ok := rm.peers.Peer(values["peer"])
		if !ok {
			return errors.New(e.i18n.T(MsgRelayPeerUnknown))
		}
		if err = rm.authorizeLocalProject(msg.Platform, msg.UserID, rm.localProject(values["target_project"])); err != nil {
			return err
		}
		err = rm.addShare(relaySharedRoot{Node: peer.Node, Source: values["source_project"], Project: values["target_project"], Name: values["share"], Path: values["path"]})
	case "alias":
		if !relaypeer.ValidAlias(values["alias"]) {
			return errors.New(e.i18n.T(MsgRelayPeerInvalidAlias))
		}
		if err = rm.authorizeLocalProject(msg.Platform, msg.UserID, values["project"]); err != nil {
			return err
		}
		err = rm.setProjectAlias(values["alias"], values["project"])
	case "address":
		peer, ok := rm.peers.Peer(values["peer"])
		if !ok {
			return errors.New(e.i18n.T(MsgRelayPeerUnknown))
		}
		err = rm.peers.UpdateAddress(peer.Node, values["url"])
	default:
		err = errors.New(e.i18n.T(MsgRelayPeerFormExpired))
	}
	if err != nil {
		return err
	}
	rm.peersMu.Lock()
	delete(rm.peerForms, form.ID)
	rm.peersMu.Unlock()
	card := e.peerMenu()
	if form.Kind == "listen_invite" {
		// The listener is already committed. A file delivery failure must leave a
		// usable menu so the user can retry invitation generation, not setup.
		text := e.i18n.T(MsgRelayPeerInviteSent)
		if err := e.sendPeerInvite(p, msg); err != nil {
			text = e.i18n.Tf(MsgError, err)
		}
		card.Elements = append([]CardElement{CardMarkdown{Content: text}}, card.Elements...)
	}
	e.replyWithCard(p, msg.ReplyCtx, card)
	return nil
}

func (rm *RelayManager) authorizeLocalProject(platform, user, project string) error {
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil || e.platformForName(platform) == nil || user == "" || !e.isAdmin(user) || e.relayCommandDisabled("bind", user) || e.relayCommandDisabled("relay", user) {
		return errors.New("relay: administrator and bind permission required for every project on this platform")
	}
	return nil
}
func (rm *RelayManager) authorizePeerTargets(platform, user string, scopes []relaypeer.Scope) error {
	for _, scope := range scopes {
		if err := rm.authorizeLocalProject(platform, user, rm.localProject(scope.Target)); err != nil {
			return err
		}
	}
	return nil
}
func (rm *RelayManager) notifyPair(invite relaypeer.Invitation) {
	rm.mu.RLock()
	e := rm.engines[invite.Owner.Project]
	rm.mu.RUnlock()
	if e == nil {
		return
	}
	p := e.platformForName(invite.Owner.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	rctx, err := rc.ReconstructReplyCtx(invite.Owner.Session)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	b, _ := json.Marshal(invite.Request)
	if err = p.Send(ctx, rctx, e.i18n.T(MsgRelayPeerPending)+"\n"+invite.Applicant+"\n"+invite.Code+"\n"+string(b)+"\n/relay peer approve "+invite.ID+" <alias>"); err != nil {
		slog.Warn("relay: pairing notification failed; request remains in instance menu", "request", invite.ID, "error", err)
	}
}
