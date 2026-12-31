package core

import (
	"bytes"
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

func TestRetryHistoryBackupThreadIsolationAndConfiguredLimit(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	old := bytes.Repeat([]byte("x"), 2000)
	for _, directory := range []string{"repair-backups", RetryHistoryBackupDirectory("other-thread")} {
		if err := root.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, directory, "old.jsonl"), old, 0600); err != nil {
			t.Fatal(err)
		}
	}
	current := RetryHistoryBackupDirectory("current-thread")
	if err := CheckRetryHistoryBackupBudget(root, current, 100, 1000); err != nil {
		t.Fatal("unrelated thread/encrypted backups blocked this thread", err)
	}
	if err := root.MkdirAll(current, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, current, "existing.jsonl"), make([]byte, 950), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckRetryHistoryBackupBudget(root, current, 100, 1000); !errors.Is(err, ErrRetryHistoryBackupBudget) {
		t.Fatal("this thread's own limit was bypassed", err)
	}
	if err := CheckRetryHistoryBackupBudget(root, current, 100, 2000); err != nil {
		t.Fatal("configured larger thread limit was ignored", err)
	}
	for _, directory := range []string{"repair-backups", RetryHistoryBackupDirectory("other-thread")} {
		data, err := os.ReadFile(filepath.Join(dir, directory, "old.jsonl"))
		if err != nil || !bytes.Equal(old, data) {
			t.Fatal("another thread's backup was changed")
		}
	}
}

func TestRetryHistoryBackupRejectsLinkedScopeAndInsufficientDiskSpace(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := os.Mkdir(filepath.Join(dir, "other"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other"), filepath.Join(dir, "linked")); err != nil {
		t.Skip("symlink unavailable:", err)
	}
	if err := CheckRetryHistoryBackupBudget(root, "linked", 1); !errors.Is(err, ErrSessionResumeUnsafe) {
		t.Fatal("linked backup scope was accepted", err)
	}
}

func TestRetryHistoryDiskSpaceReservesBackupReplacementAndRollback(t *testing.T) {
	needed := retryHistoryDiskReserveBytes + 300
	if err := checkRetryHistoryDiskSpace(needed-1, 100); !errors.Is(err, ErrRetryHistoryDiskSpace) {
		t.Fatal("insufficient disk space was accepted")
	}
	if err := checkRetryHistoryDiskSpace(needed, 100); err != nil {
		t.Fatal("exact free-space reserve was refused", err)
	}
	if err := checkRetryHistoryDiskSpace(^uint64(0), -1); !errors.Is(err, ErrRetryHistoryDiskSpace) {
		t.Fatal("invalid reservation was accepted")
	}
}

func TestRetryHistoryDiskSpaceRejectsInvalidOrOverflowedBlockCounts(t *testing.T) {
	for _, counts := range [][2]int64{{-1, 4096}, {1, -1}, {1, 0}, {1<<63 - 1, 3}} {
		if _, err := retryHistoryBlockBytes(counts[0], counts[1]); err == nil {
			t.Fatalf("invalid free-space counts were accepted: %v", counts)
		}
	}
	for _, counts := range [][2]int64{{0, 4096}, {2, 4096}} {
		available, err := retryHistoryBlockBytes(counts[0], counts[1])
		if err != nil || available != uint64(counts[0])*uint64(counts[1]) {
			t.Fatalf("valid free-space counts were refused: %v: %v", counts, err)
		}
	}
}
