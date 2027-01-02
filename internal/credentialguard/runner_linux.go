//go:build linux

package credentialguard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// When bwrap is absent, check the kernel and container policy before offering
// an installation. Never change host sysctls to make this test pass.
func namespacesAvailable(ctx context.Context) bool {
	cmd := exec.CommandContext(ctx, "/usr/bin/true")
	cmd.Dir, cmd.Env = "/", systemEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Geteuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getegid(), Size: 1}},
	}
	return cmd.Run() == nil
}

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
