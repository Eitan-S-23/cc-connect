package core

import (
	"crypto/rand"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const providerFormTTL = 30 * time.Minute

type providerFormState struct {
	id      string
	expires time.Time
}

func isProviderNewCommand(content string) bool {
	args := strings.Fields(content)
	return len(args) >= 2 && strings.HasPrefix(args[0], "/") &&
		matchPrefix(strings.ToLower(strings.TrimPrefix(args[0], "/")), builtinCommands) == "provider" &&
		matchSubCommand(strings.ToLower(args[1]), providerSubcommands) == "new"
}

func (e *Engine) cmdProviderNew(p Platform, msg *Message, args []string) {
	if msg.UserID == "" {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/provider"))
		return
	}
	if _, ok := e.agent.(ProviderSwitcher); !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderNotSupported))
		return
	}
	if forms, ok := p.(CardFormSender); !ok || !forms.SupportsCardForms() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderFormUnsupported)+"\n\n"+e.i18n.T(MsgProviderAddUsage))
		return
	}
	scope := providerImportScope{platform: msg.Platform, session: msg.SessionKey, user: msg.UserID}
	if len(args) == 0 {
		e.providerTransferMu.Lock()
		if e.providerForms == nil {
			e.providerForms = make(map[providerImportScope]providerFormState)
		}
		for key, state := range e.providerForms {
			if time.Now().After(state.expires) {
				delete(e.providerForms, key)
			}
		}
		state := providerFormState{id: rand.Text(), expires: time.Now().Add(providerFormTTL)}
		e.providerForms[scope] = state
		e.providerTransferMu.Unlock()
		e.replyWithCard(p, msg.ReplyCtx, e.renderProviderNewForm(state.id))
		return
	}
	if args[0] == "submit" && msg.Form != nil {
		switch choice := msg.Form.Values["sync"]; choice {
		case "", "local":
		case "all", "instance", "pick":
			e.openPush(p, msg, scope, "create", choice)
			return
		default:
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNativeFormInvalid))
			return
		}
	}
	feedback := e.submitProviderForm(scope, msg.Form, args[0])
	if feedback != "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(feedback))
		return
	}
	card := e.providerFormMenu(msg.SessionKey)
	if args[0] == "submit" {
		card.Elements = append([]CardElement{CardMarkdown{Content: e.i18n.T(MsgProviderFormSaved)}}, card.Elements...)
	}
	e.replyWithCard(p, msg.ReplyCtx, card)
}

// Serialize with import/force-sync. Persist before making the provider visible,
// and consume the form only on success so validation/disk failures are retryable.
func (e *Engine) submitProviderForm(scope providerImportScope, form *CardFormSubmission, action string) MsgKey {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	state, ok := e.providerForms[scope]
	if !ok || form == nil || form.ID == "" || form.ID != state.id || time.Now().After(state.expires) {
		return MsgProviderFormExpired
	}
	if action == "cancel" {
		delete(e.providerForms, scope)
		return ""
	}
	if action != "submit" {
		return MsgProviderFormExpired
	}
	prov, validation := validateProviderForm(form.Values)
	if validation != "" {
		return validation
	}
	switcher := e.agent.(ProviderSwitcher)
	for _, existing := range switcher.ListProviders() {
		if strings.EqualFold(existing.Name, prov.Name) {
			return MsgProviderFormDuplicate
		}
	}
	if e.providerAddSaveFunc == nil {
		return MsgProviderFormSaveFailed
	}
	if err := e.providerAddSaveFunc(prov); err != nil {
		// Config/parser errors can contain credentials from other providers too.
		slog.Error("provider form: failed to persist configuration", "project", e.name)
		return MsgProviderFormSaveFailed
	}
	providers := append(append([]ProviderConfig(nil), switcher.ListProviders()...), prov)
	e.publishImportedProviders(providers)
	delete(e.providerForms, scope)
	return ""
}

func validateProviderForm(values map[string]string) (ProviderConfig, MsgKey) {
	prov := ProviderConfig{
		Name:    strings.TrimSpace(values["name"]),
		BaseURL: strings.TrimSpace(values["base_url"]),
		APIKey:  strings.TrimSpace(values["api_key"]),
		Model:   strings.TrimSpace(values["model"]),
	}
	if prov.Name == "" || len([]rune(prov.Name)) > 64 || strings.EqualFold(prov.Name, "clear") {
		return prov, MsgProviderFormNameInvalid
	}
	for _, r := range prov.Name {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("-_.", r) {
			return prov, MsgProviderFormNameInvalid
		}
	}
	if prov.APIKey == "" || len(prov.APIKey) > 1000 || strings.ContainsFunc(prov.APIKey, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return prov, MsgProviderFormKeyInvalid
	}
	parsed, err := url.Parse(prov.BaseURL)
	if err != nil || len(prov.BaseURL) > 1000 || parsed == nil ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		strings.ContainsFunc(prov.BaseURL, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return prov, MsgProviderFormURLInvalid
	}
	if len(prov.Model) > 200 || strings.ContainsFunc(prov.Model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return prov, MsgProviderFormModelInvalid
	}
	return prov, ""
}

func (e *Engine) providerFormMenu(sessionKey string) *Card {
	agent, _, _, err := e.agentPreferenceCardContext(sessionKey)
	if err != nil {
		agent = e.agent
	}
	return e.renderProviderCard(agent)
}

func (e *Engine) renderProviderNewForm(id string) *Card {
	form := CardForm{
		ID: id,
		Fields: []CardFormField{
			{Name: "name", Label: e.i18n.T(MsgProviderFormName), Placeholder: "my-api", Required: true, MaxLength: 64},
			{Name: "base_url", Label: e.i18n.T(MsgProviderFormURL), Placeholder: "https://api.example.com/v1", Required: true, MaxLength: 1000},
			{Name: "api_key", Label: e.i18n.T(MsgProviderFormKey), Placeholder: "sk-…", Required: true, Secret: true, MaxLength: 1000},
			{Name: "model", Label: e.i18n.T(MsgProviderFormModel), Placeholder: e.i18n.T(MsgProviderFormModelHint), MaxLength: 200},
		},
		Submit: PrimaryBtn(e.i18n.T(MsgProviderFormSave), "cmd:/provider new submit"),
		Cancel: DefaultBtn(e.i18n.T(MsgProviderFormCancel), "cmd:/provider new cancel"),
	}
	if e.providerManageCallbacksSnapshot() != nil {
		form.Fields = append(form.Fields, CardFormField{Name: "sync", Label: e.i18n.T("provider_sync_scope"), DefaultValue: "local", Options: []CardSelectOption{
			{Text: e.i18n.T("provider_sync_local"), Value: "local"},
			{Text: e.i18n.T("provider_push_instance"), Value: "instance"},
			{Text: e.i18n.T("provider_push_all"), Value: "all"},
			{Text: e.i18n.T("provider_push_pick"), Value: "pick"},
		}})
	}
	return NewCard().Title(e.i18n.T(MsgProviderFormTitle), "indigo").Markdown(e.i18n.T(MsgProviderFormHint)).Form(form).Build()
}
