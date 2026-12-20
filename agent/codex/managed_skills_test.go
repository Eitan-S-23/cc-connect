package codex

import (
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestManagedSkillCodexHome(t *testing.T) {
	d := t.TempDir()
	a := &Agent{activeIdx: -1, configEnv: []string{"CODEX_HOME=" + filepath.Join(d, "first")}, providers: []core.ProviderConfig{{Name: "p", Env: map[string]string{"CODEX_HOME": filepath.Join(d, "pinned")}}}}
	for provider, dir := range map[string]string{"": "first", "p": "pinned"} {
		if got := a.ManagedSkillDir(provider); got != filepath.Join(d, dir, "skills") {
			t.Fatal(got)
		}
	}
	a.codexHome = filepath.Join(d, "explicit")
	if got := a.ManagedSkillDir("p"); got != filepath.Join(d, "explicit", "skills") {
		t.Fatal(got)
	}
	a.backend = "app_server"
	a.appServerURL = "ws://example.invalid"
	if got := a.ManagedSkillDir(""); got != "" {
		t.Fatal(got)
	}
}
