package core

import (
	"crypto/rand"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

// Buttons are single-use, short-lived, and tied to the actual operator and
// conversation. Their opaque values never carry a chat key or provider name.
type protectionAction struct {
	session, user, verb string
	manager             string
	revision            uint64
	expires             time.Time
}

type protectionPanel struct {
	e             *Engine
	session, user string
	inPlace, on   bool
	forms         bool
	feedback      string
	tools         credentialguard.ToolReport
	revision      uint64
}

// IsProtectionCommand recognizes the same aliases and quoting as slash input.
func IsProtectionCommand(text string) bool {
	parts := splitCommandArgs(text)
	if len(parts) == 0 {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(strings.ToLower(parts[0]), "/"), "@")
	return matchPrefix(name, builtinCommands) == "protect"
}

// Opening a new panel also retires old confirmation and install offers.
// Different controls on the same panel remain usable until one is chosen.
func (p protectionPanel) discardPrevious() {
	e := p.e
	e.protectionCardsMu.Lock()
	defer e.protectionCardsMu.Unlock()
	for id, a := range e.protectionCards {
		if a.session == p.session && a.user == p.user {
			delete(e.protectionCards, id)
		}
	}
}

func (p protectionPanel) token(verb, manager string) string {
	e := p.e
	e.protectionCardsMu.Lock()
	defer e.protectionCardsMu.Unlock()
	if e.protectionCards == nil {
		e.protectionCards = make(map[string]protectionAction)
	}
	now := time.Now()
	for k, a := range e.protectionCards {
		if now.After(a.expires) || a.session == p.session && a.user == p.user && a.verb == verb || len(e.protectionCards) >= 256 {
			delete(e.protectionCards, k)
		}
	}
	id := rand.Text()
	e.protectionCards[id] = protectionAction{
		session: p.session, user: p.user, verb: verb, manager: manager,
		revision: p.revision, expires: now.Add(10 * time.Minute),
	}
	return id
}

func (p protectionPanel) consume(token, verb string) (string, bool) {
	e := p.e
	e.protectionCardsMu.Lock()
	defer e.protectionCardsMu.Unlock()
	a, ok := e.protectionCards[token]
	// Install and cancel are mutually exclusive choices on one offer.
	if verb == "cancel" {
		verb = "install"
	}
	if !ok || a.user != p.user || a.session != p.session || a.verb != verb || a.revision != p.revision || time.Now().After(a.expires) {
		return "", false
	}
	delete(e.protectionCards, token)
	return a.manager, true
}

func (e *Engine) cmdProtect(platform Platform, msg *Message, args []string) {
	_, inPlace := platform.(AuthenticatedCardNavigable)
	forms, ok := platform.(CardFormSender)
	card, install := e.protectionPanelFor(args, msg.SessionKey, msg.UserID, inPlace && supportsCards(platform), false, ok && forms.SupportsCardForms(), msg.Form)
	rc := msg.ReplyCtx
	e.replyWithCard(platform, rc, card)
	if install != nil {
		go func() {
			e.replyWithCard(platform, rc, install())
		}()
	}
}

// Authenticated navigation handlers run off the platform callback thread.
// The platform updates the original card on completion, even for slow installs.
func (e *Engine) protectionCard(args []string, session, user string, forms bool) *Card {
	card, install := e.protectionPanelFor(args, session, user, true, true, forms, nil)
	if install != nil {
		return install()
	}
	return card
}

func (e *Engine) protectionPanelFor(args []string, session, user string, inPlace, callback, forms bool, submission *CardFormSubmission) (*Card, func() *Card) {
	title := e.i18n.T("protect_title")
	if user == "" || session == "" || !e.isAdmin(user) {
		return e.simpleCard(title, "grey", e.i18n.Tf(MsgAdminRequired, "/protect")), nil
	}
	if e.relayCommandDisabled("protect", user) {
		return e.simpleCard(title, "grey", e.i18n.Tf(MsgCommandDisabled, "/protect")), nil
	}
	p := protectionPanel{e: e, session: session, user: user, inPlace: inPlace, forms: forms}
	p.on, p.revision = e.projectState.protection()
	var verb, approvedManager string
	if submission != nil || len(args) > 0 && args[0] == "set" {
		if !p.on || callback || submission != nil && !forms {
			return p.stale(), nil
		}
		result := p.submitAccess(args, submission)
		if result == "protect_stale" {
			return p.stale(), nil
		}
		p.feedback = e.i18n.T(result)
		p.on, p.revision = e.projectState.protection()
	} else if len(args) > 0 {
		verb = strings.ToLower(args[0])
		valid := len(args) == 1 && !callback && (verb == "on" || verb == "off")
		if len(args) == 2 {
			approvedManager, valid = p.consume(args[1], verb)
		}
		if !valid {
			return p.stale(), nil
		}
	}
	// Persist the request before any installation. Declining, timing out or
	// restarting must never send a queued turn to an unprotected account.
	if verb == "on" && !p.on || verb == "confirm" && p.on {
		if err := e.changeProtection(!p.on, p.revision); err != nil {
			return e.simpleCard(title, "red", e.i18n.T("protect_save")), nil
		}
		p.on, p.revision = !p.on, p.revision+1
	}
	status := e.checkProtection(session, func(r credentialguard.ToolReport) { p.tools = r })
	if status == MsgProtectMissing && p.on && (verb == "install" || verb == "on" && e.protectionAutoInstall.Load()) {
		return p.prepareInstall(approvedManager, verb == "on")
	}
	return p.render(status, verb), nil
}

func (p protectionPanel) stale() *Card {
	return p.e.simpleCard(p.e.i18n.T("protect_title"), "orange", p.e.i18n.T("protect_stale"))
}

func (p protectionPanel) prefix() string {
	if p.inPlace {
		return "act:/protect "
	}
	return "cmd:/protect "
}

func (p protectionPanel) render(status MsgKey, verb string) *Card {
	p.discardPrevious()
	e := p.e
	prefix := p.prefix()
	color := "orange"
	switch status {
	case "protect_on":
		color = "green"
	case "protect_off":
		color = "grey"
	}
	b := NewCard().Title(e.i18n.T("protect_title")+" · "+e.name, color).Markdown(e.i18n.T(status))
	if p.feedback != "" {
		b.Markdown(p.feedback)
	}
	if verb == "off" && p.on {
		confirm := "confirm " + p.token("confirm", "")
		b.Markdown(e.i18n.T("protect_confirm_info")).ButtonsEqual(DangerBtn(e.i18n.T("protect_confirm"), prefix+confirm), DefaultBtn(e.i18n.T("protect_cancel"), strings.TrimSpace(prefix)))
		if !p.inPlace {
			b.Note("/protect " + confirm)
		}
		return b.Build()
	}
	if status == MsgProtectMissing && p.on {
		if verb == "cancel" {
			b.Markdown(e.i18n.T(MsgProtectInstallSkipped))
		} else if p.offerInstall(b) {
			return b.Build()
		}
	}
	b.Markdown(e.i18n.T("protect_info"))
	if !p.on {
		b.ButtonsEqual(PrimaryBtn(e.i18n.T("protect_enable"), prefix+"on "+p.token("on", "")))
	} else {
		disable := DangerBtn(e.i18n.T("protect_disable"), prefix+"off "+p.token("off", ""))
		if status == "protect_on" {
			b.ButtonsEqual(disable)
		} else {
			b.ButtonsEqual(PrimaryBtn(e.i18n.T(MsgProtectRecheck), strings.TrimSpace(prefix)), disable)
		}
	}
	if p.on {
		p.addAccessPanel(b)
	}
	return b.Note(e.i18n.T("protect_usage")).Build()
}
