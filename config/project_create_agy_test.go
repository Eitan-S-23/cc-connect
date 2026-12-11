package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func TestProjectCreationAgyInitializesAPIKeyAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name, agent, projectEnv, provider, providerEnv string
		wantSettings                                   bool
	}{
		{name: "provider key", agent: "antigravity", provider: "api_key = 'fixture-key'", wantSettings: true},
		{name: "provider environment", agent: "antigravity", providerEnv: "GEMINI_API_KEY = 'fixture-key'", wantSettings: true},
		{name: "project environment", agent: "antigravity", projectEnv: "GEMINI_API_KEY = 'fixture-key'", wantSettings: true},
		{name: "no key", agent: "antigravity"},
		{name: "provider clears key", agent: "antigravity", provider: "api_key = 'fixture-key'", providerEnv: "GEMINI_API_KEY = ''"},
		{name: "inactive provider key", agent: "antigravity", provider: ""},
		{name: "other agent", agent: "codex", provider: "api_key = 'fixture-key'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := transferConfig(t, `# existing configuration stays intact
[[projects]]
name = 'source'
[projects.agent]
type = '`+tc.agent+`'
[projects.agent.options]
provider = 'api'
[projects.agent.options.env]
`+tc.projectEnv+`
[[projects.agent.providers]]
name = 'api'
base_url = 'https://provider.invalid'
model = 'selected-model'
`+tc.provider+`
[projects.agent.providers.env]
`+tc.providerEnv+`
[[projects.agent.providers]]
name = 'inactive'
api_key = 'inactive-key'
`)
			dir := t.TempDir()
			plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "New", Agent: tc.agent, Template: "source"}}})
			if err != nil {
				t.Fatal(err)
			}
			settings := filepath.Join(dir, "managed-projects", "new", "home", ".gemini", "antigravity-cli", "settings.json")
			if _, err := os.Stat(settings); !os.IsNotExist(err) {
				t.Fatal("preview wrote Agy settings", err)
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			credentials := projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"}
			if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], credentials); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(settings)
			if !tc.wantSettings {
				if !os.IsNotExist(err) {
					t.Fatal("project without an active Agy API key received Gemini authentication", err)
				}
				return
			}
			if err != nil {
				t.Fatal("new Agy project cannot select API-key authentication", err)
			}
			var value map[string]any
			if err := json.Unmarshal(data, &value); err != nil || value["modelProvider"] != "gemini" || len(value) != 1 {
				t.Fatal("new Agy project did not receive minimal Gemini API authentication", err)
			}
			configMu.Lock()
			cfg, err := loadLocked()
			configMu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			p := findProjectConfig(cfg, "new")
			if p.Agent.Options["provider"] != "api" || p.Agent.Providers[0].BaseURL != "https://provider.invalid" || p.Agent.Providers[0].Model != "selected-model" {
				t.Fatal("authentication initialization changed the selected Provider or model")
			}
			after, err := os.ReadFile(file)
			if err != nil || !strings.HasPrefix(string(after), string(before)) {
				t.Fatal("creation rewrote the existing config", err)
			}
			if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], credentials); err != nil {
				t.Fatal("creation replay failed", err)
			}
			replayed, err := os.ReadFile(settings)
			if err != nil || string(replayed) != string(data) {
				t.Fatal("creation replay rewrote authentication settings", err)
			}
		})
	}
}

func TestProjectCreationAgyGlobalProviderBatchInitializesEachHome(t *testing.T) {
	transferConfig(t, `[[providers]]
name = 'api'
api_key = 'fixture-key'
base_url = 'https://provider.invalid'
agent_types = ['antigravity']
`)
	dir := t.TempDir()
	plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{
		{Name: "first", BotName: "First", Agent: "antigravity", Provider: "api"},
		{Name: "second", BotName: "Second", Agent: "antigravity", Provider: "api"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range plan.Items {
		if err := ApplyProjectCreation(dir, "batch:"+item.Name, item, projectcreate.Credentials{AppID: item.Name + "-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "managed-projects", item.Name, "home", ".gemini", "antigravity-cli", "settings.json"))
		if err != nil || !strings.Contains(string(data), `"modelProvider": "gemini"`) {
			t.Fatal("batch item is missing API-key authentication", item.Name, err)
		}
	}
}

func TestProjectCreationAgyPreservesSettingsAndRejectsMalformedSettings(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		wantError      bool
	}{
		{name: "missing authentication", settings: `{"customModelsConfig":{"enabled":true},"largeNumber":9007199254740993}`},
		{name: "explicit authentication", settings: `{"modelProvider":"existing-provider","customModelsConfig":{"enabled":true}}`},
		{name: "malformed settings", settings: `{`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := transferConfig(t, `[[providers]]
name = 'api'
api_key = 'fixture-key'
agent_types = ['antigravity']
`)
			dir := t.TempDir()
			settings := filepath.Join(dir, "managed-projects", "new", "home", ".gemini", "antigravity-cli", "settings.json")
			if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settings, []byte(tc.settings), 0600); err != nil {
				t.Fatal(err)
			}
			plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "New", Agent: "antigravity", Provider: "api"}}})
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			err = ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"})
			if (err != nil) != tc.wantError {
				t.Fatal("unexpected creation result", err)
			}
			after, readErr := os.ReadFile(settings)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.wantError || tc.name == "explicit authentication" {
				if string(after) != tc.settings {
					t.Fatal("existing settings were overwritten")
				}
			} else if !strings.Contains(string(after), `"modelProvider": "gemini"`) || !strings.Contains(string(after), "9007199254740993") || !strings.Contains(string(after), `"customModelsConfig"`) {
				t.Fatal("authentication initialization discarded or changed unrelated settings")
			}
			if tc.wantError {
				configAfter, err := os.ReadFile(file)
				if err != nil || string(configAfter) != string(before) {
					t.Fatal("failed initialization saved a project", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "managed-projects", "new", "tmp")); !os.IsNotExist(err) {
					t.Fatal("invalid authentication settings were detected after creating runtime paths", err)
				}
			}
		})
	}
}

func TestProjectCreationAgyRejectsSettingsSymlinksBeforeWriting(t *testing.T) {
	for _, target := range []string{"home/.gemini", "home/.gemini/antigravity-cli", "home/.gemini/antigravity-cli/settings.json"} {
		t.Run(target, func(t *testing.T) {
			file := transferConfig(t, "[[providers]]\nname='api'\napi_key='fixture-key'\nagent_types=['antigravity']\n")
			dir, outside := t.TempDir(), t.TempDir()
			runtimeRoot := filepath.Join(dir, "managed-projects", "new")
			link := filepath.Join(runtimeRoot, filepath.FromSlash(target))
			destination := outside
			if strings.HasSuffix(target, "settings.json") {
				destination = filepath.Join(outside, "settings.json")
				if err := os.WriteFile(destination, []byte(`{"keep":true}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(destination, link); err != nil {
				t.Skip("symlinks unavailable", err)
			}
			plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "New", Agent: "antigravity", Provider: "api"}}})
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"}); err == nil {
				t.Fatal("Agy authentication path followed a symlink")
			}
			after, err := os.ReadFile(file)
			if err != nil || string(after) != string(before) {
				t.Fatal("rejected authentication path saved a project", err)
			}
			if _, err := os.Stat(filepath.Join(runtimeRoot, "tmp")); !os.IsNotExist(err) {
				t.Fatal("redirected authentication path was detected after creating runtime paths", err)
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 0 && !strings.HasSuffix(target, "settings.json") {
				t.Fatal("rejected initialization modified the symlink destination", err)
			}
			if strings.HasSuffix(target, "settings.json") {
				data, err := os.ReadFile(destination)
				if err != nil || string(data) != `{"keep":true}` {
					t.Fatal("rejected initialization rewrote the linked settings", err)
				}
			}
		})
	}
}
