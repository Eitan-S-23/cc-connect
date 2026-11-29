package pi

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Pi's directory encoding replaces separators and drive colons. A native
// Windows path must resolve to one directory component, never an invalid
// filename containing an embedded drive prefix.
func TestListSessions_UsesPiDirectoryEncoding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	workDir, encoded := "/work/project", "--work-project--"
	if runtime.GOOS == "windows" {
		workDir, encoded = `C:\work\project`, "--C--work-project--"
	}
	dir := filepath.Join(home, ".pi", "agent", "sessions", encoded)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"type":"session","id":"pi-path-regression"}` + "\n")
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{workDir: workDir}
	sessions, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != "pi-path-regression" {
		t.Fatalf("ListSessions() = %v; expected the Pi-encoded session", sessions)
	}
}
