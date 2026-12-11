package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type releaseCommandUpdateService interface{ AlignCommand(string) error }

func standaloneCommandPath(running, goos string) (string, error) {
	if goos != "windows" || !strings.EqualFold(filepath.Base(running), "cc-connect-daemon.exe") || isNpmExecutable(running) {
		return "", fmt.Errorf("command alignment requires the standalone Windows daemon")
	}
	target := filepath.Join(filepath.Dir(running), "cc-connect.exe")
	if err := CheckUpdatePath(target); err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("existing standalone command is unavailable")
	}
	return target, nil
}

// This explicit robot command uses the exact service Release and the ordinary
// checksum/architecture/transaction guards. It never modifies an npm package.
func (c ReleaseUpdateClient) AlignCommand(current string) error {
	if !updateMu.TryLock() {
		return fmt.Errorf("another update is already running")
	}
	defer updateMu.Unlock()
	if updateInstalled {
		return fmt.Errorf("restart into the installed update before aligning the command")
	}
	running, err := updateExecutablePath()
	if err != nil {
		return err
	}
	target, err := standaloneCommandPath(running, runtime.GOOS)
	if err != nil {
		return err
	}
	u, err := c.updater()
	if err != nil {
		return err
	}
	tag := current
	if u.fork() && !strings.HasPrefix(tag, "fork-") {
		tag = "fork-" + tag
	}
	binary, err := u.verifiedBinary(tag, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	return alignVerifiedCommand(target, binary, tag, func(target string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, target, "--version")
		out, err := command.Output()
		if err != nil || !strings.Contains(string(out), "cc-connect "+strings.TrimPrefix(tag, "fork-")+"\n") && !strings.Contains(string(out), "cc-connect "+strings.TrimPrefix(tag, "fork-")+"\r\n") {
			return fmt.Errorf("updated command did not report the expected released version")
		}
		return nil
	})
}

func alignVerifiedCommand(target string, binary []byte, tag string, verify func(string) error) error {
	before, err := executableDigest(target)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(binary))
	if before == digest {
		return verify(target)
	}
	tx, err := InstallUpdateTransaction(target, binary, tag)
	if err != nil {
		return err
	}
	if err = verify(target); err != nil {
		if rollbackErr := RollbackUpdate(target); rollbackErr != nil {
			return fmt.Errorf("command verification failed: %v; command rollback failed: %w", err, rollbackErr)
		}
		return err
	}
	actual, err := executableDigest(target)
	if err != nil {
		return err
	}
	if actual != tx.SHA256 {
		return fmt.Errorf("command changed after version verification")
	}
	return ActivateUpdate(target, actual)
}
