package core

import (
	"errors"
	"io"
	"os"
)

const RetryHistoryBackupBudgetBytes int64 = 512 << 20

var ErrRetryHistoryBackupBudget = errors.New("automatic retry cleanup backup budget exceeded; retain history and existing backups")

// Never prune recovery evidence to make space for an automatic operation.
func CheckRetryHistoryBackupBudget(root *os.Root, directory string, pendingBytes int64) error {
	return checkRetryHistoryBackupBudget(root, directory, pendingBytes, RetryHistoryBackupBudgetBytes)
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
