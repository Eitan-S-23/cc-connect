package relayfiles

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewDirectorySearchResumesFixedFilesWithoutDownloadingThem(t *testing.T) {
	s, owner := reviewStore(t)
	root := t.TempDir()
	data := strings.Repeat("ordinary line without search match\r\n", 10000) + strings.Repeat("needle original\r\n", 300)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("needle second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "c.bin"), []byte{0, 1, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	first, err := s.SearchDirectory(context.Background(), owner, root, ".", "", "needle", 0, 1)
	if err != nil || !first.Truncated || len(first.Hits) == 0 || first.Hits[0].Number != 10001 || first.ManifestID == "" {
		t.Fatal(first, err)
	}
	encoded, _ := json.Marshal(first)
	if len(encoded) > MaxReviewBytes+2048 || len(encoded) >= len(data)/10 {
		t.Fatal("search downloaded too much", len(encoded))
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	count := len(first.Hits)
	page := first
	skipped := 0
	for attempt := 0; page.Truncated && attempt < 20; attempt++ {
		page, err = s.SearchDirectory(context.Background(), owner, root, ".", first.ManifestID, "needle", page.NextFile, page.NextLine)
		if err != nil {
			t.Fatal(err)
		}
		if page.Version != first.Version {
			t.Fatal("search changed snapshot")
		}
		count += len(page.Hits)
		skipped += len(page.Skipped)
	}
	if page.Truncated || count != 301 || skipped != 1 {
		t.Fatal("search lost, duplicated or hid results", count, skipped, page)
	}
	owner.Scope += "changed"
	if _, err := s.SearchDirectory(context.Background(), owner, root, ".", first.ManifestID, "needle", 0, 1); err == nil {
		t.Fatal("old manifest survived authorization change")
	}
}

func TestReviewFailedManifestReleasesUnpublishedSnapshots(t *testing.T) {
	s, owner := reviewStore(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "exists"), []byte("bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	kept, err := s.SnapshotBytes(owner, "kept", []byte("already published"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := s.SnapshotManifest(context.Background(), owner, root, []string{"exists", "missing"}); err == nil {
			t.Fatal("missing member accepted")
		}
	}
	after, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatal("failed manifests leaked sealed snapshots", len(before), len(after))
	}
	if _, err := s.Info(owner, kept.ID); err != nil {
		t.Fatal("rollback deleted an unrelated handle", err)
	}
}

func TestReviewDirectorySearchRejectsTraversalAndDoesNotRecurse(t *testing.T) {
	s, owner := reviewStore(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "child", "code.txt"), []byte("needle"), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := s.SearchDirectory(context.Background(), owner, root, ".", "", "needle", 0, 1)
	if err != nil || len(page.Hits) != 0 || page.Files != 0 {
		t.Fatal("search recursed outside selected directory", page, err)
	}
	page, err = s.SearchDirectory(context.Background(), owner, root, "child", "", "needle", 0, 1)
	if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != "child/code.txt" {
		t.Fatal(page, err)
	}
	if _, err := s.SearchDirectory(context.Background(), owner, root, "..", "", "needle", 0, 1); err == nil {
		t.Fatal("traversal allowed")
	}
}
