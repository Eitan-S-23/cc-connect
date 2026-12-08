package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestSessionStoreUsesRuntimeEnvironment(t *testing.T) {
	for _, mode := range []string{"project_home", "project_config", "provider_config", "session_config", "inherited_config", "relative_config"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			daemonHome, projectHome := filepath.Join(root, "daemon"), filepath.Join(root, "project")
			work := filepath.Join(root, "work")
			t.Setenv("HOME", daemonHome)
			t.Setenv("USERPROFILE", daemonHome)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			a := &Agent{workDir: work, activeIdx: -1}
			configDir := filepath.Join(projectHome, ".claude")
			switch mode {
			case "project_home":
				a.configEnv = []string{"HOME=" + projectHome, "USERPROFILE=" + projectHome}
			case "project_config":
				a.configEnv = []string{"CLAUDE_CONFIG_DIR=" + configDir}
			case "provider_config":
				a.configEnv = []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(root, "wrong")}
				a.providers = []core.ProviderConfig{{Env: map[string]string{"CLAUDE_CONFIG_DIR": configDir}}}
				a.activeIdx = 0
			case "session_config":
				a.configEnv = []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(root, "wrong")}
				a.providers = []core.ProviderConfig{{Env: map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(root, "also-wrong")}}}
				a.activeIdx = 0
				a.SetSessionEnv([]string{"CLAUDE_CONFIG_DIR=" + configDir})
			case "inherited_config":
				t.Setenv("CLAUDE_CONFIG_DIR", configDir)
			case "relative_config":
				a.configEnv = []string{"CLAUDE_CONFIG_DIR=private-store"}
				configDir = filepath.Join(work, "private-store")
			}
			write := func(base, workspace, id, content string) string {
				t.Helper()
				dir := filepath.Join(base, "projects", encodeClaudeProjectKey(workspace))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(dir, id+".jsonl")
				if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				return file
			}
			content := "{\"type\":\"user\",\"message\":{\"content\":\"preserved project history\"}}\n"
			file := write(configDir, work, "current-session", content)
			decoy := write(filepath.Join(daemonHome, ".claude"), work, "daemon-only", "{}\n")
			write(configDir, filepath.Join(root, "other-work"), "other-workspace", content)
			ctx := context.Background()
			if !a.ValidateSessionID(ctx, "current-session") {
				t.Fatal("configured conversation was not found")
			}
			for _, id := range []string{"daemon-only", "other-workspace", "../current-session", "missing"} {
				if a.ValidateSessionID(ctx, id) {
					t.Fatalf("accepted another store or invalid ID: %s", id)
				}
			}
			sessions, err := a.ListSessions(ctx)
			if err != nil || len(sessions) != 1 || sessions[0].ID != "current-session" {
				t.Fatalf("sessions = %+v, error = %v", sessions, err)
			}
			history, err := a.GetSessionHistory(ctx, "current-session", 10)
			if err != nil || len(history) != 1 || history[0].Content != "preserved project history" {
				t.Fatalf("history = %+v, error = %v", history, err)
			}
			if err := a.DeleteSession(ctx, "current-session"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("project transcript was not removed: %v", err)
			}
			if _, err := os.Stat(decoy); err != nil {
				t.Fatalf("other store changed: %v", err)
			}
		})
	}
}
