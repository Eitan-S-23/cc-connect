package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type peerForm struct {
	ID, Kind        string
	FormID          string
	ProjectChoices  []string
	InstanceAllowed bool
	Edited          bool
	Updated         time.Time
	Owner           relaypeer.Owner
	Expires         time.Time
	Fields          []string
	Invite          *relaypeer.Invite
	State           string
	Reason          string
	Attempts        int
	Failures        int
	Next            time.Time
	Finished        time.Time
	Notified        bool
	NoticeAttempts  int
	NoticeNext      time.Time
	CancelPending   bool
	CancelAttempts  int
	Scopes          []relaypeer.Scope
	Values          map[string]string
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
		e.replyWithCard(p, msg.ReplyCtx, e.relayInstancesCard())
		return
	}
	var err error
	switch args[0] {
	case "resume":
		if len(args) != 2 {
			err = errors.New(e.i18n.T(MsgRelayPeerFormExpired))
			break
		}
		rm.peersMu.Lock()
		draft, ok := rm.peerForms[args[1]]
		rm.peersMu.Unlock()
		if !ok || draft.Owner != e.peerOwner(msg) || time.Now().After(draft.Expires) {
			err = errors.New(e.i18n.T(MsgRelayPeerFormExpired))
			break
		}
		if draft.Kind == "auto_endpoint" {
			_, err = e.preparePeerInvitation(p, msg)
			if err == nil {
				return
			}
		} else {
			e.openPeerForm(p, msg, draft.Kind, draft.Invite, "", draft.ID)
			return
		}
	case "new":
		if len(args) != 2 || !slices.Contains([]string{"connect", "grant", "share"}, args[1]) {
			err = errors.New(e.i18n.T(MsgRelayPeerInvalidField))
			break
		}
		if args[1] == "share" {
			e.cmdRelayManagement(p, msg, []string{"share-home"})
			return
		}
		e.openPeerForm(p, msg, args[1], nil, "", "new")
		return
	case "share":
		e.cmdRelayManagement(p, msg, []string{"share-home"})
		return
	case "listen", "connect", "alias", "address", "approval", "peer_rename":
		e.openPeerForm(p, msg, args[0], nil, "")
		return
	case "grant":
		e.replyWithCard(p, msg.ReplyCtx, e.peerPermissionsCard(e.peerOwner(msg)))
		return
	case "grant-add":
		e.openPeerForm(p, msg, "grant", nil, "")
		return
	case "revoke":
		if len(args) != 3 {
			err = errors.New(e.i18n.T(MsgRelayPeerInvalidField))
			break
		}
		err = e.revokePeerScope(e.peerOwner(msg), args[1], args[2])
		if err == nil {
			e.replyWithCard(p, msg.ReplyCtx, e.peerPermissionsCard(e.peerOwner(msg)))
			return
		}
	case "submit", "cancel":
		err = e.submitPeerForm(p, msg, args[0])
		if err == nil {
			return
		}
	case "invite":
		e.openPeerForm(p, msg, "invite_name", nil, e.i18n.T("relay_pair_setup_auto"))
		return
	case "decide":
		if len(args) != 3 {
			err = errors.New(e.i18n.T(MsgRelayPeerRequestID))
			break
		}
		err = e.decidePair(msg, args[1], args[2])
		if err != nil {
			if i, ok := rm.peers.PairRequest(args[1]); ok && i.Owner == e.peerOwner(msg) && pairTerminal(i.State) {
				card := e.pairApprovalCard(i)
				card.Elements = append(card.Elements, CardNote{Text: e.relayPairError(err)})
				e.replyWithCard(p, msg.ReplyCtx, card)
				return
			}
		}
		if err == nil {
			i, _ := rm.peers.PairRequest(args[1])
			e.replyWithCard(p, msg.ReplyCtx, e.pairApprovalCard(i))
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
			err = errors.New(e.i18n.T(MsgRelayPairNotFound))
			break
		}
		e.replyWithCard(p, msg.ReplyCtx, e.pairRequestCard(pending))
		return
	case "cancel-request":
		if len(args) != 2 {
			err = errors.New(e.i18n.T(MsgRelayPeerRequestID))
			break
		}
		err = rm.cancelPairRequest(args[1], e.peerOwner(msg))
	case "projects":
		if len(args) != 2 {
			err = errors.New(e.i18n.T(MsgRelayPeerUnknown))
			break
		}
		peer, ok := rm.peers.Peer(args[1])
		if !ok {
			err = errors.New(e.i18n.T(MsgRelayPeerUnknown))
			break
		}
		source, sourceErr := rm.externalProject(e.name)
		if sourceErr != nil {
			err = sourceErr
			break
		}
		var names []string
		err = rm.peers.Call(e.ctx, peer.Node, "projects", relayWireRequest{Source: source}, &names)
		if err == nil {
			card := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue")
			for _, name := range names {
				card.ButtonsEqual(DefaultBtn(name+"@"+peer.Alias, "cmd:/bind "+name+"@"+peer.Alias))
			}
			if len(names) == 0 {
				card.Note(e.i18n.T("relay_no_bindable_projects"))
			}
			e.replyWithCard(p, msg.ReplyCtx, card.Build())
			return
		}
	default:
		err = errors.New(e.i18n.T(MsgRelayPeerSecureCLI))
	}
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.relayPairError(err))
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, e.relayHomeCard(e.peerOwner(msg)))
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
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_bindable_projects"), "cmd:/relay peer projects "+p.Alias))
	}
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerListen), "cmd:/relay peer listen"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerConnect), "cmd:/relay peer connect"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerInvite), "cmd:/relay peer invite"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerPermissions), "cmd:/relay peer grant"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerShare), "cmd:/relay peer share"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerAlias), "cmd:/relay peer alias"))
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgRelayPeerAddress), "cmd:/relay peer address"))
	for _, i := range rm.peers.Pending() {
		cb.Markdown(e.pairSummary(i))
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_pair_approve"), "cmd:/relay peer decide "+i.ID+" approve"))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_pair_reject"), "cmd:/relay peer decide "+i.ID+" reject"))
	}
	rm.peersMu.Lock()
	for _, form := range rm.peerForms {
		if form.Owner.Project == e.name && time.Now().Before(form.Expires) {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_resume_draft"), "cmd:/relay peer resume "+form.ID))
		}
	}
	for _, request := range rm.pairRequests {
		if request.Owner.Project == e.name {
			cb.ButtonsEqual(DefaultBtn(request.Kind+": "+e.i18n.T("relay_pair_"+MsgKey(request.State)), "cmd:/relay peer finish "+request.ID))
		}
	}
	rm.peersMu.Unlock()
	return cb.Build()
}

