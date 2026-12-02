package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/stretchr/testify/assert"
)

func TestRegisteredAgentsRefreshModelCatalog(t *testing.T) {
	for _, name := range core.ListRegisteredAgents() {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			state := filepath.Join(dir, "catalog-state")
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			var id atomic.Value
			id.Store("catalog-a")
			wantPath := "/catalog"
			wantKeyHeader := "Authorization"
			wantKey := "Bearer fixture-key"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != wantPath || r.Header.Get(wantKeyHeader) != wantKey {
					t.Error("catalog request used the wrong endpoint or authentication")
					http.Error(w, "wrong request", http.StatusBadRequest)
					return
				}
				if id.Load() == "fail" {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				_, err := fmt.Fprintf(w, `{"data":[{"id":%q}]}`, id.Load())
				assert.NoError(t, err)
			}))
			defer server.Close()
			t.Setenv("CC_TEST_CATALOG_KEY", "fixture-key")
			env := map[string]string{"CC_TEST_CATALOG_AGENT": name, "CC_TEST_CATALOG_STATE": state}
			opts := map[string]any{
				"cmd": []string{self, "-test.run=^TestModelCatalogFixtureCLI$", "--"}, "env": env,
				"work_dir": dir, "session": "fixture", "serve_url": server.URL, "model": "selected-model",
				"model_catalog_url": server.URL + "/catalog", "model_catalog_api_key_env": "CC_TEST_CATALOG_KEY",
				"model_cache_path": filepath.Join(dir, "opencode-models.json"),
			}
			prefix := ""
			switch name {
			case "iflow":
				wantPath = "/service/v1/models"
				env["IFLOW_BASE_URL"], env["IFLOW_API_KEY"] = server.URL+"/service/v1", "fixture-key"
			case "kimi":
				wantPath = "/coding/v1/models"
				env["KIMI_BASE_URL"], env["KIMI_API_KEY"] = server.URL+"/coding/v1", "fixture-key"
			case "claudecode", "codex":
				wantPath = "/v1/models"
				if name == "claudecode" {
					wantKeyHeader, wantKey = "x-api-key", "fixture-key"
				}
			case "opencode", "pi":
				prefix = "fixture/"
			case "tmux":
				// The constructor checks PATH; fetching the catalog must not run tmux.
				tmux := "tmux"
				if runtime.GOOS == "windows" {
					tmux += ".exe"
				}
				if err := os.WriteFile(filepath.Join(dir, tmux), nil, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			case "acp", "antigravity", "copilot", "cursor", "devin", "gemini", "qoder", "reasonix":
			default:
				t.Fatalf("missing model catalog fixture for registered agent %q", name)
			}
			agent, err := core.CreateAgent(name, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { assert.NoError(t, agent.Stop()) }()
			if name == "claudecode" || name == "codex" {
				providers := agent.(core.ProviderSwitcher)
				providers.SetProviders([]core.ProviderConfig{{Name: "fixture", BaseURL: server.URL, APIKey: "fixture-key"}})
				if !providers.SetActiveProvider("fixture") {
					t.Fatal("could not select fixture provider")
				}
			}
			refresher, ok := agent.(core.ModelRefresher)
			if !ok {
				t.Fatal("registered agent does not implement explicit model refresh")
			}
			selected := ""
			if switcher, ok := agent.(core.ModelSwitcher); ok {
				selected = switcher.GetModel()
			}
			for _, value := range []string{"catalog-a", "catalog-b", "fail"} {
				id.Store(value)
				if err := os.WriteFile(state, []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				models, err := refresher.RefreshModels(ctx)
				cancel()
				if value == "fail" {
					if err == nil || len(models) != 0 {
						t.Fatalf("refresh failure accepted: models=%+v err=%v", models, err)
					}
				} else if err != nil || len(models) != 1 || models[0].Name != prefix+value {
					t.Fatalf("refresh for %s: models=%+v err=%v", value, models, err)
				}
			}
			if switcher, ok := agent.(core.ModelSwitcher); ok && switcher.GetModel() != selected {
				t.Fatal("refresh changed the selected model")
			}
		})
	}
}

func catalogFixtureJSON(id string) []byte {
	data, _ := json.Marshal([]map[string]string{{"id": id, "modelId": id, "displayName": "Fixture"}})
	return data
}
