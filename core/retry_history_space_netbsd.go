package core

import "golang.org/x/sys/unix"

func retryHistoryAvailableBytes(directory string) (uint64, error) {
	var stat unix.Statvfs_t
	if err := unix.Statvfs(directory, &stat); err != nil {
		return 0, err
	}
	return retryHistoryBlockBytes(int64(stat.Bavail), int64(stat.Frsize))
}
