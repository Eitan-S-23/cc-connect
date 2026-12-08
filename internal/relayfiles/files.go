// Package relayfiles implements bounded immutable transfer snapshots and strict
// root-relative read access. It does not sandbox the target agent's OS account.
package relayfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const MaxFile = 64 << 20
const MaxTotal = 256 << 20
const ChunkSize = 48 << 10
const MaxFiles = 32

type Owner struct{ Node, Source, Target, Scope string }
type Snapshot struct {
	PreparedPath string `json:"prepared_path,omitempty"`
	relaytask.File
	Owner   Owner
	Task    string
	Expires time.Time
}
type upload struct {
	sealing bool
	owner   Owner
	file    relaytask.File
	offset  int64
	expires time.Time
}
type Store struct {
	mu      sync.Mutex
	dir     string
	uploads map[string]*upload
}

func New(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("relay: persistent file directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, uploads: map[string]*upload{}}, nil
}
func SafeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(":<>\"|?*", r) {
			return '_'
		}
		return r
	}, name)
	if name == "." || name == ".." || name == "" {
		name = "file"
	}
	if len(name) > 160 {
		name = "file"
	}
	return name
}
func idOK(id string) bool              { b, err := hex.DecodeString(id); return err == nil && len(b) == 24 }
func (s *Store) path(id string) string { return filepath.Join(s.dir, id) }

func (s *Store) totalLocked() (int64, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	if len(entries) > 4096 {
		return 0, errors.New("relay: retained file count limit reached")
	}
	var total int64
	for _, e := range entries {
		if !e.IsDir() {
			info, err := e.Info()
			if err != nil {
				return 0, err
			}
			total += info.Size()
		}
	}
	return total, nil
}

