package core

import (
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"time"
)

var errQuotaSettingsStale = errors.New("quota settings changed")

type ProviderQuotaSettings struct {
	Show            bool `json:"show"`
	AutoRefresh     bool `json:"auto_refresh"`
	IntervalSeconds int  `json:"interval_seconds"`
}

func defaultProviderQuotaSettings() ProviderQuotaSettings {
	return ProviderQuotaSettings{IntervalSeconds: 60}
}

func (ps *ProjectStateStore) ProviderQuotaSettings() ProviderQuotaSettings {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.ProviderQuota == nil {
		return defaultProviderQuotaSettings()
	}
	settings := *ps.state.ProviderQuota
	if settings.IntervalSeconds < 30 || settings.IntervalSeconds > 3600 {
		settings.IntervalSeconds = 60
	}
	return settings
}

func (ps *ProjectStateStore) SetProviderQuotaSettings(settings, expected ProviderQuotaSettings) error {
	if settings.IntervalSeconds < 30 || settings.IntervalSeconds > 3600 {
		return errors.New("invalid quota settings")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	current := defaultProviderQuotaSettings()
	if ps.state.ProviderQuota != nil {
		current = *ps.state.ProviderQuota
	}
	if current.IntervalSeconds < 30 || current.IntervalSeconds > 3600 {
		current.IntervalSeconds = 60
	}
	if current != expected {
		return errQuotaSettingsStale
	}
	previous := ps.state.ProviderQuota
	ps.state.ProviderQuota = &settings
	if err := ps.saveLocked(); err != nil {
		ps.state.ProviderQuota = previous
		return err
	}
	return nil
}

type quotaSettingsForm struct {
	platform, session, actor string
	expected                 ProviderQuotaSettings
	expires                  time.Time
}

func (e *Engine) quotaSettings() ProviderQuotaSettings {
	if e.projectState == nil {
		return defaultProviderQuotaSettings()
	}
	return e.projectState.ProviderQuotaSettings()
}

func quotaOn(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

func (e *Engine) quotaSettingsCard(p Platform, msg *Message, feedback string) *Card {
	settings := e.quotaSettings()
	card := NewCard().Title(e.i18n.T(MsgQuotaSettings), "blue").Markdown(e.i18n.T(MsgQuotaDescription))
	if feedback != "" {
		card.Markdown(feedback)
	}
	intervals := []CardButton{DefaultBtn("30s", "cmd:/usage quota interval 30"), DefaultBtn("60s", "cmd:/usage quota interval 60"), DefaultBtn("120s", "cmd:/usage quota interval 120"), DefaultBtn("300s", "cmd:/usage quota interval 300")}
	if forms, ok := p.(CardFormSender); ok && forms.SupportsCardForms() {
		id := rand.Text()
		e.quotaFormsMu.Lock()
		if e.quotaForms == nil {
			e.quotaForms = make(map[string]quotaSettingsForm)
		}
		for token, form := range e.quotaForms {
			if time.Now().After(form.expires) {
				delete(e.quotaForms, token)
			}
		}
		if len(e.quotaForms) >= 128 {
			e.quotaFormsMu.Unlock()
			return card.Markdown(e.i18n.T(MsgQuotaStaleForm)).Build()
		}
		e.quotaForms[id] = quotaSettingsForm{p.Name(), msg.SessionKey, msg.UserID, settings, time.Now().Add(10 * time.Minute)}
		e.quotaFormsMu.Unlock()
		options := []CardSelectOption{{Text: e.i18n.T(MsgQuotaOff), Value: "off"}, {Text: e.i18n.T(MsgQuotaOn), Value: "on"}}
		return card.Form(CardForm{ID: id, StackButtons: true, Fields: []CardFormField{
			{Name: "show", Label: e.i18n.T(MsgQuotaShow), Options: options, DefaultValue: quotaOn(settings.Show), Required: true},
			{Name: "auto", Label: e.i18n.T(MsgQuotaAuto), Options: options, DefaultValue: quotaOn(settings.AutoRefresh), Required: true},
			{Name: "interval", Label: e.i18n.T(MsgQuotaInterval), DefaultValue: strconv.Itoa(settings.IntervalSeconds), Required: true, MaxLength: 4},
		}, Submit: PrimaryBtn(e.i18n.T(MsgQuotaSave), "cmd:/usage quota save "+id),
			Cancel:       DefaultBtn(e.i18n.T(MsgQuotaCancel), "cmd:/usage quota cancel "+id),
			ExtraSubmits: []CardButton{DefaultBtn(e.i18n.T(MsgQuotaRefresh), "cmd:/usage refresh")}}).
			ButtonsCompact(intervals...).Build()
	}
	return card.Markdown(e.i18n.T(MsgQuotaShow) + ": " + e.i18n.T(map[bool]MsgKey{true: MsgQuotaOn, false: MsgQuotaOff}[settings.Show])).
		Markdown(e.i18n.T(MsgQuotaAuto) + ": " + e.i18n.T(map[bool]MsgKey{true: MsgQuotaOn, false: MsgQuotaOff}[settings.AutoRefresh])).
		Buttons(DefaultBtn(e.i18n.T(MsgQuotaShow), "cmd:/usage quota show "+quotaOn(!settings.Show))).
		Buttons(DefaultBtn(e.i18n.T(MsgQuotaAuto), "cmd:/usage quota auto "+quotaOn(!settings.AutoRefresh))).
		ButtonsCompact(intervals...).Buttons(DefaultBtn(e.i18n.T(MsgQuotaRefresh), "cmd:/usage refresh")).Note(e.i18n.T(MsgQuotaUsage)).Build()
}

func (e *Engine) handleQuotaSettings(p Platform, msg *Message, args []string) {
	if len(args) == 0 {
		e.replyWithCard(p, msg.ReplyCtx, e.quotaSettingsCard(p, msg, ""))
		return
	}
	if msg.UserID == "" || !e.isAdmin(msg.UserID) {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/usage quota"))
		return
	}
	expected := e.quotaSettings()
	settings := expected
	id := ""
	valid := true
	if len(args) == 2 && (args[0] == "save" || args[0] == "cancel") {
		id = args[1]
		e.quotaFormsMu.Lock()
		form, ok := e.quotaForms[id]
		e.quotaFormsMu.Unlock()
		if !ok || form.platform != p.Name() || form.session != msg.SessionKey || form.actor != msg.UserID || time.Now().After(form.expires) || form.expected != settings {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgQuotaStaleForm))
			return
		}
		if args[0] == "cancel" {
			e.quotaFormsMu.Lock()
			delete(e.quotaForms, id)
			e.quotaFormsMu.Unlock()
			e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgQuotaSettings), "grey").Markdown(e.i18n.T(MsgQuotaCancel)).Build())
			return
		}
		if msg.Form == nil || msg.Form.ID != id {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgQuotaStaleForm))
			return
		}
		show, auto := msg.Form.Values["show"], msg.Form.Values["auto"]
		settings.Show, settings.AutoRefresh = show == "on", auto == "on"
		if !settings.Show {
			settings.AutoRefresh = false
		}
		interval, err := strconv.Atoi(msg.Form.Values["interval"])
		settings.IntervalSeconds = interval
		valid = (show == "on" || show == "off") && (auto == "on" || auto == "off") && err == nil
	} else if len(args) == 2 {
		switch args[0] {
		case "show":
			settings.Show = args[1] == "on"
			valid = args[1] == "on" || args[1] == "off"
			if !settings.Show {
				settings.AutoRefresh = false
			}
		case "auto":
			settings.AutoRefresh = args[1] == "on"
			valid = args[1] == "on" || args[1] == "off"
		case "interval":
			value, err := strconv.Atoi(args[1])
			valid = err == nil
			settings.IntervalSeconds = value
		default:
			valid = false
		}
	} else {
		valid = false
	}
	feedback := ""
	if !valid || settings.IntervalSeconds < 30 || settings.IntervalSeconds > 3600 || settings.AutoRefresh && !settings.Show {
		feedback = e.i18n.T(MsgQuotaInvalid)
	} else if e.projectState == nil {
		feedback = e.i18n.T(MsgQuotaSaveFailed)
	} else if err := e.projectState.SetProviderQuotaSettings(settings, expected); err != nil {
		if err == errQuotaSettingsStale {
			feedback = e.i18n.T(MsgQuotaStaleForm)
		} else {
			feedback = e.i18n.T(MsgQuotaSaveFailed)
		}
	} else {
		feedback = e.i18n.T(MsgQuotaSaved)
		if id != "" {
			e.quotaFormsMu.Lock()
			delete(e.quotaForms, id)
			e.quotaFormsMu.Unlock()
		}
	}
	e.replyWithCard(p, msg.ReplyCtx, e.quotaSettingsCard(p, msg, feedback))
}

func isQuotaFormCommand(command string) bool {
	args := strings.Fields(command)
	if command == "/usage refresh" {
		return true
	}
	return len(args) == 4 && args[0] == "/usage" && args[1] == "quota" && (args[2] == "save" || args[2] == "cancel") && validQuotaFormID(args[3])
}

func validQuotaFormID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for _, char := range id {
		if !(char >= 'A' && char <= 'Z' || char >= '2' && char <= '7') {
			return false
		}
	}
	return true
}
