package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRetryHistoryBackupBudgetRetainsExistingEvidence(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := checkRetryHistoryBackupBudget(root, "repair-backups", 100, 1000); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll("repair-backups", 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "repair-backups", "existing.jsonl")
	data := make([]byte, 950)
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkRetryHistoryBackupBudget(root, "repair-backups", 100, 1000); !errors.Is(err, ErrRetryHistoryBackupBudget) {
		t.Fatal("oversized backup was allowed", err)
	}
	after, err := os.ReadFile(name)
	if err != nil || len(after) != len(data) {
		t.Fatal("existing backup was deleted or overwritten")
	}
	if err := checkRetryHistoryBackupBudget(root, "repair-backups", 50, 1000); err != nil {
		t.Fatal("exact budget was refused", err)
	}
	if err := checkRetryHistoryBackupBudget(root, "repair-backups", 1001, 1000); !errors.Is(err, ErrRetryHistoryBackupBudget) {
		t.Fatal("single oversized backup allowed")
	}
}
