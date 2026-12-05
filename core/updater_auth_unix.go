//go:build !windows

package core

import "os"

func sealUpdateCredential(value []byte) ([]byte, error) { return value, nil }
func openUpdateCredential(value []byte) ([]byte, error) { return value, nil }
func protectUpdateCredentialPath(path string, directory bool) error {
	mode := os.FileMode(0o600)
	if directory {
		mode = 0o700
	}
	return os.Chmod(path, mode)
}
