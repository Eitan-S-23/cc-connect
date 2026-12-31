package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

type contextRepairBackup struct {
	Thread, Rollout, BeforeSHA256, AfterSHA256 string
	BeforeProjection, AfterProjection          string
	Items, ProjectionState                     []map[string]any
}

func contextRepairReceipt(root *os.Root, backup string, journal contextRepairBackup, status string) error {
	file, err := root.OpenFile(backup+".settled", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return writeEncryptedCleanupFile(file, []byte(journal.BeforeSHA256+"\n"+journal.AfterSHA256+"\n"+status+"\n"))
}

func readContextProjectionFingerprint(ctx context.Context, root *os.Root, id string) (string, error) {
	name := filepath.Join(root.Name(), contextProjectionDatabase)
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := validateEncryptedCleanupPath(root.Name(), name+suffix); err != nil {
			return "", err
		}
	}
	if _, err := root.Stat(contextProjectionDatabase); os.IsNotExist(err) {
		return contextProjectionHash(nil, nil), nil
	} else if err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", contextProjectionDSN(name, false))
	if err != nil {
		return "", err
	}
	defer closeContextResource(db)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			slog.Warn("close repair-journal read transaction", "error", err)
		}
	}()
	items, err := queryContextProjection(ctx, tx, "thread_items", id)
	if err != nil {
		return "", err
	}
	state, err := queryContextProjection(ctx, tx, "thread_history_projection_state", id)
	if err != nil {
		return "", err
	}
	return contextProjectionHash(items, state), nil
}

// A caught error rolls both stores back. A process crash between rename and
// commit cannot be atomic across JSONL and SQLite: reject mixed native history.
func reconcileContextRepair(ctx context.Context, home, id string, settle bool) error {
	root, name, err := openContextCleanupRoot(home, id)
	if err != nil {
		return err
	}
	defer closeContextResource(root)
	matches, err := filepath.Glob(filepath.Join(root.Name(), encryptedBackupDirectory, "*"+id+"*.jsonl.projection.json"))
	if err != nil {
		return err
	}
	retryDirectory := filepath.Join(root.Name(), core.RetryHistoryBackupDirectory(id))
	if err := validateEncryptedCleanupPath(root.Name(), retryDirectory); err != nil {
		return err
	}
	retryMatches, err := filepath.Glob(filepath.Join(retryDirectory, "*"+id+"*.jsonl.projection.json"))
	if err != nil {
		return err
	}
	matches = append(matches, retryMatches...)
	for _, match := range matches {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := validateEncryptedCleanupPath(root.Name(), match); err != nil {
			return err
		}
		if err := validateEncryptedCleanupPath(root.Name(), strings.TrimSuffix(match, ".projection.json")+".settled"); err != nil {
			return err
		}
		rel, err := filepath.Rel(root.Name(), match)
		if err != nil {
			return err
		}
		file, err := root.Open(rel)
		if err != nil {
			return err
		}
		var journal contextRepairBackup
		decodeErr := json.NewDecoder(file).Decode(&journal)
		closeErr := file.Close()
		if decodeErr != nil || closeErr != nil || journal.Thread != id || journal.Rollout != name || journal.BeforeProjection == "" || journal.AfterProjection == "" {
			return fmt.Errorf("invalid context repair journal; retain backup %s", match)
		}
		backup := strings.TrimSuffix(rel, ".projection.json")
		receipt, err := root.Open(backup + ".settled")
		if err == nil {
			var data [256]byte
			n, readErr := receipt.Read(data[:])
			closeErr := receipt.Close()
			prefix := journal.BeforeSHA256 + "\n" + journal.AfterSHA256 + "\n"
			status := strings.TrimSpace(strings.TrimPrefix(string(data[:n]), prefix))
			if readErr == nil && closeErr == nil && strings.HasPrefix(string(data[:n]), prefix) && (status == "committed" || status == "rolled-back" || status == "verified") {
				continue
			}
			return fmt.Errorf("invalid context repair receipt; retain backup %s", match)
		} else if !os.IsNotExist(err) {
			return err
		}
		history, err := root.Open(name)
		if err != nil {
			return err
		}
		data, _, readErr := readContextRollout(ctx, history)
		closeErr = history.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return err
		}
		fingerprint, err := readContextProjectionFingerprint(ctx, root, id)
		if err != nil {
			return err
		}
		digest := core.RecoveryContextDigest(string(data))
		consistent := digest == journal.BeforeSHA256 && fingerprint == journal.BeforeProjection || digest == journal.AfterSHA256 && fingerprint == journal.AfterProjection
		if !consistent {
			return fmt.Errorf("%w: interrupted context repair has inconsistent rollout/projection; restore backup %s before resuming", core.ErrSessionResumeUnsafe, filepath.Join(root.Name(), backup))
		}
		if settle {
			if err := contextRepairReceipt(root, backup, journal, "verified"); err != nil {
				return err
			}
		}
	}
	return nil
}
