package relayfiles

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const MaxReviewLines = 200
const MaxReviewBytes = 12 << 10
const MaxTextLine = 256 << 10

type TextLine struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

type TextPage struct {
	File      relaytask.File `json:"file"`
	Lines     []TextLine     `json:"lines"`
	NextLine  int            `json:"next_line,omitempty"`
	Truncated bool           `json:"truncated"`
	Expires   time.Time      `json:"expires"`
}

// Text reads fixed bytes on the provider. Search is a literal UTF-8 substring,
// not an unbounded regex. NextLine resumes the same immutable snapshot.
func (s *Store) Text(ctx context.Context, owner Owner, id string, start, end int, query string) (TextPage, error) {
	meta, err := s.Info(owner, id)
	if err != nil {
		return TextPage{}, err
	}
	if start < 1 || end < 0 || end > 0 && end < start || len(query) > 1024 || !utf8.ValidString(query) {
		return TextPage{}, errors.New("relay: use 1-based line numbers and a UTF-8 query of at most 1024 bytes")
	}
	f, err := os.Open(s.path(id))
	if err != nil {
		return TextPage{}, err
	}
	defer func() { _ = f.Close() }()
	out := TextPage{File: meta.File, Expires: meta.Expires, Lines: []TextLine{}}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), MaxTextLine)
	used := 0
	for line := 1; scanner.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return TextPage{}, err
		}
		if line < start {
			continue
		}
		if end > 0 && line > end {
			break
		}
		text := scanner.Text()
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return TextPage{}, errors.New("relay: text review requires UTF-8 without NUL bytes; use byte-range read for this file")
		}
		if query != "" && !strings.Contains(text, query) {
			continue
		}
		if len(text) > MaxReviewBytes {
			return TextPage{}, fmt.Errorf("relay: line %d exceeds the text response limit; use byte-range read", line)
		}
		if len(out.Lines) == MaxReviewLines || used+len(text) > MaxReviewBytes {
			out.NextLine, out.Truncated = line, true
			break
		}
		out.Lines = append(out.Lines, TextLine{Number: line, Text: text})
		used += len(text)
	}
	if err := scanner.Err(); err != nil {
		return TextPage{}, errors.New("relay: file has an unreadable or oversized text line; use byte-range read")
	}
	return out, nil
}

type ManifestEntry struct {
	Path string `json:"path"`
	relaytask.File
}

type Manifest struct {
	ID          string          `json:"id"`
	Version     string          `json:"version"`
	Started     time.Time       `json:"started"`
	Captured    time.Time       `json:"captured"`
	Expires     time.Time       `json:"expires"`
	Consistency string          `json:"consistency"`
	Files       []ManifestEntry `json:"files"`
}

func (s *Store) SnapshotBytes(owner Owner, name string, data []byte) (Snapshot, error) {
	sum := sha256.Sum256(data)
	id, err := s.Begin(owner, relaytask.File{Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		return Snapshot{}, err
	}
	defer s.Abort(owner, id)
	for offset := 0; offset < len(data); {
		end := min(offset+ChunkSize, len(data))
		if err = s.Write(owner, id, int64(offset), data[offset:end]); err != nil {
			return Snapshot{}, err
		}
		offset = end
	}
	return s.Seal(owner, id)
}

// SnapshotManifest captures a bounded set, then detects changes during capture.
// It promises stable captured bytes, not an atomic filesystem-wide point in time.
func (s *Store) SnapshotManifest(ctx context.Context, owner Owner, root string, paths []string) (Manifest, error) {
	if len(paths) == 0 || len(paths) > MaxFiles {
		return Manifest{}, errors.New("relay: a manifest requires between 1 and 32 explicit relative file paths")
	}
	out := Manifest{Started: time.Now(), Consistency: "fixed-files; capture-window-checked; not-atomic"}
	seen := map[string]bool{}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return Manifest{}, err
		}
		key := filepath.ToSlash(filepath.Clean(path))
		if len(key) > 512 || seen[key] {
			return Manifest{}, errors.New("relay: duplicate or oversized manifest path")
		}
		seen[key] = true
		meta, err := s.SnapshotRoot(owner, root, path)
		if err != nil {
			return Manifest{}, err
		}
		if out.Expires.IsZero() || meta.Expires.Before(out.Expires) {
			out.Expires = meta.Expires
		}
		out.Files = append(out.Files, ManifestEntry{Path: key, File: meta.File})
	}
	for _, entry := range out.Files {
		if err := ctx.Err(); err != nil {
			return Manifest{}, err
		}
		f, err := OpenStrict(root, entry.Path, false)
		if err != nil {
			return Manifest{}, errors.New("relay: manifest source changed during capture; create a new manifest")
		}
		h := sha256.New()
		n, readErr := io.Copy(h, io.LimitReader(f, MaxFile+1))
		_ = f.Close()
		if readErr != nil || n != entry.Size || hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
			return Manifest{}, errors.New("relay: manifest source changed during capture; create a new manifest")
		}
	}
	out.Captured = time.Now()
	data, err := json.Marshal(out)
	if err != nil {
		return Manifest{}, err
	}
	if len(data) > ChunkSize {
		return Manifest{}, errors.New("relay: manifest metadata exceeds 49152 bytes; select fewer or shorter paths")
	}
	owner.Scope += ":manifest"
	meta, err := s.SnapshotBytes(owner, "manifest.json", data)
	if err != nil {
		return Manifest{}, err
	}
	out.ID, out.Version = meta.ID, meta.SHA256
	return out, nil
}

func (s *Store) Manifest(owner Owner, id string) (Manifest, error) {
	manifestOwner := owner
	manifestOwner.Scope += ":manifest"
	meta, err := s.Info(manifestOwner, id)
	if err != nil {
		return Manifest{}, err
	}
	if meta.Size > ChunkSize {
		return Manifest{}, errors.New("relay: manifest size invalid")
	}
	data, err := s.Read(manifestOwner, id, 0)
	if err != nil {
		return Manifest{}, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != meta.SHA256 {
		return Manifest{}, errors.New("relay: manifest digest mismatch")
	}
	var out Manifest
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&out); err != nil {
		return Manifest{}, err
	}
	if time.Now().After(out.Expires) {
		return Manifest{}, errors.New("relay: manifest expired; capture a new manifest")
	}
	for _, entry := range out.Files {
		snapshot, err := s.Info(owner, entry.ID)
		if err != nil || snapshot.File != entry.File {
			return Manifest{}, errors.New("relay: a manifest file is unavailable; capture a new manifest")
		}
	}
	out.ID, out.Version = meta.ID, meta.SHA256
	return out, nil
}
