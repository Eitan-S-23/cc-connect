package credentialguard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	work, data := t.TempDir(), t.TempDir()
	return Config{Endpoint: Endpoint{Protocol: Responses, Key: "real-fixture", BaseURL: "https://example.com/v1"}, WorkDir: work, DataDir: data, Scope: "test-1"}
}

func TestWorkspaceValidation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux backend")
	}
	c := testConfig(t)
	_, home, err := c.validate()
	require.NoError(t, err)
	c.Scope = "test-2"
	_, other, err := c.validate()
	require.NoError(t, err)
	require.NotEqual(t, home, other)
	c.PrivatePaths = []string{filepath.Join(c.WorkDir, "daemon.toml")}
	require.NoError(t, os.WriteFile(c.PrivatePaths[0], []byte("sensitive fixture"), 0600))
	_, _, err = c.validate()
	require.ErrorIs(t, err, ErrWorkspace)
	c.PrivatePaths = []string{"/usr/bin/true"}
	_, _, err = c.validate()
	require.ErrorIs(t, err, ErrWorkspace)
	c.PrivatePaths = nil
	c.WorkDir = c.DataDir
	_, _, err = c.validate()
	require.ErrorIs(t, err, ErrWorkspace)
}

func TestProtectedInputIsScopedAndUnique(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux backend")
	}
	c := testConfig(t)
	_, root, err := c.validate()
	require.NoError(t, err)
	path, err := c.StoreInput("../outside/report.md", []byte("first"))
	require.NoError(t, err)
	require.Equal(t, Home, filepath.Dir(path))
	require.True(t, strings.HasSuffix(path, "-report.md"))
	other, err := c.StoreInput("report.md", []byte("second"))
	require.NoError(t, err)
	require.NotEqual(t, other, path)
	original, err := os.ReadFile(filepath.Join(root, filepath.Base(path)))
	require.NoError(t, err)
	require.Equal(t, "first", string(original))
	c.Scope = "different"
	_, separate, err := c.validate()
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(separate, filepath.Base(path)))
	require.NoDirExists(t, filepath.Join(c.WorkDir, ".cc-connect"))
}

func TestIsolationUnavailableNeverStartsUnsandboxed(t *testing.T) {
	c := testConfig(t)
	t.Setenv("PATH", t.TempDir())
	p, err := Prepare(context.Background(), c)
	require.Nil(t, p)
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestRealWorkspaceIsolation(t *testing.T) {
	if os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("requires bubblewrap and user namespaces")
	}
	c := testConfig(t)
	t.Setenv("GUARD_FIXTURE", "inherited-fake-key")
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(c.DataDir, "private"), []byte("private fixture"), 0600))
	require.NoError(t, os.Symlink(filepath.Join(c.DataDir, "private"), filepath.Join(c.WorkDir, "outside")))
	for _, dir := range []string{".cc-connect", ".codex", ".claude"} {
		require.NoError(t, os.Mkdir(filepath.Join(c.WorkDir, dir), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(c.WorkDir, dir, "fixture"), []byte("private fixture"), 0600))
	}
	for _, protocol := range []Protocol{Responses, Messages} {
		c.Endpoint.Protocol = protocol
		if protocol == Messages {
			c.DataDir = filepath.Join(c.WorkDir, ".cc-connect")
			c.PrivatePaths = []string{filepath.Join(c.DataDir, "fixture")}
		}
		p, err := Prepare(context.Background(), c)
		require.NoError(t, err)
		ctx := WithProcess(context.Background(), p)
		input, err := p.StoreInput("report.txt", []byte("current"))
		require.NoError(t, err)
		cmd := exec.CommandContext(ctx, "/bin/sh", "-ec", `test -z "$GUARD_FIXTURE"
test "$(cat "$1")" = current
test -z "$INJECTED"
test -z "$CC_SESSION_KEY"
test ! -r outside
test ! -r .cc-connect/fixture
test ! -r .codex/fixture
test ! -r .claude/fixture
test -n "$CC_PROTECTED_API_TOKEN$ANTHROPIC_AUTH_TOKEN"
test "$HOME" = /run/cc-home
echo hello > visible
echo saved > "$HOME"/session`, "shell", input)
		cmd.Dir = c.WorkDir
		cmd.Env = []string{"INJECTED=arbitrary-fixture"}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		require.NoError(t, Start(ctx, cmd))
		require.NoError(t, cmd.Wait(), stderr.String())
		p.Close()
		require.NotContains(t, strings.Join(cmd.Args, " "), p.token)
		require.NotContains(t, strings.Join(cmd.Env, " "), c.Endpoint.Key)
		data, err := os.ReadFile(filepath.Join(c.WorkDir, "visible"))
		require.NoError(t, err)
		require.Equal(t, "hello\n", string(data))
	}
}
