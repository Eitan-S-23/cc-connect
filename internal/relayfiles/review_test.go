package relayfiles

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func reviewStore(t *testing.T) (*Store, Owner) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s, Owner{Node: "reader-node", Source: "reader", Target: "owner", Scope: "share:code:version1"}
}

func TestReviewRangesHaveNoSharedCursorAndRejectChangedAuthorization(t *testing.T) {
	s, owner := reviewStore(t)
	meta, err := s.SnapshotBytes(owner, "binary", []byte{0, 1, 2, 3, 255})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for i := 0; i < 10; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			b, err := s.ReadRange(owner, meta.ID, 2, 2)
			if err != nil || string(b) != string([]byte{2, 3}) {
				t.Errorf("independent range = %v, %v", b, err)
			}
		}()
	}
	group.Wait()
	for _, span := range [][2]int64{{-1, 1}, {6, 0}, {4, 2}, {0, -1}, {0, ChunkSize + 1}} {
		if _, err := s.ReadRange(owner, meta.ID, span[0], span[1]); err == nil {
			t.Fatalf("invalid range accepted: %v", span)
		}
	}
	if b, err := s.ReadRange(owner, meta.ID, 5, 0); err != nil || len(b) != 0 {
		t.Fatal("empty EOF range", b, err)
	}
	owner.Scope = "share:code:version2"
	if _, err := s.Read(owner, meta.ID, 0); err == nil {
		t.Fatal("old snapshot accepted after share authorization changed")
	}
}

func TestReviewLargeTextRangeSearchAndPagination(t *testing.T) {
	s, owner := reviewStore(t)
	data := strings.Repeat("ordinary line with CRLF and bytes\r\n", 10000) + "needle first\r\nneedle second\nlast"
	meta, err := s.SnapshotBytes(owner, "large.txt", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.Text(context.Background(), owner, meta.ID, 10001, 10002, "")
	if err != nil || len(page.Lines) != 2 || page.Lines[0].Number != 10001 || page.Lines[0].Text != "needle first" || page.Truncated {
		t.Fatal(page, err)
	}
	page, err = s.Text(context.Background(), owner, meta.ID, 1, 0, "needle")
	if err != nil || len(page.Lines) != 2 || page.Lines[1].Number != 10002 {
		t.Fatal(page, err)
	}
	page, err = s.Text(context.Background(), owner, meta.ID, 1, 0, "")
	if err != nil || !page.Truncated || page.NextLine != MaxReviewLines+1 {
		t.Fatal(page, err)
	}
	next, err := s.Text(context.Background(), owner, meta.ID, page.NextLine, page.NextLine, "")
	if err != nil || len(next.Lines) != 1 || next.Lines[0].Number != MaxReviewLines+1 {
		t.Fatal(next, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Text(ctx, owner, meta.ID, 1, 0, "needle"); err == nil {
		t.Fatal("cancelled search continued")
	}
}

func TestReviewBinaryAndOversizedLineAreExplicit(t *testing.T) {
	s, owner := reviewStore(t)
	for _, data := range [][]byte{{0, 1, 2}, {255}, []byte(strings.Repeat("x", MaxReviewBytes+1))} {
		meta, err := s.SnapshotBytes(owner, "nontext", data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Text(context.Background(), owner, meta.ID, 1, 0, ""); err == nil {
			t.Fatal("invalid text was reported as readable")
		}
	}
}

func TestReviewManifestSurvivesSourceChangesAndStoreRestart(t *testing.T) {
	s, owner := reviewStore(t)
	root := t.TempDir()
	for _, name := range []string{"one.txt", "two.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("original "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest, err := s.SnapshotManifest(context.Background(), owner, root, []string{"one.txt", "two.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "two.txt")); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Manifest(owner, manifest.ID)
	if err != nil || got.Version != manifest.Version || len(got.Files) != 2 || !strings.Contains(got.Consistency, "not-atomic") {
		t.Fatal(got, err)
	}
	for _, entry := range got.Files {
		b, err := reopened.Read(owner, entry.ID, 0)
		if err != nil || string(b) != "original "+entry.Path {
			t.Fatal(string(b), err)
		}
	}
	owner.Source = "other-project"
	if _, err := reopened.Manifest(owner, manifest.ID); err == nil {
		t.Fatal("another source read the manifest")
	}
}
