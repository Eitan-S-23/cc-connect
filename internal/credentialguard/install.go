package credentialguard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

var (
	ErrInstallPermission = errors.New("system package installation requires root")
	ErrPackageManager    = errors.New("no supported trusted package manager")
	ErrInstallFailed     = errors.New("bubblewrap installation failed")
)

// Installer accepts no package name, shell command, options or executable from
// the chat, provider, project or daemon environment.
type Installer struct{}

type packageManager struct {
	path string
	args []string
}

var managers = []packageManager{
	{"/usr/bin/apt-get", []string{"-y", "--no-remove", "--no-install-recommends", "--no-upgrade", "install", "bubblewrap"}},
	{"/usr/bin/dnf", []string{"-y", "install", "bubblewrap"}},
	{"/usr/bin/yum", []string{"-y", "install", "bubblewrap"}},
	{"/sbin/apk", []string{"add", "--no-cache", "bubblewrap"}},
	{"/usr/bin/pacman", []string{"-S", "--needed", "--noconfirm", "bubblewrap"}},
	{"/usr/bin/zypper", []string{"--non-interactive", "install", "--no-recommends", "bubblewrap"}},
}

func trustedManager(path string) bool {
	real, err := canonical(path)
	if err != nil || !trustedRunner(real) {
		return false
	}
	info, err := os.Stat(real)
	return err == nil && info.Mode().Perm()&0111 != 0
}

func selectManager(system string, uid int, trusted func(string) bool) (packageManager, error) {
	if system != "linux" {
		return packageManager{}, ErrPlatform
	}
	if uid != 0 {
		return packageManager{}, ErrInstallPermission
	}
	for _, m := range managers {
		if trusted(m.path) {
			return m, nil
		}
	}
	return packageManager{}, ErrPackageManager
}

func (Installer) Manager() (string, error) {
	m, err := selectManager(runtime.GOOS, os.Geteuid(), trustedManager)
	if err != nil {
		return "", err
	}
	return filepath.Base(m.path), nil
}

func (m packageManager) command(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, m.path, m.args...)
	cmd.Dir = "/"
	cmd.Env = append(systemEnv(), "DEBIAN_FRONTEND=noninteractive")
	// Allow the package manager to tidy its transaction on shutdown before
	// os/exec enforces the hard deadline.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

func (Installer) Install(ctx context.Context, expected string) error {
	m, err := selectManager(runtime.GOOS, os.Geteuid(), trustedManager)
	if err != nil {
		return err
	}
	if filepath.Base(m.path) != expected {
		return ErrPackageManager
	}
	// A different project or the system administrator might have fixed the
	// dependency while this card was open. Never upgrade or replace a runner.
	if _, err := findRunner(""); !errors.Is(err, ErrBwrapMissing) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	// Package manager diagnostics can contain private repository URLs.
	// Discard both streams and expose only the result classification.
	if err := m.command(ctx).Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrInstallFailed
	}
	return nil
}