func (e *Engine) openPeerForm(p Platform, msg *Message, kind string, invite *relaypeer.Invite, heading string, resumeID ...string) {
	forms, ok := p.(CardFormSender)
	if !ok || !forms.SupportsCardForms() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayPeerSecureCLI))
		return
	}
	fields := map[string][]string{
		"invite_name":        {"alias"},
		"listen":             {"mode"},
		"listen_cloudstudio": {"alias", "port"},
		"listen_proxy":       {"alias", "port", "url"},
		"listen_certificate": {"alias", "port", "url", "certificate", "key"},
		"listen_invite":      {"alias", "mode", "port", "url", "certificate", "key"},
		"connect":            {"invitation"},
		"request":            {"alias", "scope_mode", "direction", "future", "source_project", "target_project", "operations"},
		"grant":              {"peer", "action", "source_project", "target_project", "operations", "preset"},
		"share":              {"peer", "source_project", "target_project", "share", "path"},
		"alias":              {"alias", "project"},
		"address":            {"peer", "url"},
		"approval":           {"request_id", "alias", "decision"},
		"peer_rename":        {"peer", "alias"},
	}[kind]
	rm := e.relayManager
	form := peerForm{ID: relaytask.NewID(), Kind: kind, Owner: e.peerOwner(msg), Expires: time.Now().Add(30 * time.Minute), Fields: fields, Invite: invite}
	rm.peersMu.Lock()
	if rm.peerForms == nil {
		rm.peerForms = map[string]peerForm{}
	}
	for _, saved := range rm.peerForms {
		if saved.Owner != form.Owner || saved.Kind != kind || !time.Now().Before(saved.Expires) {
			continue
		}
		if len(resumeID) > 0 && saved.ID != resumeID[0] {
			continue
		}
		if (invite == nil) != (saved.Invite == nil) || invite != nil && invite.ID != saved.Invite.ID {
			continue
		}
		if form.Updated.IsZero() || saved.Updated.After(form.Updated) {
			form = saved
		}
	}
	rm.peersMu.Unlock()
	native := CardForm{ID: form.ID, Submit: PrimaryBtn(e.i18n.T(MsgRelayPeerConfirm), "cmd:/relay peer submit"), Cancel: DefaultBtn(e.i18n.T(MsgRelayPeerCancel), "cmd:/relay peer cancel")}
	native.StackButtons = true
	defaults := map[string]string{}
	if strings.HasPrefix(kind, "listen") {
		defaults["alias"] = rm.peers.Alias()
		defaults["port"] = "9000"
		defaults["mode"] = "proxy"
		if _, err := relaypeer.CloudStudioURL(os.Getenv, 9000); err == nil {
			defaults["mode"] = "cloudstudio"
		}
		if kind != "listen" {
			delete(defaults, "mode")
		}
	}
	if kind == "invite_name" {
		defaults["alias"] = rm.peers.Alias()
	}
	if kind == "request" {
		defaults["source_project"], _ = rm.externalProject(e.name)
		defaults["scope_mode"], defaults["direction"], defaults["future"] = "projects", "forward", "no"
		defaults["operations"] = "submit,query,stop,input,artifact"
		if invite != nil {
			defaults["alias"] = invite.Alias
			if defaults["alias"] == "" {
				defaults["alias"] = "peer-" + invite.Node[:8]
			}
			if len(invite.Projects) == 1 {
				defaults["target_project"] = invite.Projects[0]
			}
			for _, name := range invite.Projects {
				if name == e.name {
					defaults["target_project"] = name
				}
			}
			if rm.instanceAuthority(e.peerOwner(msg)) && invite.Instances {
				defaults["scope_mode"], defaults["direction"] = "instance", "both"
			}
		}
	}
	if kind == "grant" {
		defaults["action"], defaults["operations"] = "add", "submit,query,stop,input,artifact"
		defaults["preset"] = "legacy"
	}
	// Reopening retains the original callback identity and committed values.
	rm.peersMu.Lock()
	for key, value := range form.Values {
		defaults[key] = value
	}
	form.Values = defaults
	if err := rm.savePeerFormLocked(form); err != nil {
		rm.peersMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.relayPairError(err))
		return
	}
	rm.peersMu.Unlock()
	for _, f := range fields {
		if (kind == "listen" || kind == "listen_invite") && defaults["mode"] == "cloudstudio" && (f == "certificate" || f == "key") {
			continue
		}
		max := 256
		secret := f == "invitation"
		if secret {
			max = relaypeer.InviteLimit
		}
		required := f != "url" && f != "certificate" && f != "key" && f != "source_project" && f != "target_project"
		field := CardFormField{Name: f, Label: e.i18n.T(MsgKey("relay_field_" + f)), DefaultValue: defaults[f], Required: required, Secret: secret, MaxLength: max}
		if f == "mode" {
			field.Options = []CardSelectOption{{Text: e.i18n.T("relay_mode_proxy"), Value: "proxy"}, {Text: e.i18n.T("relay_mode_cloudstudio"), Value: "cloudstudio"}, {Text: e.i18n.T("relay_mode_certificate"), Value: "certificate"}}
		}
		if f == "peer" {
			for _, peer := range rm.peers.Peers() {
				field.Options = append(field.Options, CardSelectOption{Text: peer.Alias, Value: peer.Node})
			}
		}
		if kind == "listen_certificate" && (f == "certificate" || f == "key" || f == "url") || kind == "listen_proxy" && f == "url" {
			field.Required = true
		}
		if f == "operations" {
			field.Options = relayOperationOptions(e.i18n)
			field.Multi = true
		}
		if f == "preset" {
			for _, preset := range []string{"legacy", "blocked", RelayReadOnly, RelayWorkspace, RelayFullAccess} {
				label := MsgKey("relay_" + preset)
				if preset == "blocked" {
					label = "relay_deny"
				}
				field.Options = append(field.Options, CardSelectOption{Text: e.i18n.T(label), Value: preset})
			}
		}
		if f == "scope_mode" {
			field.Options = []CardSelectOption{{Text: e.i18n.T("relay_pair_projects"), Value: "projects"}}
			if invite != nil && invite.Instances && rm.instanceAuthority(e.peerOwner(msg)) {
				field.Options = append(field.Options, CardSelectOption{Text: e.i18n.T("relay_pair_instance"), Value: "instance"})
			}
		}
		if f == "direction" {
			field.Options = []CardSelectOption{{Text: e.i18n.T("relay_direction_forward"), Value: "forward"}, {Text: e.i18n.T("relay_direction_both"), Value: "both"}}
		}
		if f == "future" {
			field.Options = []CardSelectOption{{Text: e.i18n.T("relay_future_no"), Value: "no"}, {Text: e.i18n.T("relay_future_yes"), Value: "yes"}}
		}
		if f == "action" {
			field.Options = []CardSelectOption{{Text: e.i18n.T("relay_grant_add"), Value: "add"}, {Text: e.i18n.T("relay_grant_remove"), Value: "remove"}}
		}
		if kind == "request" && f == "source_project" {
			for _, name := range rm.peerProjectList(e.peerOwner(msg)) {
				field.Options = append(field.Options, CardSelectOption{Text: name, Value: name})
			}
		}
		if kind == "request" && f == "target_project" && invite != nil {
			for _, name := range invite.Projects {
				field.Options = append(field.Options, CardSelectOption{Text: name, Value: name})
			}
		}
		native.Fields = append(native.Fields, field)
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
	if saved, ok := rm.pairByForm(msg.Form.ID, e.peerOwner(msg)); ok {
		e.replyWithCard(p, msg.ReplyCtx, e.pairRequestCard(saved))
		return nil
	}
	rm.peersMu.Lock()
	form, ok := rm.peerForms[msg.Form.ID]
	rm.peersMu.Unlock()
	if !ok || form.Owner != e.peerOwner(msg) || time.Now().After(form.Expires) {
		return errors.New(e.i18n.T(MsgRelayPeerFormExpired))
	}
	if action == "cancel" {
		rm.peersMu.Lock()
		rm.removePeerFormLocked(form.ID)
		rm.peersMu.Unlock()
		e.replyWithCard(p, msg.ReplyCtx, e.relayHomeCard(e.peerOwner(msg)))
		return nil
	}
	values := map[string]string{}
	for key, value := range form.Values {
		values[key] = value
	}
	for key, value := range msg.Form.Values {
		values[key] = value
	}
	if alias, exists := values["alias"]; exists {
		values["alias"] = relaypeer.NormalizeAlias(alias)
	}
	for name, v := range msg.Form.Values {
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
	if form.Kind != "connect" {
		// Keep the user's non-secret draft across validation and transient failures.
		rm.peersMu.Lock()
		form.Values = values
		form.Edited, form.Updated = true, time.Now()
		err := rm.savePeerFormLocked(form)
		rm.peersMu.Unlock()
		if err != nil {
			return err
		}
	}
	var err error
	switch form.Kind {
	case "peer_rename":
		if !rm.instanceAuthority(e.peerOwner(msg)) {
			return errors.New(e.i18n.T("relay_error_instance_authority"))
		}
		err = rm.peers.RenamePeer(values["peer"], values["alias"])
	case "invite_name":
		if err := rm.peers.SetAlias(values["alias"]); err != nil {
			return err
		}
		ready, err := e.preparePeerInvitation(p, msg)
		if err != nil {
			return err
		}
		if !ready {
			return nil
		}
		if err := e.sendPeerInvite(p, msg); err != nil {
			return err
		}
	case "auto_endpoint":
		if err := e.submitAutomaticEndpoint(msg, form, values); err != nil {
			return err
		}
		e.reply(p, msg.ReplyCtx, e.i18n.T("relay_endpoint_preparing"))
	case "connect":
		var invite relaypeer.Invite
		invite, err = rm.peers.Probe(e.ctx, values["invitation"])
		if err != nil && invite.ID != "" {
			rm.peersMu.Lock()
			pending, ok := rm.pairRequests[invite.ID]
			rm.peersMu.Unlock()
			if ok && pending.Owner == e.peerOwner(msg) {
				e.replyWithCard(p, msg.ReplyCtx, e.pairRequestCard(pending))
				return nil
			}
		}
		if err == nil {
			rm.peersMu.Lock()
			rm.removePeerFormLocked(form.ID)
			rm.peersMu.Unlock()
			e.openPeerForm(p, msg, "request", &invite, e.i18n.T(MsgRelayPeerVerified)+"\n"+invite.Node)
			return nil
		}
	case "request":
		if form.Invite == nil {
			return errors.New(e.i18n.T(MsgRelayPeerFormExpired))
		}
		source := values["source_project"]
		scopes := []relaypeer.Scope{{Source: source, Target: values["target_project"], Operations: strings.Split(values["operations"], ",")}}
		if values["scope_mode"] == "instance" {
			if !form.Invite.Instances {
				return errors.New(e.i18n.T("relay_error_instance_authority"))
			}
			scopes[0].Source, scopes[0].Target, scopes[0].Instance = "*", "*", true
			scopes[0].Future = values["future"] == "yes"
			scopes[0].Sources, scopes[0].Targets = rm.peerProjectList(e.peerOwner(msg)), form.Invite.Projects
		}
		scopes[0].Bidirectional = values["direction"] == "both"
		if err := rm.authorizePeerScopes(e.peerOwner(msg), scopes, true); err != nil {
			return err
		}
		if !relaypeer.ValidAlias(values["alias"]) {
			return errors.New(e.i18n.T(MsgRelayPeerInvalidAlias))
		}
		var code string
		code, err = rm.peers.Claim(e.ctx, *form.Invite, scopes)
		if err == nil {
			form.Scopes, form.Values = scopes, values
			form.Expires = rm.peers.PairDeadline(form.Invite.ID)
			rm.peersMu.Lock()
			err = rm.rememberPairRequestLocked(form, values["alias"])
			if err == nil {
				rm.removePeerFormLocked(form.ID)
			}
			rm.peersMu.Unlock()
			if err != nil {
				return err
			}
			rm.peersMu.Lock()
			saved := rm.pairRequests[form.Invite.ID]
			rm.peersMu.Unlock()
			card := e.pairRequestCard(saved)
			card.Elements = append([]CardElement{CardMarkdown{Content: code}}, card.Elements...)
			e.replyWithCard(p, msg.ReplyCtx, card)
			return nil
		}
	case "approval":
		decision := normalizePairDecision(values["decision"])
		if decision == "" {
			return errors.New(e.i18n.T(MsgRelayPeerDecision))
		}
		err = rm.peers.Approve(values["request_id"], values["alias"], decision == "approve", func(owner relaypeer.Owner, scopes []relaypeer.Scope) error {
			if owner != e.peerOwner(msg) {
				return errors.New(e.i18n.T(MsgRelayPeerOwner))
			}
			return rm.authorizePeerTargets(msg.Platform, msg.UserID, scopes)
		})
	case "listen":
		mode := values["mode"]
		if mode != "cloudstudio" && mode != "proxy" && mode != "certificate" {
			return errors.New(e.i18n.T(MsgRelayPeerMode))
		}
		e.openPeerForm(p, msg, "listen_"+mode, nil, "")
		return nil
	case "listen_cloudstudio", "listen_proxy", "listen_certificate", "listen_invite":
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
		if form.Kind != "listen_invite" {
			mode = strings.TrimPrefix(form.Kind, "listen_")
		}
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
		if preset := values["preset"]; preset != "" && preset != "legacy" {
			if preset == "blocked" {
				scopes[0].Deny = true
				scopes[0].Operations = []string{"submit", "input", "read"}
			} else {
				scopes[0].Preset = preset
			}
		}
		if values["operations"] == "revoke" {
			values["action"] = "remove"
			scopes[0].Operations = []string{"submit", "query", "stop", "input", "artifact", "read"}
		}
		if values["action"] == "remove" {
			err = rm.peers.EditGrants(peer.Node, scopes, true, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(e.peerOwner(msg), scopes, false) })
		} else {
			err = rm.peers.EditGrants(peer.Node, scopes, false, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(e.peerOwner(msg), scopes, false) })
		}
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
	rm.removePeerFormLocked(form.ID)
	rm.peersMu.Unlock()
	card := e.relayHomeCard(e.peerOwner(msg))
	if form.Kind == "listen_invite" || form.Kind == "invite_name" {
		// The listener is already committed. A file delivery failure must leave a
		// usable menu so the user can retry invitation generation, not setup.
		text := e.i18n.T(MsgRelayPeerInviteSent)
		if form.Kind == "listen_invite" {
			if err := e.sendPeerInvite(p, msg); err != nil {
				text = e.i18n.Tf(MsgError, err)
			}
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
	if e == nil {
		return &relayProjectError{Project: project, Kind: "missing"}
	}
	if e.platformForName(platform) == nil {
		return &relayProjectError{Project: project, Kind: "platform"}
	}
	if user == "" || !e.isAdmin(user) {
		return &relayProjectError{Project: project, Kind: "administrator"}
	}
	if e.relayCommandDisabled("bind", user) {
		return &relayProjectError{Project: project, Kind: "bind"}
	}
	if e.relayCommandDisabled("relay", user) {
		return &relayProjectError{Project: project, Kind: "relay"}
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
	rm.deliverDurablePairNotice(invite)
}

func (rm *RelayManager) deliverPairNotice(invite relaypeer.Invitation) bool {
	rm.mu.RLock()
	e := rm.engines[invite.Owner.Project]
	rm.mu.RUnlock()
	if e == nil {
		return false
	}
	p := e.platformForName(invite.Owner.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return false
	}
	rctx, err := rc.ReconstructReplyCtx(invite.Owner.Session)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	card := e.pairApprovalCard(invite)
	if sender, ok := p.(CardSender); ok {
		err = sender.SendCard(ctx, rctx, card)
	} else {
		err = p.Send(ctx, rctx, card.RenderText())
	}
	if err != nil {
		slog.Warn("relay: pairing notification failed; request remains in instance menu", "request", invite.ID, "error", err)
	}
	return err == nil
}
