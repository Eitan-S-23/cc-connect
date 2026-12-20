package antigravity

import (
	"path/filepath"
	"testing"
)

func TestManagedSkillAgyHome(t *testing.T) {
	d := t.TempDir()
	a := &Agent{configEnv: []string{"HOME=" + d, "USERPROFILE=" + d}}
	if got := a.ManagedSkillDir(""); got != filepath.Join(d, ".gemini", "skills") {
		t.Fatal(got)
	}
}
