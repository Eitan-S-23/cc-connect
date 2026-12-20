package skillroots

import (
	"path/filepath"
	"testing"
)

func TestManagedSkillNativeDirPrecedence(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d)
	t.Setenv("USERPROFILE", d)
	if got := NativeDir("", ".agent"); got != filepath.Join(d, ".agent", "skills") {
		t.Fatal(got)
	}
	if got := NativeDir("STORE", ".agent", []string{"STORE=" + d}, []string{"STORE=relative"}); got != "" {
		t.Fatal(got)
	}
	if got := NativeDir("STORE", ".agent", []string{"STORE=relative"}, []string{"STORE=" + d}); got != filepath.Join(d, "skills") {
		t.Fatal(got)
	}
}
