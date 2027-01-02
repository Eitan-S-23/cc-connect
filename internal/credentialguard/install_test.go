package credentialguard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProtectionPackageManagersUseFixedCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("APT_CONFIG", "project-option")
	t.Setenv("GUARD_FIXTURE", "private")
	t.Setenv("PYTHONPATH", "user-path")
	for _, path := range []string{"/usr/bin/apt-get", "/usr/bin/dnf", "/usr/bin/yum", "/sbin/apk", "/usr/bin/pacman", "/usr/bin/zypper"} {
		m, err := selectManager("linux", 0, func(candidate string) bool { return candidate == path })
		require.NoError(t, err)
		cmd := m.command(context.Background())
		require.Equal(t, path, cmd.Path)
		require.Equal(t, "/", cmd.Dir)
		require.Nil(t, cmd.Stdin)
		require.Nil(t, cmd.Stdout)
		require.Nil(t, cmd.Stderr)
		require.Equal(t, "bubblewrap", cmd.Args[len(cmd.Args)-1])
		require.Equal(t, []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/", "LANG=C", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}, cmd.Env)
		if filepath.Base(path) == "apt-get" {
			require.Contains(t, cmd.Args, "--no-remove")
			require.Contains(t, cmd.Args, "--no-upgrade")
		}
	}
	for _, tc := range []struct {
		system string
		uid    int
		want   error
	}{{"windows", 0, ErrPlatform}, {"darwin", 0, ErrPlatform}, {"linux", 1000, ErrInstallPermission}, {"linux", 0, ErrPackageManager}} {
		_, err := selectManager(tc.system, tc.uid, func(string) bool { return false })
		require.ErrorIs(t, err, tc.want)
	}
}

func TestProtectionProbeRequiresAllBindings(t *testing.T) {
	require.True(t, supportsFDBindings("  --bind-fd FD DEST\n  --ro-bind-fd FD DEST\n  --ro-bind-data FD DEST"))
	for _, help := range []string{"", "bubblewrap 0.12.0", "--bind-fd", "--ro-bind-fd", "--bind-fd --ro-bind-fd-alt", "--bind-fd --ro-bind-fd", "--bind-fd --ro-bind-data", "--ro-bind-fd --ro-bind-data"} {
		require.False(t, supportsFDBindings(help))
	}
}

func TestProtectionRejectsUnsafeBwrapBeforeRunningHelp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux runner checks")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "bwrap")
	marker := filepath.Join(dir, "ran")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := probeRunner(context.Background(), dir)
	require.ErrorIs(t, err, ErrBwrapUnsafe)
	require.ErrorIs(t, err, ErrUnavailable)
	require.NoFileExists(t, marker)
	require.NoError(t, os.Chmod(binary, 0777))
	require.False(t, trustedManager(binary))
	_, err = probeRunner(context.Background(), t.TempDir())
	require.ErrorIs(t, err, ErrBwrapUnsafe)
	require.NoFileExists(t, marker)
}

func TestProtectionLinuxNamespaceProbe(t *testing.T) {
	if os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("requires Linux user namespaces")
	}
	require.True(t, namespacesAvailable(context.Background()))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, namespacesAvailable(ctx))
	// Reproduce the missing helper on hosts without a system installation.
	t.Setenv("PATH", t.TempDir())
	_, err := probeRunner(context.Background(), t.TempDir())
	if !errors.Is(err, ErrBwrapUnsafe) {
		require.ErrorIs(t, err, ErrBwrapMissing)
		_, err = probeRunner(ctx, t.TempDir())
		require.ErrorIs(t, err, ErrNamespaces)
	}
}
