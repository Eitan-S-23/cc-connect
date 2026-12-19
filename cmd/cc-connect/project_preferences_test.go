package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestProjectPreferencesCommandReloadAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	old := config.ConfigPath
	config.ConfigPath = path
	t.Cleanup(func() { config.ConfigPath = old })
	if err := os.WriteFile(path, []byte(`language = "en"
[[projects]]
name = "one"
[projects.agent]
type = "stub-main"
[[projects.platforms]]
type = "fixture"
[[projects]]
name = "two"
[projects.agent]
type = "stub-main"
[[projects.platforms]]
type = "fixture"
`), 0600); err != nil {
		t.Fatal(err)
	}
	start := func(name string) func(string) string {
		t.Helper()
		p := &recoveryContractPlatform{}
		e := core.NewEngine(name, &stubMainAgent{}, []core.Platform{p}, "", core.LangEnglish)
		t.Cleanup(func() { _ = e.Stop() })
		wireProjectPreferences(e, name)
		reload := func() (*core.ConfigReloadResult, error) { return reloadConfig(path, name, e) }
		if _, err := reload(); err != nil {
			t.Fatal(err)
		}
		e.SetConfigReloadFunc(reload)
		return func(cmd string) string {
			t.Helper()
			before := p.snapshot()
			e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: "fixture:user", UserID: "user", Content: cmd})
			return strings.TrimPrefix(p.snapshot(), before)
		}
	}
	first, second := start("one"), start("two")
	first("/lang zh")
	first("/quiet compact")
	first("/config set tool_max_len 79")
	second("/lang ja")
	first("/config reload")
	for _, send := range []func(string) string{first, start("one")} {
		for cmd, want := range map[string]string{"/lang": "当前", "/config get mode": "compact", "/config get tool_max_len": "79", "/config get thinking_messages": "false"} {
			if got := send(cmd); !strings.Contains(got, want) {
				t.Fatalf("%s: expected %s after reload, got %s", cmd, want, got)
			}
		}
	}
	if got := start("two")("/config get mode"); !strings.Contains(got, "full") {
		t.Fatal("display setting escaped project", got)
	}
	cfg, err := config.Load(path)
	if err != nil || cfg.Language != "en" || cfg.Projects[1].Language != "ja" {
		t.Fatal("language setting escaped project", err)
	}
}
