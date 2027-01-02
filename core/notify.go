package core

import (
	"log/slog"
	"strings"
)

func DefaultAttentionNotifyCfg() AttentionNotifyCfg {
	return AttentionNotifyCfg{
		OnTurnComplete: true,
		OnQuestion:     true,
		OnPermission:   true,
		OnError:        true,
		OnInterrupted:  true,
		MentionUser:    true,
	}
}

// effectiveAttentionNotify merges the global config with the per-bot override.
// A per-trigger selection wins when present; otherwise the legacy notify_enabled
// switch maps to all five triggers on or off. Without an override the global
// config applies unchanged.
func (e *Engine) effectiveAttentionNotify() AttentionNotifyCfg {
	e.attentionNotifyMu.RLock()
	cfg := e.attentionNotify
	e.attentionNotifyMu.RUnlock()
	if e.projectState != nil {
		if triggers, overridden := e.projectState.NotifyTriggers(); overridden {
			cfg.OnTurnComplete = triggers.TurnComplete
			cfg.OnQuestion = triggers.Question
			cfg.OnPermission = triggers.Permission
			cfg.OnError = triggers.Error
			cfg.OnInterrupted = triggers.Interrupted
			cfg.Enabled = triggers.any()
		} else if enabled, overridden := e.projectState.NotifyEnabled(); overridden {
			all := NotifyTriggers{}.all(enabled)
			cfg.OnTurnComplete = all.TurnComplete
			cfg.OnQuestion = all.Question
			cfg.OnPermission = all.Permission
			cfg.OnError = all.Error
			cfg.OnInterrupted = all.Interrupted
			cfg.Enabled = enabled
		}
	}
	return cfg
}

const (
	notifyTriggerTurnComplete = "turn_complete"
	notifyTriggerQuestion     = "question"
	notifyTriggerPermission   = "permission"
	notifyTriggerError        = "error"
	notifyTriggerInterrupted  = "interrupted"
)

func parseNotifyTriggers(value string) (NotifyTriggers, bool) {
	var triggers NotifyTriggers
	for _, raw := range strings.Split(value, ",") {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "":
		case notifyTriggerTurnComplete:
			triggers.TurnComplete = true
		case notifyTriggerQuestion:
			triggers.Question = true
		case notifyTriggerPermission:
			triggers.Permission = true
		case notifyTriggerError:
			triggers.Error = true
		case notifyTriggerInterrupted:
			triggers.Interrupted = true
		default:
			return NotifyTriggers{}, false
		}
	}
	return triggers, true
}

func (e *Engine) notifyTriggerOptions() []CardSelectOption {
	return []CardSelectOption{
		{Text: e.i18n.T(MsgNotifyTriggerTurnComplete), Value: notifyTriggerTurnComplete},
		{Text: e.i18n.T(MsgNotifyTriggerQuestion), Value: notifyTriggerQuestion},
		{Text: e.i18n.T(MsgNotifyTriggerPermission), Value: notifyTriggerPermission},
		{Text: e.i18n.T(MsgNotifyTriggerError), Value: notifyTriggerError},
		{Text: e.i18n.T(MsgNotifyTriggerInterrupted), Value: notifyTriggerInterrupted},
	}
}

func notifyTriggerValues(cfg AttentionNotifyCfg) []string {
	var values []string
	if cfg.OnTurnComplete {
		values = append(values, notifyTriggerTurnComplete)
	}
	if cfg.OnQuestion {
		values = append(values, notifyTriggerQuestion)
	}
	if cfg.OnPermission {
		values = append(values, notifyTriggerPermission)
	}
	if cfg.OnError {
		values = append(values, notifyTriggerError)
	}
	if cfg.OnInterrupted {
		values = append(values, notifyTriggerInterrupted)
	}
	return values
}

func (e *Engine) cmdNotify(p Platform, msg *Message, args []string) {
	_, inPlace := p.(AuthenticatedCardNavigable)
	formCapable := false
	if forms, ok := p.(CardFormSender); ok && forms.SupportsCardForms() {
		formCapable = true
	}
	e.replyWithCard(p, msg.ReplyCtx, e.notifyCommandCardWithForms(args, msg.UserID, inPlace, formCapable, msg.Form))
}

func (e *Engine) notifyCommandCard(args []string, userID string, inPlace bool) *Card {
	return e.notifyCommandCardWithForms(args, userID, inPlace, false, nil)
}

