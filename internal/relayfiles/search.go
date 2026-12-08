package relayfiles

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"time"
	"unicode/utf8"
)

type SearchHit struct {
	Path   string `json:"path"`
	FileID string `json:"file_id"`
	TextLine
}

type SearchSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type SearchPage struct {
	ManifestID string       `json:"manifest_id"`
	Version    string       `json:"version"`
	Expires    time.Time    `json:"expires"`
	Files      int          `json:"files"`
	Scope      string       `json:"scope"`
	Hits       []SearchHit  `json:"hits"`
	Skipped    []SearchSkip `json:"skipped_files,omitempty"`
	NextFile   int          `json:"next_file,omitempty"`
	NextLine   int          `json:"next_line,omitempty"`
	Truncated  bool         `json:"truncated"`
}

// SearchDirectory captures only immediate regular children. Explicitly selecting
// a subdirectory keeps discovery, snapshot storage and search work bounded.
func (s *Store) SearchDirectory(ctx context.Context, owner Owner, root, directory, id, query string, fileIndex, line int) (SearchPage, error) {
	if query == "" || len(query) > 1024 || !utf8.ValidString(query) || fileIndex < 0 || line < 1 {
		return SearchPage{}, errors.New("relay: search requires a UTF-8 query, a nonnegative file index and a 1-based line")
	}
	var manifest Manifest
	var err error
	if id != "" {
		manifest, err = s.Manifest(owner, id)
	} else {
		if fileIndex != 0 || line != 1 {
			return SearchPage{}, errors.New("relay: resume search with its manifest ID")
		}
		manifest, err = s.directoryManifest(ctx, owner, root, directory)
	}
	if err != nil {
		return SearchPage{}, err
	}
	if fileIndex > len(manifest.Files) {
		return SearchPage{}, errors.New("relay: search file index is outside the manifest")
	}
	out := SearchPage{ManifestID: manifest.ID, Version: manifest.Version, Expires: manifest.Expires, Files: len(manifest.Files), Scope: "immediate regular files; fixed capture; not recursive or atomic", Hits: []SearchHit{}}
	used := 0
	for index := fileIndex; index < len(manifest.Files); index++ {
		entry := manifest.Files[index]
		page, err := s.Text(ctx, owner, entry.ID, line, 0, query)
		if err != nil {
			if ctx.Err() != nil {
				return SearchPage{}, ctx.Err()
			}
			// A binary/unsupported file must be visible as skipped, not a fake
			// no-match result. Snapshot/authorization failures remain fatal.
			if !errors.Is(err, ErrTextReview) {
				return SearchPage{}, err
			}
			skipped := SearchSkip{Path: entry.Path, Reason: err.Error()}
			encoded, _ := json.Marshal(skipped)
			if used+len(encoded) > MaxReviewBytes {
				out.NextFile, out.NextLine, out.Truncated = index, line, true
				return out, nil
			}
			used += len(encoded)
			out.Skipped = append(out.Skipped, skipped)
			line = 1
			continue
		}
		for _, match := range page.Lines {
			hit := SearchHit{Path: entry.Path, FileID: entry.ID, TextLine: match}
			encoded, _ := json.Marshal(hit)
			if len(encoded) > MaxReviewBytes {
				return SearchPage{}, errors.New("relay: search result line is too large; use file byte-range read")
			}
			if len(out.Hits) == MaxReviewLines || used+len(encoded) > MaxReviewBytes {
				out.NextFile, out.NextLine, out.Truncated = index, match.Number, true
				return out, nil
			}
			out.Hits = append(out.Hits, hit)
			used += len(encoded)
		}
		if page.Truncated {
			out.NextFile, out.NextLine, out.Truncated = index, page.NextLine, true
			return out, nil
		}
		line = 1
	}
	return out, nil
}

func (s *Store) directoryManifest(ctx context.Context, owner Owner, root, directory string) (_ Manifest, resultErr error) {
	entries, err := List(root, directory)
	if err != nil {
		return Manifest{}, err
	}
	entries = slices.DeleteFunc(entries, func(e Entry) bool { return e.Directory })
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	if len(entries) > MaxFiles {
		return Manifest{}, errors.New("relay: search directory contains more than 32 files; select a smaller subdirectory")
	}
	if len(entries) == 0 {
		return Manifest{Started: time.Now(), Captured: time.Now(), Expires: time.Now().Add(30 * time.Minute)}, nil
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		paths = append(paths, filepath.Join(directory, entry.Name))
	}
	manifest, err := s.SnapshotManifest(ctx, owner, root, paths)
	if err != nil {
		return Manifest{}, err
	}
	defer func() {
		if resultErr != nil {
			for _, entry := range manifest.Files {
				resultErr = errors.Join(resultErr, s.discardUnpublished(owner, entry.ID))
			}
			owner.Scope += ":manifest"
			resultErr = errors.Join(resultErr, s.discardUnpublished(owner, manifest.ID))
		}
	}()
	after, err := List(root, directory)
	if err != nil {
		return Manifest{}, err
	}
	after = slices.DeleteFunc(after, func(e Entry) bool { return e.Directory })
	sort.Slice(after, func(i, j int) bool { return after[i].Name < after[j].Name })
	if !slices.Equal(entries, after) {
		return Manifest{}, errors.New("relay: directory changed during search capture; retry with a new snapshot")
	}
	return manifest, nil
}
