package relayfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// PrepareInput copies and verifies an already fixed upload before admission.
// The directory is inside the target workdir so normal agent sandboxes can read
// it. No model/session reservation is held during this cross-device copy.
func (s *Store) PrepareInput(owner Owner, id, workdir string) error {
	if !filepath.IsAbs(workdir) {
		return errors.New("relay: target absolute working directory required for input")
	}
	meta, err := s.Info(owner, id)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workdir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	const folder = ".cc-connect-relay-inputs"
	if err = root.Mkdir(folder, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := root.Lstat(folder)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("relay: input staging directory must be a real directory")
	}
	path := filepath.Join(folder, id)
	dst, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		_ = dst.Close()
		if !complete {
			_ = root.Remove(path)
		}
	}()
	src, err := os.Open(s.path(id))
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(src, MaxFile+1))
	if err != nil {
		return err
	}
	if n != meta.Size || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return errors.New("relay: staged input changed")
	}
	if err = dst.Sync(); err != nil {
		return err
	}
	if err = dst.Close(); err != nil {
		return err
	}
	if err = syncDir(filepath.Join(workdir, folder)); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err = s.infoLocked(owner, id)
	if err != nil {
		return err
	}
	meta.PreparedPath = filepath.Join(workdir, path)
	if err = s.saveSnapshot(meta); err != nil {
		return err
	}
	complete = true
	return nil
}