func (e *Engine) notifyCommandCardWithForms(args []string, userID string, inPlace, formCapable bool, form *CardFormSubmission) *Card {
	e.userRolesMu.RLock()
	disabled := e.disabledCmds["notify"]
	roles := e.userRoles
	e.userRolesMu.RUnlock()
	if roles != nil {
		if role := roles.ResolveRole(userID); role != nil {
			disabled = role.DisabledCmds["notify"]
		}
	}
	if disabled {
		return e.simpleCard(e.i18n.T(MsgNotifyTitle), "grey", e.i18n.Tf(MsgCommandDisabled, "/notify"))
	}
	feedback := ""
	action := ""
	if len(args) > 1 {
		feedback = e.i18n.T(MsgNotifyUsage)
	} else if len(args) == 1 {
		action = strings.ToLower(args[0])
	}
	switch action {
	case "", "close":
		// View only; close cancels the form without writing anything.
	case "on", "off", "all", "none", "save":
		if userID == "" || !e.isAdmin(userID) {
			feedback = e.i18n.Tf(MsgAdminRequired, "/notify")
			break
		}
		switch action {
		case "on", "off":
			feedback = e.saveNotifyLegacy(strings.EqualFold(action, "on"), userID)
		case "all", "none":
			feedback = e.saveNotifyTriggers(NotifyTriggers{}.all(action == "all"), userID)
		case "save":
			if form == nil {
				feedback = e.i18n.T(MsgNotifyUsage)
				break
			}
			triggers, ok := parseNotifyTriggers(form.Values["triggers"])
			if !ok {
				feedback = e.i18n.T(MsgNativeFormInvalid)
				break
			}
			feedback = e.saveNotifyTriggers(triggers, userID)
		}
	default:
		feedback = e.i18n.T(MsgNotifyUsage)
	}
	return e.renderNotifyCardWithForms(inPlace, formCapable, feedback)
}

func (e *Engine) saveNotifyLegacy(enabled bool, userID string) string {
	if e.projectState == nil {
		slog.Error("notify: project state is unavailable", "project", e.name)
		return e.i18n.T(MsgNotifySaveFailed)
	}
	if err := e.projectState.SetNotifyEnabled(enabled); err != nil {
		slog.Error("notify: failed to save override", "project", e.name, "error", err)
		return e.i18n.T(MsgNotifySaveFailed)
	}
	slog.Info("notify: updated bot override", "project", e.name, "user_id", userID, "enabled", enabled)
	return e.i18n.T(MsgNotifySaved)
}

func (e *Engine) saveNotifyTriggers(triggers NotifyTriggers, userID string) string {
	if e.projectState == nil {
		slog.Error("notify: project state is unavailable", "project", e.name)
		return e.i18n.T(MsgNotifySaveFailed)
	}
	if err := e.projectState.SetNotifyTriggers(triggers); err != nil {
		slog.Error("notify: failed to save triggers", "project", e.name, "error", err)
		return e.i18n.T(MsgNotifySaveFailed)
	}
	slog.Info("notify: updated bot triggers",
		"project", e.name, "user_id", userID,
		"turn_complete", triggers.TurnComplete, "question", triggers.Question,
		"permission", triggers.Permission, "error", triggers.Error,
		"interrupted", triggers.Interrupted)
	return e.i18n.T(MsgNotifySaved)
}

func (e *Engine) renderNotifyCard(inPlace bool, feedback string) *Card {
	return e.renderNotifyCardWithForms(inPlace, false, feedback)
}

func (e *Engine) notifyTriggerStatusMarkdown(cfg AttentionNotifyCfg) string {
	items := []struct {
		label   MsgKey
		enabled bool
	}{
		{MsgNotifyTriggerTurnComplete, cfg.OnTurnComplete},
		{MsgNotifyTriggerQuestion, cfg.OnQuestion},
		{MsgNotifyTriggerPermission, cfg.OnPermission},
		{MsgNotifyTriggerError, cfg.OnError},
		{MsgNotifyTriggerInterrupted, cfg.OnInterrupted},
	}
	var sb strings.Builder
	for i, item := range items {
		if i > 0 {
			sb.WriteString("\n")
		}
		state := e.i18n.T(MsgNotifyStateOff)
		if item.enabled {
			state = e.i18n.T(MsgNotifyStateOn)
		}
		sb.WriteString(e.i18n.Tf(MsgNotifyStateLine, e.i18n.T(item.label), state))
	}
	return sb.String()
}

