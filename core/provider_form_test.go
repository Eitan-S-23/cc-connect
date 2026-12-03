package core

import (
	"bytes"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type providerFormPlatform struct{ *providerMenuPlatform }

func (*providerFormPlatform) SupportsCardForms() bool { return true }

func providerFormEngine(t *testing.T) (*Engine, *stubProviderAgent, *providerFormPlatform) {
	e, a, menu := providerMenuEngine(t)
	p := &providerFormPlatform{providerMenuPlatform: menu}
	e.platforms = []Platform{p}
	return e, a, p
}

func providerFormFromCard(t *testing.T, card *Card) CardForm {
	t.Helper()
	for _, elem := range card.Elements {
		if form, ok := elem.(CardForm); ok {
			return form
		}
	}
	t.Fatal("New did not deliver an input form")
	return CardForm{}
}

func openProviderForm(t *testing.T, e *Engine, p *providerFormPlatform) CardForm {
	t.Helper()
	e.ReceiveMessage(p, transferMessage("owner", "/provider new", nil))
	return providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
}

func providerFormMessage(form CardForm, action string, values map[string]string) *Message {
	msg := transferMessage("owner", "/provider new "+action, nil)
	msg.Form = &CardFormSubmission{ID: form.ID, Values: values}
	return msg
}

func validProviderFormValues() map[string]string {
	return map[string]string{"name": "my-api", "base_url": "https://api.example.com/v1", "api_key": "fixture-private-key", "model": "model-1"}
}

func TestProviderNewFormValidation(t *testing.T) {
	for _, tc := range []struct {
		field, value string
		want         MsgKey
	}{
		{"name", "", MsgProviderFormNameInvalid}, {"name", "two words", MsgProviderFormNameInvalid},
		{"name", "clear", MsgProviderFormNameInvalid}, {"name", "bad/name", MsgProviderFormNameInvalid},
		{"name", strings.Repeat("a", 65), MsgProviderFormNameInvalid},
		{"api_key", "", MsgProviderFormKeyInvalid}, {"api_key", strings.Repeat("k", 1001), MsgProviderFormKeyInvalid}, {"api_key", "key\nwith-newline", MsgProviderFormKeyInvalid},
		{"base_url", "", MsgProviderFormURLInvalid}, {"base_url", "api.example.com/v1", MsgProviderFormURLInvalid},
		{"base_url", "file:///tmp/key", MsgProviderFormURLInvalid}, {"base_url", "https://user:pass@api.example.com", MsgProviderFormURLInvalid},
		{"base_url", "https://api.example.com/?key=secret", MsgProviderFormURLInvalid}, {"base_url", "https://api.example.com/#fragment", MsgProviderFormURLInvalid},
		{"base_url", "https://api.example.com:bad/v1", MsgProviderFormURLInvalid},
		{"model", "two models", MsgProviderFormModelInvalid}, {"model", "a\nb", MsgProviderFormModelInvalid},
	} {
		t.Run(tc.field+"/"+tc.value, func(t *testing.T) {
			values := validProviderFormValues()
			values[tc.field] = tc.value
			if _, got := validateProviderForm(values); got != tc.want {
				t.Fatalf("validation = %q, want %q", got, tc.want)
			}
		})
	}
	values := validProviderFormValues()
	for k, v := range values {
		values[k] = " \t" + v + "\r\n"
	}
	values["name"] = " 中文服务商_1 "
	values["model"] = " "
	prov, key := validateProviderForm(values)
	if key != "" || prov.Name != "中文服务商_1" || prov.APIKey != "fixture-private-key" || prov.Model != "" || prov.BaseURL != "https://api.example.com/v1" {
		t.Fatal("valid field boundaries or optional model were not normalized")
	}
}

func TestProviderFormPersistenceFailureDoesNotPublishOrLeak(t *testing.T) {
	e, a, p := providerFormEngine(t)
	form := openProviderForm(t, e, p)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	calls := 0
	e.SetProviderAddSaveFunc(func(prov ProviderConfig) error {
		calls++
		if len(a.providers) != 1 {
			t.Error("provider published before persistence")
		}
		return errors.New("disk failure fixture-private-key")
	})
	e.ReceiveMessage(p, providerFormMessage(form, "submit", validProviderFormValues()))
	if len(a.providers) != 1 || calls != 1 || !strings.Contains(strings.Join(p.getSent(), "\n"), "Nothing was added") {
		t.Fatal("persistence failure was not reported atomically")
	}
	if strings.Contains(logs.String()+strings.Join(p.getSent(), "\n"), "fixture-private-key") {
		t.Fatal("credentials leaked into logs or feedback")
	}
	e.SetProviderAddSaveFunc(func(ProviderConfig) error { calls++; return nil })
	e.ReceiveMessage(p, providerFormMessage(form, "submit", validProviderFormValues()))
	if len(a.providers) != 2 || calls != 2 {
		t.Fatal("same form could not retry a failed save")
	}
}

func TestProviderFormActorCancelExpiryAndReplay(t *testing.T) {
	for _, scenario := range []string{"other-user", "other-chat", "disabled", "revoked-admin", "cancel", "expired", "replay", "duplicate", "missing-id", "missing-save"} {
		t.Run(scenario, func(t *testing.T) {
			e, a, p := providerFormEngine(t)
			form := openProviderForm(t, e, p)
			calls := 0
			e.SetProviderAddSaveFunc(func(ProviderConfig) error { calls++; return nil })
			msg := providerFormMessage(form, "submit", validProviderFormValues())
			switch scenario {
			case "other-user":
				e.SetAdminFrom("owner,other")
				msg.UserID = "other"
			case "other-chat":
				msg.SessionKey = "test:elsewhere:owner"
			case "disabled":
				e.SetDisabledCommands([]string{"provider"})
			case "revoked-admin":
				e.SetAdminFrom("other")
			case "cancel":
				e.ReceiveMessage(p, providerFormMessage(form, "cancel", nil))
			case "expired":
				scope := providerImportScope{platform: msg.Platform, session: msg.SessionKey, user: msg.UserID}
				state := e.providerForms[scope]
				state.expires = time.Now().Add(-time.Second)
				e.providerForms[scope] = state
			case "replay":
				e.ReceiveMessage(p, msg)
			case "duplicate":
				msg.Form.Values["name"] = "EXISTING"
			case "missing-id":
				msg.Form.ID = ""
			case "missing-save":
				e.SetProviderAddSaveFunc(nil)
			}
			before := len(a.providers)
			previousCalls := calls
			e.ReceiveMessage(p, msg)
			if len(a.providers) != before || calls != previousCalls {
				t.Fatal("invalid/stale submission changed configuration")
			}
			if len(p.getSent()) == 0 {
				t.Fatal("missing validation feedback")
			}
		})
	}
}

func TestProviderFormConcurrentSubmitPersistsOnce(t *testing.T) {
	e, _, p := providerFormEngine(t)
	form := openProviderForm(t, e, p)
	var calls atomic.Int32
	e.SetProviderAddSaveFunc(func(ProviderConfig) error { calls.Add(1); return nil })
	scope := providerImportScope{platform: "test", session: "test:chat:owner", user: "owner"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.submitProviderForm(scope, &CardFormSubmission{ID: form.ID, Values: validProviderFormValues()}, "submit")
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent callbacks saved %d times", calls.Load())
	}
}

func TestProviderFormNewAuthorizationAndFallback(t *testing.T) {
	for _, user := range []string{"guest", ""} {
		e, _, p := providerFormEngine(t)
		e.ReceiveMessage(p, transferMessage(user, "/provider new", nil))
		if len(p.repliedCards) != 0 || len(e.providerForms) != 0 {
			t.Fatal("unauthorized New opened a form")
		}
	}
	e, _, p := providerMenuEngine(t)
	e.ReceiveMessage(p, transferMessage("owner", "/provider new", nil))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "does not support input forms") || len(e.providerForms) != 0 {
		t.Fatal("unsupported platform has no usable fallback")
	}
}

