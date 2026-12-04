package relayfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestSnapshotTransferOwnerPinAndDigest(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{Node: "node", Source: "a", Target: "b"}
	data := []byte("immutable bytes")
	hash := sha256.Sum256(data)
	file := relaytask.File{Name: "../../report.txt", Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:])}
	id, err := s.Begin(owner, file)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Write(Owner{Node: "other", Source: "a", Target: "b"}, id, 0, data); err == nil {
		t.Fatal("wrong owner")
	}
	if _, err = s.Seal(owner, id); err == nil {
		t.Fatal("incomplete upload")
	}
	if err = s.Write(owner, id, 0, data); err != nil {
		t.Fatal(err)
	}
	meta, err := s.Seal(owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "report.txt" {
		t.Fatal(meta)
	}
	paths, err := s.Pin(owner, "task", []relaytask.File{meta.File})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(paths[0])
	if err != nil || string(got) != string(data) {
		t.Fatal(string(got), err)
	}
	if _, err = s.Pin(owner, "other-task", []relaytask.File{meta.File}); err == nil {
		t.Fatal("staged bytes reused across tasks")
	}
	if err = s.GC(time.Now().Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Info(owner, id); err == nil {
		t.Fatal("expired file retained")
	}
}
func TestStrictRootTraversalSymlinkHardLinkAndReadOnly(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("strict sharing unavailable")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "visible"), []byte("public"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../secret", outside} {
		if f, err := OpenStrict(root, path, false); err == nil {
			_ = f.Close()
			t.Fatal("escaped root")
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if f, err := OpenStrict(root, "link", false); err == nil {
			_ = f.Close()
			t.Fatal("external symlink exposed")
		}
	}
	if err := os.Link(outside, filepath.Join(root, "hard")); err == nil {
		if f, err := OpenStrict(root, "hard", false); err == nil {
			_ = f.Close()
			t.Fatal("hardlink exposed")
		}
	}
	f, err := OpenStrict(root, "visible", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err = f.Write([]byte("mutate")); err == nil {
		t.Fatal("write permitted")
	}
}
