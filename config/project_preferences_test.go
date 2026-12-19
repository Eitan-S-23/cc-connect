package config

import (
	"os"
	"strings"
	"testing"
)

func TestProjectLanguagePatchDoesNotChangeGlobal(t *testing.T) {
	writeTestConfig(t, `language = "en"
[[projects]]
name = "alpha"
[[projects]]
name = "beta"
`)
	lang := "zh"
	if err := SaveProjectSettings("beta", ProjectSettingsUpdate{Language: &lang}); err != nil {
		t.Fatal(err)
	}
	cfg := readTestConfig(t)
	if cfg.Language != "en" || cfg.Projects[0].EffectiveLanguage(cfg.Language) != "en" || cfg.Projects[1].EffectiveLanguage(cfg.Language) != "zh" {
		t.Fatal("project language leaked or was not saved")
	}
}

func TestProjectPreferencesRoundTrip(t *testing.T) {
	writeTestConfig(t, `language = "ja"
[display]
mode = "full"
[tts]
tts_mode = "voice_only"
[[projects]]
name = "one"
# keep this comment
custom = "keep"
[projects.agent]
type = "test"
[[projects]]
name = "two"
[projects.display]
tool_messages = true # preserve
[other]
mode = "other"
`)
	mode, show, zero, n := "quiet", false, 0, 22
	for _, err := range []error{SaveProjectLanguage("one", "zh-TW"), SaveProjectLanguage("two", ""), SaveProjectTTSMode("one", "always"), SaveProjectDisplay("one", &mode, &show, &zero, &n, &show), SaveProjectDisplay("two", nil, nil, nil, nil, &show)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := readTestConfig(t)
	a, b := cfg.Projects[0], cfg.Projects[1]
	if a.Language != "zh-TW" || b.Language != "auto" || cfg.Language != "ja" || a.EffectiveTTSMode(cfg.TTS) != "always" || b.EffectiveTTSMode(cfg.TTS) != "voice_only" {
		t.Fatal("wrong defaults or project overrides")
	}
	m, think, tool, tm, tl, _, _, _ := EffectiveDisplay(&cfg, &a)
	if m != "quiet" || think || tool || tm != 0 || tl != 22 {
		t.Fatal(m, think, tool, tm, tl)
	}
	m, think, tool, _, _, _, _, _ = EffectiveDisplay(&cfg, &b)
	if m != "full" || !think || tool {
		t.Fatal("wrong display scope")
	}
	before, _ := os.ReadFile(ConfigPath)
	for _, want := range []string{"# preserve", "# keep this comment", "custom = \"keep\"", "mode = \"other\""} {
		if !strings.Contains(string(before), want) {
			t.Fatalf("lost %s", want)
		}
	}
	if SaveProjectLanguage("missing", "en") == nil {
		t.Fatal("missing project accepted")
	}
	after, _ := os.ReadFile(ConfigPath)
	if string(before) != string(after) {
		t.Fatal("failed save touched config")
	}
}
