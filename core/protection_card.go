package core

import (
	"crypto/rand"
	"strings"
	"time"
)

// Buttons are single-use, short-lived, and tied to the actual operator and
// conversation. Their opaque values never carry a chat key or provider name.
type protectionAction struct {
	session, user, verb string
	revision            uint64
	expires             time.Time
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

func (e *Engine) protectionAction(session, user, verb string, revision uint64) string {
	e.protectionCardsMu.Lock()
	defer e.protectionCardsMu.Unlock()
	if e.protectionCards == nil {
		e.protectionCards = make(map[string]protectionAction)
	}
	now := time.Now()
	for k, a := range e.protectionCards {
		if now.After(a.expires) || a.session == session && a.user == user || len(e.protectionCards) >= 256 {
			delete(e.protectionCards, k)
		}
	}
	id := rand.Text()
	e.protectionCards[id] = protectionAction{session, user, verb, revision, now.Add(10 * time.Minute)}
	return verb + " " + id
}

func (e *Engine) consumeProtectionAction(token, session, user, verb string, revision uint64) bool {
	e.protectionCardsMu.Lock()
	defer e.protectionCardsMu.Unlock()
	a, ok := e.protectionCards[token]
	if !ok || a.user != user || a.session != session || a.verb != verb || a.revision != revision || time.Now().After(a.expires) {
		return false
	}
	delete(e.protectionCards, token)
	return true
}

func (e *Engine) cmdProtect(p Platform, msg *Message, args []string) {
	_, inPlace := p.(AuthenticatedCardNavigable)
	e.replyWithCard(p, msg.ReplyCtx, e.protectionCard(args, msg.SessionKey, msg.UserID, inPlace && supportsCards(p), false))
}

func (e *Engine) protectionCard(args []string, session, user string, inPlace, callback bool) *Card {
	title := e.i18n.T("protect_title")
	if user == "" || session == "" || !e.isAdmin(user) {
		return e.simpleCard(title, "grey", e.i18n.Tf(MsgAdminRequired, "/protect"))
	}
	if e.relayCommandDisabled("protect", user) {
		return e.simpleCard(title, "grey", e.i18n.Tf(MsgCommandDisabled, "/protect"))
	}
	on, rev := e.projectState.protection()
	verb := ""
	if len(args) > 0 {
		verb = strings.ToLower(args[0])
		valid := len(args) == 1 && !callback && (verb == "on" || verb == "off")
		if len(args) == 2 {
			valid = e.consumeProtectionAction(args[1], session, user, verb, rev)
		}
		if !valid {
			return e.simpleCard(title, "orange", e.i18n.T("protect_stale"))
		}
	}
	if verb == "on" && !on || verb == "confirm" && on {
		if err := e.changeProtection(!on, rev); err != nil {
			return e.simpleCard(title, "red", e.i18n.T("protect_save"))
		}
		on, rev = e.projectState.protection()
	}
	prefix := "cmd:/protect "
	if inPlace {
		prefix = "act:/protect "
	}
	status := e.protectionStatus(session)
	color := "orange"
	switch status {
	case "protect_on":
		color = "green"
	case "protect_off":
		color = "grey"
	}
	b := NewCard().Title(title+" · "+e.name, color).Markdown(e.i18n.T(status))
	if verb == "off" && on {
		confirm := e.protectionAction(session, user, "confirm", rev)
		b.Markdown(e.i18n.T("protect_confirm_info")).ButtonsEqual(DangerBtn(e.i18n.T("protect_confirm"), prefix+confirm), DefaultBtn(e.i18n.T("protect_cancel"), strings.TrimSpace(prefix)))
		if !inPlace {
			b.Note("/protect " + confirm)
		}
		return b.Build()
	}
	b.Markdown(e.i18n.T("protect_info"))
	if !on {
		b.ButtonsEqual(PrimaryBtn(e.i18n.T("protect_enable"), prefix+e.protectionAction(session, user, "on", rev)))
	} else {
		b.ButtonsEqual(DangerBtn(e.i18n.T("protect_disable"), prefix+e.protectionAction(session, user, "off", rev)))
	}
	return b.Note(e.i18n.T("protect_usage")).Build()
}
