package claudecode

import (
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestManagedSkillClaudeRuntimeHome(t *testing.T) {
	d := t.TempDir()
	a := &Agent{workDir: d, configEnv: []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(d, "project")}, providers: []core.ProviderConfig{{Env: map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(d, "provider")}}}}
	if got := a.ManagedSkillDir(""); got != filepath.Join(d, "provider", "skills") {
		t.Fatal(got)
	}
	a.SetSessionEnv([]string{"CLAUDE_CONFIG_DIR=" + filepath.Join(d, "session")})
	if got := a.ManagedSkillDir(""); got != filepath.Join(d, "session", "skills") {
		t.Fatal(got)
	}
	a.spawnOpts.RunAsUser = "different"
	if got := a.ManagedSkillDir(""); got != "" {
		t.Fatal(got)
	}
}