func (e *Engine) renderNotifyCardWithForms(inPlace, formCapable bool, feedback string) *Card {
	cfg := e.effectiveAttentionNotify()
	status, color := MsgNotifyOff, "grey"
	if cfg.Enabled {
		status, color = MsgNotifyOn, "green"
	}
	cb := NewCard().Title(e.i18n.T(MsgNotifyTitle), color).
		Markdown(e.i18n.Tf(MsgNotifyStatus, e.name, e.i18n.T(status))).
		Markdown(e.notifyTriggerStatusMarkdown(cfg))
	if feedback != "" {
		cb.Markdown(feedback)
	}
	if formCapable {
		cb.Form(CardForm{
			ID: "notify",
			Fields: []CardFormField{{
				Name:         "triggers",
				Label:        e.i18n.T(MsgNotifyTriggersLabel),
				Placeholder:  e.i18n.T(MsgNotifyTriggersPlaceholder),
				DefaultValue: strings.Join(notifyTriggerValues(cfg), ","),
				Options:      e.notifyTriggerOptions(),
				Multi:        true,
			}},
			Submit: PrimaryBtn(e.i18n.T(MsgNotifySave), "cmd:/notify save"),
			ExtraSubmits: []CardButton{
				DefaultBtn(e.i18n.T(MsgNotifyAllOn), "cmd:/notify all"),
				DefaultBtn(e.i18n.T(MsgNotifyAllOff), "cmd:/notify none"),
			},
			Cancel:       DefaultBtn(e.i18n.T(MsgNotifyClose), "cmd:/notify close"),
			StackButtons: true,
		})
		return cb.Note(e.i18n.T(MsgNotifyMentionHint)).Note(e.i18n.T(MsgNotifyUsage)).Build()
	}
	prefix := "cmd:"
	if inPlace {
		prefix = "act:"
	}
	on, off := DefaultBtn(e.i18n.T(MsgNotifyOn), prefix+"/notify on"), DefaultBtn(e.i18n.T(MsgNotifyOff), prefix+"/notify off")
	if cfg.Enabled {
		on.Type = "primary"
	} else {
		off.Type = "primary"
	}
	return cb.ButtonsEqual(on, off).Note(e.i18n.T(MsgNotifyUsage)).Build()
}

func (e *Engine) handleAuthenticatedCardNav(action, sessionKey, userID string) *Card {
	return e.handleAuthenticatedCardNavWithForms(action, sessionKey, userID, false)
}

func (e *Engine) handleAuthenticatedCardNavWithForms(action, sessionKey, userID string, formCapable bool) *Card {
	prefix, body, ok := strings.Cut(action, ":")
	if !ok {
		return nil
	}
	parts := strings.Fields(body)
	if action == "act:/stop" {
		if userID == "" || e.relayCommandDisabled("stop", userID) {
			return nil
		}
		e.pauseQueueForStop(sessionKey, userID)
	}
	if len(parts) > 0 && (parts[0] == "/speed" || parts[0] == "/lang") {
		if userID == "" || (prefix != "act" && prefix != "nav") {
			return nil
		}
		e.userRolesMu.RLock()
		command := strings.TrimPrefix(parts[0], "/")
		disabled, roles := e.disabledCmds[command], e.userRoles
		e.userRolesMu.RUnlock()
		if roles != nil {
			if role := roles.ResolveRole(userID); role != nil {
				disabled = role.DisabledCmds[command]
			}
		}
		if command == "lang" {
			if disabled {
				return e.simpleCard(e.i18n.T(MsgCardTitleLanguage), "grey", e.i18n.Tf(MsgCommandDisabled, "/lang"))
			}
			if prefix == "act" {
				return e.languageCardAction(strings.Join(parts[1:], " "))
			}
			return e.renderLangCard()
		}
		if disabled {
			return e.simpleCard(e.i18n.T(MsgCardTitleSpeed), "grey", e.i18n.Tf(MsgCommandDisabled, "/speed"))
		}
		args := ""
		if prefix == "act" {
			args = strings.Join(parts[1:], " ")
		}
		return e.handleSpeedCard(args, sessionKey, true)
	}
	if len(parts) > 0 && parts[0] == "/protect" {
		if prefix == "nav" {
			return e.protectionCard(nil, sessionKey, userID, formCapable)
		}
		if prefix == "act" {
			return e.protectionCard(parts[1:], sessionKey, userID, formCapable)
		}
		return nil
	}
	if len(parts) > 0 && parts[0] == "/display" {
		switch prefix {
		case "act":
			return e.displayCommandCard(parts[1:], userID, true)
		case "nav":
			return e.displayCommandCard(nil, userID, true)
		default:
			return nil
		}
	}
	if len(parts) > 0 && parts[0] == "/relay" {
		switch prefix {
		case "act":
			return e.relayCommandCard(parts[1:], userID, true)
		case "nav":
			return e.relayCommandCard(nil, userID, true)
		default:
			return nil
		}
	}
	if len(parts) > 0 && parts[0] == "/dir" && isDirListCardArgs(parts[1:]) {
		return e.handleDirListCardAction(prefix, parts[1:], sessionKey, userID)
	}
	if len(parts) > 0 && parts[0] == "/autoretry" {
		switch prefix {
		case "act":
			return e.autoRetryCommandCard(parts[1:], sessionKey, userID, true)
		case "nav":
			return e.autoRetryCommandCard(nil, sessionKey, userID, true)
		default:
			return nil
		}
	}
	if len(parts) == 0 || parts[0] != "/notify" {
		return e.handleCardNav(action, sessionKey)
	}
	switch prefix {
	case "act":
		return e.notifyCommandCardWithForms(parts[1:], userID, true, formCapable, nil)
	case "nav":
		return e.notifyCommandCardWithForms(nil, userID, true, formCapable, nil)
	default:
		return nil
	}
}