func (s *Store) Begin(owner Owner, file relaytask.File) (string, error) {
	if file.Size < 0 || file.Size > MaxFile || len(file.SHA256) != 64 {
		return "", errors.New("relay: file size/digest invalid")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.uploads) >= 4 {
		return "", errors.New("relay: upload concurrency limit")
	}
	total, err := s.totalLocked()
	if err != nil {
		return "", err
	}
	reserved := int64(0)
	for _, u := range s.uploads {
		reserved += u.file.Size - u.offset
	}
	if total+reserved+file.Size > MaxTotal {
		return "", errors.New("relay: file quota exceeded")
	}
	id := relaytask.NewID()
	f, err := os.OpenFile(s.path(id)+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	file.ID = id
	file.Name = SafeName(file.Name)
	s.uploads[id] = &upload{owner: owner, file: file, expires: time.Now().Add(30 * time.Minute)}
	return id, nil
}
func (s *Store) Write(owner Owner, id string, offset int64, data []byte) error {
	if len(data) > ChunkSize || len(data) == 0 {
		return errors.New("relay: invalid file chunk")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u == nil || u.sealing || u.owner != owner || time.Now().After(u.expires) || offset != u.offset || offset+int64(len(data)) > u.file.Size {
		return errors.New("relay: invalid upload offset or owner")
	}
	f, err := os.OpenFile(s.path(id)+".part", os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err = f.WriteAt(data, offset); err != nil {
		return err
	}
	u.offset += int64(len(data))
	return nil
}

func (s *Store) Seal(owner Owner, id string) (Snapshot, error) {
	s.mu.Lock()
	u := s.uploads[id]
	if u == nil || u.sealing || u.owner != owner || u.offset != u.file.Size || time.Now().After(u.expires) {
		s.mu.Unlock()
		return Snapshot{}, errors.New("relay: incomplete upload")
	}
	u.sealing = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); u.sealing = false; s.mu.Unlock() }()
	f, err := os.OpenFile(s.path(id)+".part", os.O_RDWR, 0600)
	if err != nil {
		return Snapshot{}, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if err == nil {
		err = f.Sync()
	}
	_ = f.Close()
	if err != nil {
		return Snapshot{}, err
	}
	if hex.EncodeToString(h.Sum(nil)) != u.file.SHA256 {
		return Snapshot{}, errors.New("relay: file digest mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = os.Rename(s.path(id)+".part", s.path(id)); err != nil {
		return Snapshot{}, err
	}
	if err = syncDir(s.dir); err != nil {
		return Snapshot{}, err
	}
	snapshot := Snapshot{File: u.file, Owner: owner, Expires: u.expires}
	if err = s.saveSnapshot(snapshot); err != nil {
		return Snapshot{}, err
	}
	delete(s.uploads, id)
	return snapshot, nil
}

func (s *Store) saveSnapshot(snapshot Snapshot) error {
	b, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.path(snapshot.ID)+".json.tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	_ = f.Close()
	if err != nil {
		return err
	}
	if err = os.Rename(s.path(snapshot.ID)+".json.tmp", s.path(snapshot.ID)+".json"); err != nil {
		return err
	}
	return syncDir(s.dir)
}
func (s *Store) infoLocked(owner Owner, id string) (Snapshot, error) {
	if !idOK(id) {
		return Snapshot{}, errors.New("relay: invalid file ID")
	}
	b, err := os.ReadFile(s.path(id) + ".json")
	if err != nil {
		return Snapshot{}, err
	}
	var meta Snapshot
	if err = json.Unmarshal(b, &meta); err != nil {
		return meta, err
	}
	if meta.Owner != owner {
		return Snapshot{}, errors.New("relay: file handle is not authorized for this project and share")
	}
	if time.Now().After(meta.Expires) {
		return Snapshot{}, errors.New("relay: file handle expired; open the shared file again and verify its SHA-256 before resuming")
	}
	return meta, nil
}
func (s *Store) Info(owner Owner, id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked(owner, id)
}

// Pin only updates small metadata. All hashing and copying happened before
// admission. Bytes are flushed before metadata; database references come last.
func (s *Store) Pin(owner Owner, task string, files []relaytask.File) ([]string, error) {
	if len(files) > MaxFiles {
		return nil, errors.New("relay: too many task inputs")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var snapshots []Snapshot
	for _, f := range files {
		meta, err := s.infoLocked(owner, f.ID)
		if err != nil {
			return nil, err
		}
		if meta.File != f || meta.Task != "" && meta.Task != task {
			return nil, errors.New("relay: input identity mismatch")
		}
		info, err := os.Stat(s.path(f.ID))
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			return nil, errors.New("relay: missing input bytes")
		}
		snapshots = append(snapshots, meta)
	}
	var paths []string
	for _, meta := range snapshots {
		meta.Task = task
		meta.Expires = time.Now().Add(7 * 24 * time.Hour)
		if err := s.saveSnapshot(meta); err != nil {
			return nil, err
		}
		path := s.path(meta.ID)
		if meta.PreparedPath != "" {
			path = meta.PreparedPath
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() != meta.Size {
				return nil, errors.New("relay: prepared input missing")
			}
		}
		paths = append(paths, path)
	}
	return paths, nil
}
func (s *Store) Read(owner Owner, id string, offset int64) ([]byte, error) {
	return s.readRange(owner, id, offset, -1)
}

// ReadRange returns exactly length bytes, including an explicitly empty range.
// Read retains the legacy single-chunk behavior when no length is supplied.
func (s *Store) ReadRange(owner Owner, id string, offset, length int64) ([]byte, error) {
	if length < 0 || length > ChunkSize {
		return nil, errors.New("relay: length must be between 0 and 49152 bytes per request")
	}
	return s.readRange(owner, id, offset, length)
}

func (s *Store) readRange(owner Owner, id string, offset, length int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := s.infoLocked(owner, id)
	if err != nil {
		return nil, err
	}
	if offset < 0 || offset > meta.Size {
		return nil, errors.New("relay: invalid offset")
	}
	if length < 0 {
		length = min(int64(ChunkSize), meta.Size-offset)
	}
	if length > meta.Size-offset {
		return nil, errors.New("relay: requested range extends beyond the file; inspect its size with share info")
	}
	f, err := os.Open(s.path(id))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, length)
	n, err := f.ReadAt(b, offset)
	if err != nil || n != len(b) {
		return nil, errors.New("relay: fixed snapshot truncated or unreadable")
	}
	return b, nil
}
func (s *Store) Snapshot(owner Owner, path string) (Snapshot, error) {
	return s.SnapshotRoot(owner, filepath.Dir(path), filepath.Base(path))
}
func (s *Store) SnapshotRoot(owner Owner, root, path string) (Snapshot, error) {
	f, err := OpenStrict(root, path, false)
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil {
		return Snapshot{}, err
	}
	if before.Size() > MaxFile {
		return Snapshot{}, errors.New("relay: file too large")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxFile+1))
	if err != nil || n > MaxFile {
		return Snapshot{}, errors.New("relay: file read failed or exceeded limit")
	}
	after, err := f.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return Snapshot{}, errors.New("relay: file changed while reading")
	}
	id, err := s.Begin(owner, relaytask.File{Name: SafeName(path), Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	if err != nil {
		return Snapshot{}, err
	}
	defer s.Abort(owner, id)
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return Snapshot{}, err
	}
	buf := make([]byte, ChunkSize)
	var offset int64
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if err := s.Write(owner, id, offset, buf[:n]); err != nil {
				return Snapshot{}, err
			}
			offset += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Snapshot{}, err
		}
	}
	return s.Seal(owner, id)
}
func (s *Store) LocalPath(owner Owner, id string) (string, error) {
	if _, err := s.Info(owner, id); err != nil {
		return "", err
	}
	return s.path(id), nil
}