func TestProviderFormTranslations(t *testing.T) {
	e, _, p := providerFormEngine(t)
	for key, translations := range messages {
		if !strings.HasPrefix(string(key), "provider_form_") && key != MsgProviderNewButton {
			continue
		}
		for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
			if translations[lang] == "" {
				t.Fatalf("missing %s translation for %s", lang, key)
			}
		}
	}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		e.i18n.SetLang(lang)
		form := openProviderForm(t, e, p)
		if len(form.Fields) != 4 || form.Fields[0].Label != e.i18n.T(MsgProviderFormName) || form.Fields[3].Required {
			t.Fatal("form fields/optional model changed")
		}
	}
}

func runProviderFormJourney(t *testing.T) {
	e, a, p := providerFormEngine(t)
	var saved ProviderConfig
	e.SetProviderAddSaveFunc(func(prov ProviderConfig) error { saved = prov; return nil })
	e.ReceiveMessage(p, transferMessage("owner", "/provider", nil))
	menu := p.repliedCards[len(p.repliedCards)-1]
	command := providerMenuAction(t, menu, "New")
	e.ReceiveMessage(p, transferMessage("owner", command, nil))
	form := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
	values := validProviderFormValues()
	values["base_url"] = "invalid-url"
	e.ReceiveMessage(p, providerFormMessage(form, "submit", values))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "API address") || saved.Name != "" {
		t.Fatal("bad address did not produce field feedback")
	}
	values = maps.Clone(validProviderFormValues())
	for k, v := range values {
		values[k] = " " + v + "\n"
	}
	e.ReceiveMessage(p, providerFormMessage(form, "submit", values))
	updated := p.repliedCards[len(p.repliedCards)-1]
	if !strings.Contains(updated.RenderText(), "Provider saved") || !strings.Contains(updated.RenderText(), "my-api") || saved.APIKey != "fixture-private-key" || a.active != "existing" {
		t.Fatal("save did not refresh the selectable list while preserving selection")
	}
	if strings.Contains(updated.RenderText(), "fixture-private-key") {
		t.Fatal("save result exposed API key")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/provider switch my-api", nil))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "Provider switched to **my-api**") {
		t.Fatal("new provider could not be activated")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/provider list", nil))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "my-api") {
		t.Fatal("new provider missing from refreshed list")
	}
}
