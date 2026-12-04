//go:build linux

package relayfiles

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func OpenStrict(root, path string, directory bool) (*os.File, error) {
	if filepath.IsAbs(path) || !filepath.IsLocal(path) {
		return nil, errors.New("relay: root-relative path required")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	// O_NONBLOCK prevents FIFO/device replacement from hanging validation.
	f, err := r.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) { _ = f.Close(); return nil, err }
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if directory && !info.IsDir() || !directory && !info.Mode().IsRegular() {
		return fail(errors.New("relay: only regular files/directories are shared"))
	}
	base, err := r.Open(".")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = base.Close() }()
	var a, b unix.Statx_t
	if err = unix.Statx(int(base.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID|unix.STATX_NLINK, &a); err != nil {
		return fail(err)
	}
	if err = unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID|unix.STATX_NLINK, &b); err != nil {
		return fail(err)
	}
	if a.Mask&unix.STATX_MNT_ID == 0 || b.Mask&unix.STATX_MNT_ID == 0 || a.Mnt_id != b.Mnt_id || a.Dev_major != b.Dev_major || a.Dev_minor != b.Dev_minor || !directory && b.Nlink != 1 {
		return fail(errors.New("relay: hard links or mount boundary not allowed"))
	}
	return f, nil
}