// GC removes abandoned .part files after 30 minutes, and expired fixed bytes.
// Active task pins extend retention before database admission references them.
func (s *Store) GC(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, u := range s.uploads {
		if !u.sealing && now.After(u.expires) {
			delete(s.uploads, id)
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if u := s.uploads[strings.TrimSuffix(e.Name(), ".part")]; u != nil && u.sealing {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if strings.HasSuffix(e.Name(), ".json") {
			b, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
			if err != nil {
				return err
			}
			var meta Snapshot
			if json.Unmarshal(b, &meta) != nil {
				return errors.New("relay: damaged file metadata")
			}
			if now.After(meta.Expires) {
				if meta.PreparedPath != "" {
					_ = os.Remove(meta.PreparedPath)
				}
				if err := os.Remove(s.path(meta.ID)); err != nil && !os.IsNotExist(err) {
					return err
				}
				if err := os.Remove(s.path(meta.ID) + ".json"); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		} else if now.Sub(info.ModTime()) > 30*time.Minute {
			id := strings.TrimSuffix(e.Name(), ".part")
			if _, err := os.Stat(s.path(id) + ".json"); os.IsNotExist(err) {
				if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
	}
	return nil
}

type Entry struct {
	Name      string
	Directory bool
	Size      int64
	Modified  time.Time
}

func List(root, path string) ([]Entry, error) {
	f, err := OpenStrict(root, path, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(257)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > 256 {
		return nil, errors.New("relay: directory entry limit exceeded")
	}
	var out []Entry
	for _, e := range entries {
		child, err := OpenStrict(root, filepath.Join(path, e.Name()), e.IsDir())
		if err != nil {
			continue
		}
		info, err := child.Stat()
		_ = child.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, Entry{Name: e.Name(), Directory: info.IsDir(), Size: info.Size(), Modified: info.ModTime()})
	}
	return out, nil
}
func Read(root, path string, offset int64) ([]byte, Entry, error) {
	f, err := OpenStrict(root, path, false)
	if err != nil {
		return nil, Entry{}, err
	}
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil {
		return nil, Entry{}, err
	}
	if offset < 0 || offset > before.Size() || before.Size() > MaxFile {
		return nil, Entry{}, errors.New("relay: read size or offset limit")
	}
	b := make([]byte, min(int64(ChunkSize), before.Size()-offset))
	_, err = f.ReadAt(b, offset)
	if err != nil && err != io.EOF {
		return nil, Entry{}, err
	}
	after, err := f.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, Entry{}, fmt.Errorf("relay: file changed during read")
	}
	return b, Entry{Name: SafeName(path), Size: before.Size(), Modified: before.ModTime()}, nil
}

// Abort only removes unfinished uploads; sealed bytes may already be referenced.
func (s *Store) Abort(owner Owner, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u == nil || u.owner != owner || u.sealing {
		return
	}
	delete(s.uploads, id)
	_ = os.Remove(s.path(id) + ".part")
}
