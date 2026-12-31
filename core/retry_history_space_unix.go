//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package core

import "golang.org/x/sys/unix"

func retryHistoryAvailableBytes(directory string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(directory, &stat); err != nil {
		return 0, err
	}
	return retryHistoryBlockBytes(int64(stat.Bavail), int64(stat.Bsize))
}
