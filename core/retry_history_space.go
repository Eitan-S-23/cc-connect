package core

import "fmt"

const retryHistoryDiskReserveBytes uint64 = 64 << 20

func retryHistoryBlockBytes(blocks, blockSize int64) (uint64, error) {
	if blocks < 0 || blockSize <= 0 || uint64(blocks) > ^uint64(0)/uint64(blockSize) {
		return 0, fmt.Errorf("invalid native retry cleanup free-space block counts")
	}
	return uint64(blocks) * uint64(blockSize), nil
}

func checkRetryHistoryDiskSpace(available uint64, pending int64) error {
	// Reserve room for the backup, atomic replacement and rollback, not just
	// the final file size. Existing backups already count against free space.
	if pending < 0 || uint64(pending) > (^uint64(0)-retryHistoryDiskReserveBytes)/3 ||
		available < uint64(pending)*3+retryHistoryDiskReserveBytes {
		return ErrRetryHistoryDiskSpace
	}
	return nil
}
