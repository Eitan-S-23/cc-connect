package core

import "errors"

var (
	ErrRetryHistorySuccessUnconfirmed = errors.New("retry cleanup could not verify the exact successful native turn")
	ErrRetryHistoryDiskSpace          = errors.New("retry cleanup has insufficient free disk space for backup and rollback")
)
