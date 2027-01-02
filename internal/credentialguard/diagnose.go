package credentialguard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Preserve the unavailable classification for callers that only need a
// fail-closed decision. Only ErrBwrapMissing can offer a package installation.
var (
	ErrPlatform          = fmt.Errorf("unsupported system: %w", ErrUnavailable)
	ErrNamespaces        = fmt.Errorf("namespace creation denied: %w", ErrUnavailable)
	ErrBwrapMissing      = fmt.Errorf("bwrap not found: %w", ErrUnavailable)
	ErrBwrapUnsafe       = fmt.Errorf("bwrap path or permissions rejected: %w", ErrUnavailable)
	ErrBwrapIncompatible = fmt.Errorf("bwrap file descriptor support not verified: %w", ErrUnavailable)
	ErrEntrypoint        = fmt.Errorf("isolated CLI version check failed: %w", ErrRuntime)
	ErrIsolation         = fmt.Errorf("read-only isolation probe failed: %w", ErrUnavailable)
)

func systemEnv() []string {
	return []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/", "LANG=C", "LC_ALL=C"}
}

func findRunner(work string) (string, error) {
	name, err := exec.LookPath("bwrap")
	if err != nil {
		if !errors.Is(err, exec.ErrNotFound) {
			return "", ErrBwrapUnsafe
		}
		// A package install cannot repair a hidden, broken or non-executable
		// system binary. Do not prompt to install it again.
		for _, candidate := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
			if _, err := os.Lstat(candidate); !os.IsNotExist(err) {
				return "", ErrBwrapUnsafe
			}
		}
		return "", ErrBwrapMissing
	}
	runner, err := canonical(name)
	if err != nil || work != "" && contains(work, runner) || !trustedRunner(runner) {
		return "", ErrBwrapUnsafe
	}
	return runner, nil
}

func probeRunner(ctx context.Context, work string) (string, error) {
	runner, err := findRunner(work)
	if err != nil {
		if errors.Is(err, ErrBwrapMissing) && !namespacesAvailable(ctx) {
			return "", ErrNamespaces
		}
		return "", err
	}
	// Verify all descriptor binding modes including the writable binding
	// that the read-only probe does not exercise.
	cmd := exec.CommandContext(ctx, runner, "--help")
	cmd.Dir, cmd.Env = "/", systemEnv()
	out, err := cmd.Output()
	if err != nil || !supportsFDBindings(string(out)) {
		return "", ErrBwrapIncompatible
	}
	return runner, nil
}

func supportsFDBindings(help string) bool {
	fields := strings.Fields(help)
	return slices.Contains(fields, "--bind-fd") && slices.Contains(fields, "--ro-bind-fd") && slices.Contains(fields, "--ro-bind-data")
}
