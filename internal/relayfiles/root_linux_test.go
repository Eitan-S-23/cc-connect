//go:build linux

package relayfiles

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func TestStrictReadRejectsFIFOAndConcurrentEscapes(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "secret"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(root, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenStrict(root, "fifo", false); err == nil {
		_ = f.Close()
		t.Fatal("FIFO accepted")
	}
	dir := filepath.Join(root, "item")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(dir, dir+".old")
			_ = os.Symlink(out, dir)
			_ = os.Remove(dir)
			_ = os.Rename(dir+".old", dir)
		}
	}()
	for n := 0; n < 300; n++ {
		b, _, err := Read(root, "item/secret", 0)
		if err == nil && string(b) != "inside" {
			t.Error("escaped", string(b))
			break
		}
	}
	close(stop)
	wg.Wait()
}
func TestStrictReadRejectsMountCrossing(t *testing.T) {
	// /proc is a distinct mount on Linux, so this exercises the boundary without
	// requiring CAP_SYS_ADMIN or changing any mounts on the host.
	if f, err := OpenStrict("/", "proc/version", false); err == nil {
		_ = f.Close()
		t.Fatal("cross-mount read accepted")
	}
}
