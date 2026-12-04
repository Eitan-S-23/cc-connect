//go:build windows

package relaycert

// Windows flushes each bundle before replacing it; os.Rename uses MoveFileEx.
// Unlike Unix, directory handles do not support File.Sync. See Windows acceptance.
func syncDirectory(string) error { return nil }
