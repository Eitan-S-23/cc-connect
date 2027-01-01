//go:build linux

package credentialguard

import (
	"os"
	"path/filepath"
	"syscall"
)

// A user-modifiable helper on PATH must never receive the session token.
func trustedRunner(name string) bool {
	for current := name; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 && (!info.IsDir() || info.Mode()&os.ModeSticky == 0) {
			return false
		}
		if current == name && (!info.Mode().IsRegular() || info.Mode()&os.ModeSetuid != 0) {
			return false
		}
		if current == "/" {
			return true
		}
	}
}
