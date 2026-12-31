//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package core

import "fmt"

func retryHistoryAvailableBytes(string) (uint64, error) {
	return 0, fmt.Errorf("native retry cleanup free-space checks are unsupported on this platform")
}
