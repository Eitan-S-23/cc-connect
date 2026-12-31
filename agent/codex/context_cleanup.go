package codex

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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

func closeContextResource(resource io.Closer) {
	if err := resource.Close(); err != nil {
		slog.Warn("close context-maintenance resource", "error", err)
	}
}

func closeContextProjection(projection *contextProjection) {
	if err := projection.close(); err != nil {
		slog.Warn("close native history projection", "error", err)
	}
}

func (a *Agent) AnalyzeSessionContext(ctx context.Context, id string) (core.ContextCleanupPlan, error) {
	a.mu.RLock()
	home := resolveCodexHomeDir(a.codexHome)
	work := a.workDir
	a.mu.RUnlock()
	if work != "" {
		if _, err := originalThreadProvider(home, work, id); err != nil {
			return core.ContextCleanupPlan{}, fmt.Errorf("%w: %v", core.ErrSessionResumeUnsafe, err)
		}
	}
	return analyzeCodexContext(ctx, home, id)
}

func (a *Agent) CleanSessionContext(ctx context.Context, id, revision string) (core.ContextCleanupResult, error) {
	if !a.encryptedCleanupMu.TryLock() {
		return core.ContextCleanupResult{}, fmt.Errorf("another native-history repair is in progress")
	}
	defer a.encryptedCleanupMu.Unlock()
	a.mu.RLock()
	home := resolveCodexHomeDir(a.codexHome)
	work := a.workDir
	a.mu.RUnlock()
	if work != "" {
		if _, err := originalThreadProvider(home, work, id); err != nil {
			return core.ContextCleanupResult{}, fmt.Errorf("%w: %v", core.ErrSessionResumeUnsafe, err)
		}
	}
	return cleanCodexContext(ctx, home, id, revision)
}

func openContextCleanupRoot(home, id string) (*os.Root, string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || len(id) != 36 {
		return nil, "", fmt.Errorf("context maintenance requires a complete native UUID")
	}
	return openEncryptedCleanupRoot(home, id)
}

