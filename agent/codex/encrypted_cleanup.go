package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

const maxEncryptedCleanupBytes = 128 * 1024 * 1024
const encryptedBackupDirectory = "repair-backups"

func (a *Agent) CleanSessionEncryptedContent(ctx context.Context, id string) (core.EncryptedContentCleanupResult, error) {
	if !a.encryptedCleanupMu.TryLock() {
		return core.EncryptedContentCleanupResult{}, fmt.Errorf("another encrypted-history cleanup is in progress")
	}
	defer a.encryptedCleanupMu.Unlock()
	a.mu.RLock()
	home := resolveCodexHomeDir(a.codexHome)
	a.mu.RUnlock()
	return cleanCodexEncryptedContent(ctx, home, id)
}

func cleanCodexEncryptedContent(ctx context.Context, home, id string) (result core.EncryptedContentCleanupResult, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	parsed, err := uuid.Parse(id)
	if err != nil || len(id) != 36 || parsed.String() != strings.ToLower(id) {
		return result, fmt.Errorf("cleanup requires a complete native thread UUID")
	}
	root, name, err := openEncryptedCleanupRoot(home, id)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	source, err := lockEncryptedCleanupFile(ctx, filepath.Join(root.Name(), name))
	if err != nil {
		return result, fmt.Errorf("history is not available for exclusive cleanup: %w", err)
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return result, fmt.Errorf("history must be a regular file")
	}
	if info.Size() > maxEncryptedCleanupBytes || info.Mode().Perm()&0o222 == 0 {
		return result, fmt.Errorf("history is read-only or exceeds the 128 MiB cleanup limit")
	}
	bound, err := statEncryptedCleanupHistory(root, name)
	if err != nil {
		return result, fmt.Errorf("cannot verify history identity: %w", err)
	}
	if !os.SameFile(info, bound) {
		return result, fmt.Errorf("history identity changed while opening it")
	}
	original, err := io.ReadAll(io.LimitReader(source, maxEncryptedCleanupBytes+1))
	if err != nil || int64(len(original)) != info.Size() {
		return result, fmt.Errorf("history changed or could not be read completely")
	}
	updated, removed, err := buildEncryptedCleanup(ctx, original, id)
	if err != nil || removed == 0 {
		return result, err
	}
	backup, err := backupEncryptedHistory(ctx, root, name, original)
	if err != nil {
		return result, fmt.Errorf("cannot back up history; original was not modified: %w", err)
	}
	result.BackupPath = filepath.Join(root.Name(), backup)
	if err := replaceEncryptedHistory(ctx, root, name, source, info, original, updated); err != nil {
		return result, err
	}
	result.Removed = removed
	return result, nil
}

func openEncryptedCleanupRoot(home, id string) (*os.Root, string, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return nil, "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, "", err
	}
	pattern := filepath.Join(abs, "sessions", "*", "*", "*", "rollout-*"+id+".jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) != 1 {
		return nil, "", fmt.Errorf("expected exactly one native rollout, found %d", len(matches))
	}
	for _, target := range []string{matches[0], filepath.Join(abs, encryptedBackupDirectory)} {
		if err := validateEncryptedCleanupPath(abs, target); err != nil {
			return nil, "", err
		}
	}
	name, err := filepath.Rel(abs, matches[0])
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(abs)
	return root, name, err
}

func validateEncryptedCleanupPath(home, target string) error {
	rel, err := filepath.Rel(home, target)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("cleanup output is outside the Codex home")
	}
	current := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cleanup refuses linked history or backup directories")
		}
		if err := validateEncryptedCleanupComponent(current); err != nil {
			return err
		}
	}
	return nil
}

func newEncryptedCleanupFile(root *os.Root, dir, prefix string) (*os.File, string, error) {
	for range 10 {
		name := filepath.Join(dir, prefix+uuid.NewString()+".jsonl")
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		return file, name, err
	}
	return nil, "", fmt.Errorf("cannot allocate a unique cleanup file")
}

func writeEncryptedCleanupFile(file *os.File, data []byte) error {
	_, writeErr := file.Write(data)
	var syncErr error
	if writeErr == nil {
		syncErr = file.Sync()
	}
	return errors.Join(writeErr, syncErr, file.Close())
}

func backupEncryptedHistory(ctx context.Context, root *os.Root, name string, original []byte) (string, error) {
	return backupEncryptedHistoryInDirectory(ctx, root, name, original, encryptedBackupDirectory)
}

func backupEncryptedHistoryInDirectory(ctx context.Context, root *os.Root, name string, original []byte, directory string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := root.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	prefix := strings.TrimSuffix(filepath.Base(name), ".jsonl") + "." + time.Now().UTC().Format("20060102-150405") + "."
	file, backup, err := newEncryptedCleanupFile(root, directory, prefix)
	if err != nil {
		return "", err
	}
	if err := writeEncryptedCleanupFile(file, original); err != nil {
		_ = root.Remove(backup)
		return "", err
	}
	return backup, nil
}

func replaceEncryptedHistory(ctx context.Context, root *os.Root, name string, source *os.File, info os.FileInfo, original, updated []byte) error {
	dir := filepath.Dir(name)
	temp, temporary, err := newEncryptedCleanupFile(root, dir, ".cc-connect-encrypted-cleanup-")
	if err != nil {
		return err
	}
	defer func() {
		if err := root.Remove(temporary); err != nil && !os.IsNotExist(err) {
			slog.Warn("remove encrypted-cleanup temporary file", "path", temporary, "error", err)
		}
	}()
	if err := preserveEncryptedCleanupPermissions(temp, info); err != nil {
		_ = temp.Close()
		return err
	}
	if err := writeEncryptedCleanupFile(temp, updated); err != nil {
		return err
	}
	// Rooted rename prevents escaping through a swapped symlink or junction.
	if err := checkEncryptedCleanupSnapshot(ctx, root, name, source, info, original); err != nil {
		return err
	}
	if err := root.Rename(temporary, name); err != nil {
		return err
	}
	if err := syncEncryptedCleanupDirectory(root, dir); err != nil {
		return err
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	verified, readErr := io.ReadAll(io.LimitReader(file, maxEncryptedCleanupBytes+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(verified, updated) {
		return fmt.Errorf("history read-back verification failed; retain the backup")
	}
	return nil
}

func checkEncryptedCleanupSnapshot(ctx context.Context, root *os.Root, name string, source *os.File, info os.FileInfo, original []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := statEncryptedCleanupHistory(root, name)
	if err != nil || !os.SameFile(info, current) || current.Size() != int64(len(original)) {
		return fmt.Errorf("history changed while preparing cleanup; original was not replaced")
	}
	if err := assertEncryptedCleanupNotOpen(ctx, source, info); err != nil {
		return err
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(source, maxEncryptedCleanupBytes+1))
	if err != nil || !bytes.Equal(data, original) {
		return fmt.Errorf("history contents changed while preparing cleanup; original was not replaced")
	}
	return nil
}

var _ core.SessionEncryptedContentCleaner = (*Agent)(nil)
