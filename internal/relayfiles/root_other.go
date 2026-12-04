//go:build !linux && !windows

package relayfiles

import (
	"errors"
	"os"
)

// Fail closed on systems where strict link/mount validation is not implemented.
func OpenStrict(root, path string, directory bool) (*os.File, error) {
	return nil, errors.New("relay: strict file sharing is supported on Linux and Windows only")
}
