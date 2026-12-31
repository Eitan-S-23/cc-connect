package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const RetryHistoryBackupBudgetBytes int64 = 512 << 20

var ErrRetryHistoryBackupBudget = errors.New("this thread's retry cleanup backup budget exceeded; retain history and existing backups")

func RetryHistoryBackupDirectory(id string) string {
	return filepath.Join("repair-backups", "retry-history", RecoveryContextDigest(id))
}

// Never prune recovery evidence to make space for an automatic operation.
func CheckRetryHistoryBackupBudget(root *os.Root, directory string, pendingBytes int64, override ...int64) error {
	budget := RetryHistoryBackupBudgetBytes
	if len(override) > 1 || len(override) == 1 && override[0] < 0 {
		return fmt.Errorf("invalid retry backup limit")
	}
	if len(override) == 1 && override[0] != 0 {
		budget = override[0]
	}
	if err := validateRetryHistoryBackupDirectory(root, directory); err != nil {
		return err
	}
	if err := checkRetryHistoryBackupBudget(root, directory, pendingBytes, budget); err != nil {
		return err
	}
	available, err := retryHistoryAvailableBytes(root.Name())
	if err != nil {
		return fmt.Errorf("read free space for retry backup: %w", err)
	}
	return checkRetryHistoryDiskSpace(available, pendingBytes)
}

func validateRetryHistoryBackupDirectory(root *os.Root, directory string) error {
	clean := filepath.Clean(directory)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return ErrSessionResumeUnsafe
	}
	var current string
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := root.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ErrSessionResumeUnsafe
		}
	}
	return nil
}

func checkRetryHistoryBackupBudget(root *os.Root, directory string, pendingBytes, budget int64) (result error) {
	if pendingBytes < 0 || pendingBytes > budget {
		return ErrRetryHistoryBackupBudget
	}
	file, err := root.Open(directory)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	remaining := budget - pendingBytes
	for {
		entries, err := file.ReadDir(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for _, entry := range entries {
			info, statErr := entry.Info()
			if statErr != nil {
				return statErr
			}
			if !info.Mode().IsRegular() || info.Size() > remaining {
				return ErrRetryHistoryBackupBudget
			}
			remaining -= info.Size()
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}
