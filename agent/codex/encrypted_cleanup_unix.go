//go:build !windows

package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func lockEncryptedCleanupFile(ctx context.Context, path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	info, err := file.Stat()
	if err == nil {
		err = assertEncryptedCleanupNotOpen(ctx, file, info)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func assertEncryptedCleanupNotOpen(ctx context.Context, _ *os.File, info os.FileInfo) error {
	processes, err := os.ReadDir("/proc")
	if os.IsNotExist(err) {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	for _, process := range processes {
		if err := ctx.Err(); err != nil {
			return err
		}
		pid, err := strconv.Atoi(process.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", process.Name(), "fd")
		descriptors, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, descriptor := range descriptors {
			opened, err := os.Stat(filepath.Join(dir, descriptor.Name()))
			if err == nil && os.SameFile(info, opened) {
				return fmt.Errorf("history is still open in process %d", pid)
			}
		}
	}
	return nil
}

func validateEncryptedCleanupComponent(_ string) error { return nil }

func statEncryptedCleanupHistory(root *os.Root, name string) (os.FileInfo, error) {
	return root.Stat(name)
}

func preserveEncryptedCleanupPermissions(file *os.File, info os.FileInfo) error {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := file.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
			return err
		}
	}
	return file.Chmod(info.Mode().Perm())
}

func syncEncryptedCleanupDirectory(root *os.Root, dir string) error {
	file, err := root.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
