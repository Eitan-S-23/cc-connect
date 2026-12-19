package feishu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestProjectLanguageNativeCardSurvivesRestart(t *testing.T) {
	old := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = old })
	if err := os.WriteFile(config.ConfigPath, []byte(`language = "en"
[[projects]]
name = "a"
[[projects]]
name = "b"
`), 0600); err != nil {
		t.Fatal(err)
	}
	f := newNativeFormFixture(t)
	f.engine.SetLanguageSaveFunc(func(l core.Language) error { return config.SaveProjectLanguage("a", string(l)) })
	session := f.engine.GetSessions().GetOrCreateActive(f.key)
	session.SetAgentSessionID("original-thread", "test")
	session.AddHistory("user", "history")
	menu := f.command(t, "/lang")
	click := func(actor, lang string) *callback.CardActionTriggerResponse {
		t.Helper()
		opt := nativeFormFind(menu, func(m map[string]any) bool { return m["value"] == "act:/lang "+lang })
		if opt == nil {
			t.Fatal("no language option", lang)
		}
		response, err := f.p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: actor}, Action: &callback.CallBackAction{Tag: "select_static", Option: opt["value"].(string), Value: map[string]any{"session_key": f.key}},
			Context: &callback.Context{OpenChatID: "chat-a", OpenMessageID: "lang-card"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	reload := func() *nativeFormFixture {
		t.Helper()
		cfg := config.Config{}
		if _, err := toml.DecodeFile(config.ConfigPath, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Language != "en" || cfg.Projects[1].Language != "" {
			t.Fatal("project selection changed unrelated language")
		}
		fresh := newNativeFormFixture(t)
		fresh.engine.ReloadProjectPreferences(core.NormalizeLanguageString(cfg.Projects[0].EffectiveLanguage(cfg.Language)), "voice_only")
		return fresh
	}
	for _, actor := range []string{"", "guest"} {
		if click(actor, "ja") != nil {
			t.Fatal("unverified click accepted")
		}
	}
	if res := click("admin-a", "zh"); res == nil || res.Card == nil {
		t.Fatal("no language card returned")
	}
	if !strings.Contains(reload().engineLanguageCardForTest(), "中文") {
		t.Fatal("lost explicit language")
	}
	if res := click("admin-a", "auto"); res == nil || res.Card == nil {
		t.Fatal("missing Auto option")
	}
	if !strings.Contains(reload().engineLanguageCardForTest(), "Auto") {
		t.Fatal("lost automatic language")
	}
	if session.GetAgentSessionID() != "original-thread" || session.HistoryLen() != 1 {
		t.Fatal("language change reset the conversation")
	}
}

func (f *nativeFormFixture) engineLanguageCardForTest() string {
	card := f.p.authenticatedCardNavHandler("nav:/lang", f.key, "admin-a")
	for _, elem := range card.Elements {
		if line, ok := elem.(core.CardMarkdown); ok {
			return line.Content
		}
	}
	return ""
}
