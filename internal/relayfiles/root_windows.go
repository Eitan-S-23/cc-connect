//go:build windows

package relayfiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// NtCreateFile resolves the entire relative path from a pinned directory handle
// with OBJ_DONT_REPARSE. Checking path strings before opening is insufficient:
// another process could replace an ancestor with a junction between the checks.
func OpenStrict(root, path string, directory bool) (*os.File, error) {
	if !filepath.IsLocal(path) || strings.Contains(path, ":") {
		return nil, errors.New("relay: root-relative path required")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	base, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	if filepath.Clean(path) == "." && directory {
		return base, nil
	}
	defer func() { _ = base.Close() }()
	name, err := windows.NewNTUnicodeString(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(base.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	options := uint32(windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT)
	if directory {
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_READ, &oa, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, options, 0, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	fail := func(err error) (*os.File, error) { _ = f.Close(); return nil, err }
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if directory && !info.IsDir() || !directory && !info.Mode().IsRegular() {
		return fail(errors.New("relay: regular files/directories required"))
	}
	var a, b windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(windows.Handle(base.Fd()), &a); err != nil {
		return fail(err)
	}
	if err = windows.GetFileInformationByHandle(h, &b); err != nil {
		return fail(err)
	}
	if a.VolumeSerialNumber != b.VolumeSerialNumber || b.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !directory && b.NumberOfLinks != 1 {
		return fail(errors.New("relay: hard link, reparse point or volume boundary"))
	}
	return f, nil
}