func readContextRollout(ctx context.Context, file *os.File) ([]byte, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxEncryptedCleanupBytes {
		return nil, nil, fmt.Errorf("native history is not regular or exceeds 128 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxEncryptedCleanupBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, nil, fmt.Errorf("native history changed while reading")
	}
	return data, info, nil
}

func rejectSharedContextHistory(ctx context.Context, root *os.Root, id string) error {
	matches, err := filepath.Glob(filepath.Join(root.Name(), "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil {
		return err
	}
	for _, match := range matches {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.HasSuffix(filepath.Base(match), id+".jsonl") {
			continue
		}
		if err := validateEncryptedCleanupPath(root.Name(), match); err != nil {
			return err
		}
		name, err := filepath.Rel(root.Name(), match)
		if err != nil {
			return err
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			closeContextResource(file)
			return fmt.Errorf("cannot verify native history reference file type")
		}
		if info.Size() == 0 {
			// An empty file contains no existing parent-history reference.
			closeContextResource(file)
			continue
		}
		var header struct {
			Type    string
			Payload struct {
				ID          string
				HistoryBase *recoveryBase `json:"history_base"`
			}
		}
		decodeErr := json.NewDecoder(io.LimitReader(file, 1024*1024)).Decode(&header)
		closeErr := file.Close()
		if decodeErr != nil || closeErr != nil {
			return fmt.Errorf("cannot verify whether native history is shared")
		}
		if header.Type == "session_meta" && header.Payload.ID != id && header.Payload.HistoryBase != nil && header.Payload.HistoryBase.ThreadID == id {
			return fmt.Errorf("another native thread references this history; use /compress rather than in-place cleanup")
		}
	}
	return nil
}

func analyzeCodexContext(ctx context.Context, home, id string) (core.ContextCleanupPlan, error) {
	return analyzeCodexContextWithBuilder(ctx, home, id, buildContextCleanup)
}

type contextCleanupBuilder func(context.Context, []byte, string) (contextHistoryCandidate, error)

func analyzeCodexContextWithBuilder(ctx context.Context, home, id string, build contextCleanupBuilder) (core.ContextCleanupPlan, error) {
	if err := reconcileContextRepair(ctx, home, id, false); err != nil {
		return core.ContextCleanupPlan{}, err
	}
	root, name, err := openContextCleanupRoot(home, id)
	if err != nil {
		return core.ContextCleanupPlan{}, err
	}
	defer closeContextResource(root)
	file, err := root.Open(name)
	if err != nil {
		return core.ContextCleanupPlan{}, err
	}
	data, _, readErr := readContextRollout(ctx, file)
	err = errors.Join(readErr, file.Close())
	if err != nil {
		return core.ContextCleanupPlan{}, err
	}
	candidate, err := build(ctx, data, id)
	if err != nil {
		return core.ContextCleanupPlan{}, err
	}
	if err := rejectSharedContextHistory(ctx, root, id); err != nil {
		return core.ContextCleanupPlan{}, err
	}
	projection, err := openContextProjection(ctx, root, id, candidate, len(data), false)
	if err != nil {
		return core.ContextCleanupPlan{}, err
	}
	defer closeContextProjection(projection)
	candidate.plan.ProjectionUpdates = len(projection.edits)
	candidate.plan.Revision = contextCleanupRevision(data, projection)
	return candidate.plan, nil
}

// A separate rooted replacement reports whether rename occurred, so even a
// read-back, sync or SQLite commit failure can restore the original rollout.
func replaceContextRollout(ctx context.Context, root *os.Root, name string, source *os.File, info os.FileInfo, original, updated []byte) (bool, error) {
	temp, temporary, err := newEncryptedCleanupFile(root, filepath.Dir(name), ".cc-connect-context-cleanup-")
	if err != nil {
		return false, err
	}
	defer func() {
		if err := root.Remove(temporary); err != nil && !os.IsNotExist(err) {
			slog.Warn("remove context-cleanup temporary", "error", err)
		}
	}()
	if err := preserveEncryptedCleanupPermissions(temp, info); err != nil {
		_ = temp.Close()
		return false, err
	}
	if err := writeEncryptedCleanupFile(temp, updated); err != nil {
		return false, err
	}
	if err := checkEncryptedCleanupSnapshot(ctx, root, name, source, info, original); err != nil {
		return false, err
	}
	if err := root.Rename(temporary, name); err != nil {
		return false, err
	}
	if err := syncEncryptedCleanupDirectory(root, filepath.Dir(name)); err != nil {
		return true, err
	}
	file, err := root.Open(name)
	if err != nil {
		return true, err
	}
	verified, _, readErr := readContextRollout(ctx, file)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return true, err
	}
	if !bytes.Equal(verified, updated) {
		return true, fmt.Errorf("native history read-back failed")
	}
	return true, nil
}

func restoreContextRollout(root *os.Root, name string, original, updated []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	file, err := lockEncryptedCleanupFile(ctx, filepath.Join(root.Name(), name))
	if err != nil {
		return err
	}
	defer closeContextResource(file)
	data, info, err := readContextRollout(ctx, file)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, updated) {
		return fmt.Errorf("history changed after replacement; refuse to overwrite it during rollback")
	}
	_, err = replaceContextRollout(ctx, root, name, file, info, updated, original)
	return err
}

func cleanCodexContext(ctx context.Context, home, id, revision string) (result core.ContextCleanupResult, err error) {
	return cleanCodexContextWithHook(ctx, home, id, revision, nil)
}

func cleanCodexContextWithHook(ctx context.Context, home, id, revision string, afterReplace func() error) (result core.ContextCleanupResult, err error) {
	return cleanCodexContextWithBuilder(ctx, home, id, revision, buildContextCleanup, afterReplace)
}

