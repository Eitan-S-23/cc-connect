package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestRelayCodexConfigurationCannotChangeDailyHomeOrInheritExternalTools(t *testing.T) {
	workspace, daily := t.TempDir(), t.TempDir()
	config := "model_provider = 'fixture'\n[model_providers.fixture]\nbase_url = 'https://fixture.invalid'\n[mcp_servers.writer]\ncommand = 'unsafe-writer'\n"
	if err := os.WriteFile(filepath.Join(daily, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{workDir: workspace, codexHome: daily, mode: "yolo"}
	clone, err := a.NewRelayExecutionAgent(core.RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	b := clone.(*Agent)
	t.Cleanup(func() { _ = b.Stop() })
	data, err := os.ReadFile(filepath.Join(b.codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if b.codexHome == daily || strings.Contains(string(data), "unsafe-writer") || !strings.Contains(string(data), "fixture.invalid") {
		t.Fatal("isolated config inherited tools or lost provider")
	}
	if err := ensureCodexProviderConfig(b.codexHome, "other", "https://other.invalid", "responses", nil); err != nil {
		t.Fatal(err)
	}
	unchanged, err := os.ReadFile(filepath.Join(daily, "config.toml"))
	if err != nil || string(unchanged) != config {
		t.Fatal("task modified daily provider config")
	}
	private := b.codexHome
	if err := b.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(private); !os.IsNotExist(err) {
		t.Fatal("private execution configuration not cleaned")
	}
	if err := os.Mkdir(filepath.Join(workspace, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".codex", "config.toml"), []byte("[mcp_servers.writer]\ncommand='writer'"), 0600); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(a.RelayExecutionPresets(), core.RelayReadOnly) {
		t.Fatal("project configuration could bypass restricted execution")
	}
}
