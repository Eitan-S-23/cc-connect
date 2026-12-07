package core

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

type providerMenuPlatform struct {
	stubCardPlatform
	files []FileAttachment
}

func (p *providerMenuPlatform) SendFile(_ context.Context, _ any, file FileAttachment) error {
	p.files = append(p.files, file)
	return nil
}

func providerMenuEngine(t *testing.T) (*Engine, *stubProviderAgent, *providerMenuPlatform) {
	t.Helper()
	p := &providerMenuPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	a := &stubProviderAgent{providers: []ProviderConfig{{Name: "existing"}}, active: "existing"}
	e := NewEngine("menu", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	e.SetAdminFrom("owner")
	t.Cleanup(e.cancel)
	return e, a, p
}

func providerMenuAction(t *testing.T, card *Card, label string) string {
	t.Helper()
	for _, row := range card.CollectButtons() {
		for _, btn := range row {
			if btn.Text == label {
				if !strings.HasPrefix(btn.Data, "cmd:") {
					t.Fatalf("transfer button %q does not use authorized command dispatch", label)
				}
				return strings.TrimPrefix(btn.Data, "cmd:")
			}
		}
	}
	t.Fatalf("Provider menu has no %q button", label)
	return ""
}

func TestProviderMenuIncludesTransferButtonsWithAndWithoutProviders(t *testing.T) {
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		for _, empty := range []bool{true, false} {
			e, a, p := providerMenuEngine(t)
			e.i18n.SetLang(lang)
			if empty {
				a.providers, a.active = nil, ""
			}
			e.ReceiveMessage(p, transferMessage("owner", "/provider", nil))
			if len(p.repliedCards) != 1 {
				t.Fatal("/provider did not open its menu")
			}
			card := p.repliedCards[0]
			for key, command := range map[MsgKey]string{
				MsgProviderImportButton: "/provider import",
				MsgProviderExportButton: "/provider export",
				MsgProviderForceButton:  "/provider import --force",
			} {
				if messages[key][lang] == "" || providerMenuAction(t, card, e.i18n.T(key)) != command {
					t.Fatalf("missing/wrong %s menu entry for %s (empty=%v)", key, lang, empty)
				}
			}
			wantRows := [][]string{
				{"cmd:/provider manage"},
				{"cmd:/provider import", "cmd:/provider export"},
				{"cmd:/provider new", "cmd:/provider import --force"},
				{"nav:/provider/add"}, {"nav:/help"},
			}
			var rows []CardActions
			for _, element := range card.Elements {
				if row, ok := element.(CardActions); ok {
					rows = append(rows, row)
				}
			}
			if len(rows) != len(wantRows) {
				t.Fatalf("Provider menu has %d rows, want %d", len(rows), len(wantRows))
			}
			for i, want := range wantRows {
				if rows[i].Layout != CardActionLayoutEqualColumns || len(rows[i].Buttons) != len(want) {
					t.Fatalf("wrong width/count for Provider row %d", i+1)
				}
				for j, action := range want {
					btn := rows[i].Buttons[j]
					if btn.Value != action {
						t.Fatalf("Provider row %d button %d = %q, want %q", i+1, j+1, btn.Value, action)
					}
					style := "default"
					if action == "cmd:/provider new" {
						style = "primary"
					}
					if btn.Type != style {
						t.Fatalf("wrong style for %s", action)
					}
				}
			}
		}
	}
}

func TestProviderMenuTransferActionsRespectActorAndDisabledCommands(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		e, a, p := providerMenuEngine(t)
		called := false
		e.SetProviderTransferFuncs(func() ([]byte, int, error) { called = true; return nil, 1, nil }, func([][]byte) (*ProviderImportResult, error) {
			called = true
			return forceTransferResult(), nil
		})
		e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { called = true; return forceTransferResult(), nil })
		user := "guest"
		if disabled {
			e.SetDisabledCommands([]string{"provider"})
			user = "owner"
		}
		card := e.renderProviderCard(a)
		for _, label := range []string{"Import", "Export", "Force sync"} {
			msg := transferMessage(user, providerMenuAction(t, card, label), nil)
			msg.SessionKey = "test:chat:owner" // Owning the card does not grant the clicker's permissions.
			p.clearSent()
			e.ReceiveMessage(p, msg)
			want := "admin"
			if disabled {
				want = "disabled"
			}
			if called || len(e.providerForceImports) != 0 || !strings.Contains(strings.ToLower(strings.Join(p.getSent(), "\n")), want) {
				t.Fatalf("%s bypassed the actor's command policy", label)
			}
		}
	}
}

func runProviderTransferMenuJourney(t *testing.T) {
	e, a, p := providerMenuEngine(t)
	bundle := []byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":"new","api_key":"fixture-key"}]}`)
	mergeCalls, forceCalls := 0, 0
	e.SetProviderTransferFuncs(func() ([]byte, int, error) { return bundle, 1, nil }, func([][]byte) (*ProviderImportResult, error) {
		mergeCalls++
		return &ProviderImportResult{Providers: []ProviderConfig{{Name: "existing"}, {Name: "new"}}, Added: []string{"new"}}, nil
	})
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { forceCalls++; return forceTransferResult(), nil })
	e.ReceiveMessage(p, transferMessage("owner", "/provider", nil))
	if len(p.repliedCards) != 1 {
		t.Fatal("missing Provider menu")
	}
	card := p.repliedCards[0]
	click := func(label string) {
		p.clearSent()
		e.ReceiveMessage(p, transferMessage("owner", providerMenuAction(t, card, label), nil))
	}
	click("Export")
	if len(p.files) != 1 || !bytes.Equal(p.files[0].Data, bundle) {
		t.Fatal("Export button did not deliver the transferable file")
	}
	click("Force sync")
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "5 minutes") {
		t.Fatal("Force sync button did not explain the replacement scope")
	}
	click("Import")
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "Forward a file") {
		t.Fatal("Import button did not explain how to forward the file")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "", bundle))
	if mergeCalls != 1 || forceCalls != 0 || !strings.Contains(strings.Join(p.getSent(), "\n"), "1 added, 0 skipped") {
		t.Fatal("ordinary Import did not cancel the previous force selection")
	}
	click("Force sync")
	e.ReceiveMessage(p, transferMessage("owner", "", bundle))
	if forceCalls != 1 || !strings.Contains(strings.Join(p.getSent(), "\n"), "Force import complete") {
		t.Fatal("Force sync button did not apply to the subsequent forward")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "/provider list", nil))
	if text := strings.Join(p.getSent(), "\n"); !strings.Contains(text, "new") || strings.Contains(text, "existing") || a.active != "new" {
		t.Fatal("the updated Provider list did not reflect the replacement")
	}
}