func cleanCodexContextWithBuilder(ctx context.Context, home, id, revision string, build contextCleanupBuilder, afterReplace func() error) (result core.ContextCleanupResult, err error) {
	if err := reconcileContextRepair(ctx, home, id, true); err != nil {
		return result, err
	}
	root, name, err := openContextCleanupRoot(home, id)
	if err != nil {
		return result, err
	}
	defer closeContextResource(root)
	file, err := lockEncryptedCleanupFile(ctx, filepath.Join(root.Name(), name))
	if err != nil {
		return result, fmt.Errorf("native history is still in use: %w", err)
	}
	defer closeContextResource(file)
	original, info, err := readContextRollout(ctx, file)
	if err != nil || info.Mode().Perm()&0o222 == 0 {
		return result, fmt.Errorf("native history cannot be exclusively repaired: %w", errors.Join(err, os.ErrPermission))
	}
	bound, err := statEncryptedCleanupHistory(root, name)
	if err != nil || !os.SameFile(info, bound) {
		return result, fmt.Errorf("native history identity changed before cleanup")
	}
	candidate, err := build(ctx, original, id)
	if err != nil {
		return result, err
	}
	if err := rejectSharedContextHistory(ctx, root, id); err != nil {
		return result, err
	}
	projection, err := openContextProjection(ctx, root, id, candidate, len(original), true)
	if err != nil {
		return result, err
	}
	defer closeContextProjection(projection)
	candidate.plan.ProjectionUpdates = len(projection.edits)
	candidate.plan.Revision = contextCleanupRevision(original, projection)
	if revision == "" || revision != candidate.plan.Revision {
		return result, fmt.Errorf("history revision changed; analyze again before confirming")
	}
	result.ContextCleanupPlan = candidate.plan
	if bytes.Equal(original, candidate.updated) && len(projection.edits) == 0 {
		return result, nil
	}
	journal := contextRepairBackup{id, name, core.RecoveryContextDigest(string(original)), core.RecoveryContextDigest(string(candidate.updated)), contextProjectionHash(projection.items, projection.state), contextProjectionHash(projection.expectedItems(), projection.state), projection.items, projection.state}
	backupData, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return result, err
	}
	backupDirectory := encryptedBackupDirectory
	if candidate.retryMode {
		backupDirectory = core.RetryHistoryBackupDirectory(id)
		if err := validateEncryptedCleanupPath(root.Name(), filepath.Join(root.Name(), backupDirectory)); err != nil {
			return result, err
		}
		if err := core.CheckRetryHistoryBackupBudget(root, backupDirectory, int64(len(original))+int64(len(backupData))+256, candidate.retryBudget); err != nil {
			return result, err
		}
	}
	backup, err := backupEncryptedHistoryInDirectory(ctx, root, name, original, backupDirectory)
	if err != nil {
		return result, fmt.Errorf("backup failed; history is unchanged: %w", err)
	}
	result.BackupPath = filepath.Join(root.Name(), backup)
	backupFile, err := root.OpenFile(backup+".projection.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return result, err
	}
	if err := writeEncryptedCleanupFile(backupFile, backupData); err != nil {
		return result, fmt.Errorf("projection backup failed; history is unchanged: %w", err)
	}
	replaced, commitAttempted, restored := false, false, false
	defer func() {
		settled := err == nil
		if err != nil && (!replaced || restored) && !commitAttempted {
			if projection.tx != nil {
				rollbackErr := projection.tx.Rollback()
				settled = rollbackErr == nil || errors.Is(rollbackErr, sql.ErrTxDone)
			} else {
				settled = true
			}
		}
		if settled {
			status := "committed"
			if err != nil {
				status = "rolled-back"
			}
			if receiptErr := contextRepairReceipt(root, backup, journal, status); receiptErr != nil {
				err = errors.Join(err, fmt.Errorf("cannot persist repair receipt; retain backup: %w", receiptErr))
			}
		}
	}()
	if err := projection.apply(ctx, id); err != nil {
		return result, err
	}
	replaced, err = replaceContextRollout(ctx, root, name, file, info, original, candidate.updated)
	if err == nil && afterReplace != nil {
		err = afterReplace()
	}
	if err == nil && projection.tx != nil {
		commitAttempted = true
		err = projection.tx.Commit()
	}
	if err != nil {
		if projection.tx != nil {
			_ = projection.tx.Rollback()
		}
		if replaced {
			if rollbackErr := restoreContextRollout(root, name, original, candidate.updated); rollbackErr != nil {
				return result, fmt.Errorf("repair failed (%v); rollout rollback also failed (%v); retain backup %s", err, rollbackErr, result.BackupPath)
			}
			restored = true
		}
		return result, fmt.Errorf("context repair failed and was rolled back: %w", err)
	}
	return result, nil
}

var _ core.SessionContextCleaner = (*Agent)(nil)
