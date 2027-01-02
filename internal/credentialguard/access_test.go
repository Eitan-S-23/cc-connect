//go:build linux

package credentialguard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func realGuardFixture(t *testing.T) Config {
	t.Helper()
	if os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("Bubblewrap opt-in")
	}
	t.Setenv("HOME", t.TempDir())
	return testConfig(t)
}

func guardShell(t *testing.T, c Config, script string) {
	t.Helper()
	ctx := t.Context()
	p, err := Prepare(ctx, c)
	require.NoError(t, err)
	defer p.Close()
	ctx = WithProcess(ctx, p)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-ec", script)
	var log bytes.Buffer
	cmd.Stderr = &log
	require.NoError(t, Start(ctx, cmd))
	require.NoError(t, cmd.Wait(), log.String())
}

func TestProtectedWorkspaceKeepsSystemCCAlternative(t *testing.T) {
	c := realGuardFixture(t)
	if target, _ := os.Readlink("/usr/bin/cc"); target != "/etc/alternatives/cc" {
		t.Skip("no alternatives link")
	}
	if err := exec.CommandContext(context.Background(), "/usr/bin/cc", "--version").Run(); err != nil {
		t.Skip("no host cc")
	}
	guardShell(t, c, `cc --version >/dev/null`)
}

func TestProtectedWorkspaceMasksAdditionalAgentSettings(t *testing.T) {
	c := realGuardFixture(t)
	for _, name := range []string{".gemini", ".cursor"} {
		p := filepath.Join(c.WorkDir, name)
		require.NoError(t, os.Mkdir(p, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(p, "marker"), []byte("fixture"), 0600))
	}
	guardShell(t, c, "test ! -e .gemini/marker; test ! -e .cursor/marker")
}

func TestRealProtectedGrantsAndMasks(t *testing.T) {
	c := realGuardFixture(t)
	ro, rw := t.TempDir(), t.TempDir()
	var report ToolReport
	c.Access = Access{Directories: []Directory{{Name: "docs", Path: ro}, {Name: "output", Path: rw, Writable: true}}, Hide: []string{".env", "sub/settings"}, InspectTools: func(r ToolReport) { report = r }}
	for _, d := range []string{c.WorkDir, ro, rw} {
		require.NoError(t, os.Mkdir(filepath.Join(d, "sub"), 0700))
		for _, item := range []string{".env", "sub/settings", "marker"} {
			require.NoError(t, os.WriteFile(filepath.Join(d, item), []byte("fixture"), 0600))
		}
	}
	guardShell(t, c, `for p in . /run/cc-shares/docs /run/cc-shares/output; do
  test "$(cat "$p/marker")" = fixture
  test -z "$(cat "$p/.env")"
  test -z "$(cat "$p/sub/settings")"
 done
 test ! -w /run/cc-shares/docs/marker
 echo saved > /run/cc-shares/output/test
 test ! -e /run/cc-shares/other`)
	require.Contains(t, report.Available, "cc")
	require.FileExists(t, filepath.Join(rw, "test"))
	require.NoFileExists(t, filepath.Join(ro, "test"))
	raw, err := os.ReadFile(filepath.Join(c.WorkDir, ".env"))
	require.NoError(t, err)
	require.Equal(t, "fixture", string(raw))
}

func TestProtectedGrantBoundaries(t *testing.T) {
	c := realGuardFixture(t)
	visible, private := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(visible, link))
	c.Access.PrivateRoots = []string{private}
	for _, bad := range []Directory{{Name: "../escape", Path: visible}, {Name: "invalid/name", Path: visible}, {Name: "foo", Path: c.DataDir}, {Name: "foo", Path: c.WorkDir}, {Name: "foo", Path: private}, {Name: "foo", Path: filepath.Dir(visible)}, {Name: "docs", Path: link}, {Name: "foo", Path: "/etc"}} {
		c.Access.Directories = []Directory{bad}
		_, _, err := c.validate()
		require.ErrorIs(t, err, ErrWorkspace, bad.Name)
	}
	c.Access.Directories = []Directory{{Name: "docs", Path: visible}, {Name: "docs", Path: t.TempDir()}}
	_, _, err := c.validate()
	require.ErrorIs(t, err, ErrWorkspace)
	c.Access.Directories = nil
	for _, bad := range []string{"..", "/etc", "../outside", "a/../b", "."} {
		c.Access.Hide = []string{bad}
		_, _, err = c.validate()
		require.ErrorIs(t, err, ErrWorkspace)
	}
	c.Access.Hide = []string{"sub/config"}
	require.NoError(t, os.Symlink(private, filepath.Join(c.WorkDir, "sub")))
	require.NoError(t, os.WriteFile(filepath.Join(private, "config"), nil, 0600))
	require.ErrorIs(t, c.Check(t.Context()), ErrWorkspace)
}
