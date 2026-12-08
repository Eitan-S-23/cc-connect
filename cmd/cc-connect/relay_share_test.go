package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
)

func shareCallFixture(t *testing.T, data []byte, fail bool, seen *[]string) relayFileCall {
	t.Helper()
	sum := sha256.Sum256(data)
	return func(_ string, endpoint string, payload any) ([]byte, error) {
		if endpoint != "/relay/files" {
			t.Fatal(endpoint)
		}
		r := payload.(map[string]any)
		op := r["operation"].(string)
		*seen = append(*seen, op)
		switch op {
		case "share_capabilities":
			return json.Marshal(map[string]any{"version": 1})
		case "share_open", "share_info":
			return json.Marshal(map[string]any{"id": "test-handle", "size": len(data), "sha256": hex.EncodeToString(sum[:])})
		case "share_read":
			if fail {
				return nil, errors.New("disconnected")
			}
			offset, length := r["offset"].(int64), r["length"].(int64)
			if length > relayfiles.ChunkSize || offset+length > int64(len(data)) {
				t.Fatal(r)
			}
			return json.Marshal(data[offset : offset+length])
		}
		return nil, errors.New("unexpected call")
	}
}

func TestRelayShareStdoutRangeDoesNotCreateAFile(t *testing.T) {
	data := []byte{0, 1, 2, 255, 10}
	var out, diagnostics bytes.Buffer
	var calls []string
	err := runRelayShare([]string{"read", "--from", "a", "--session-key", "test:a", "--to", "b@pc", "--share", "docs", "--file-id", "test-handle", "--offset", "1", "--length", "3", "--output", "-"}, &out, &diagnostics, shareCallFixture(t, data, false, &calls))
	if err != nil || !bytes.Equal(out.Bytes(), data[1:4]) || strings.Contains(strings.Join(calls, ","), "share_open") || !strings.Contains(diagnostics.String(), "full_file_verified=false") {
		t.Fatal(out.Bytes(), diagnostics.String(), calls, err)
	}
}

func TestRelayShareInterruptedRangeEmitsNothingAndKeepsResumeIdentity(t *testing.T) {
	var out, diagnostics bytes.Buffer
	var calls []string
	err := runRelayShare([]string{"read", "--from", "a", "--session-key", "test:a", "--to", "b@pc", "--share", "docs", "--path", "readme", "--output", "-"}, &out, &diagnostics, shareCallFixture(t, []byte("read me"), true, &calls))
	if err == nil || !strings.Contains(err.Error(), "--file-id test-handle --offset 0 --length 7") || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
}

func TestRelayShareRefusesExistingOutputBeforeOpeningSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	err := runRelayShare([]string{"read", "--from", "a", "--session-key", "test:a", "--to", "b@pc", "--share", "docs", "--output", path}, io.Discard, io.Discard, shareCallFixture(t, []byte("replace"), false, &calls))
	if err == nil || len(calls) != 0 {
		t.Fatal(err, calls)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "keep" {
		t.Fatal(string(b), err)
	}
}

func TestRelayShareDirectorySearchPreservesManifestCursor(t *testing.T) {
	calls := 0
	call := func(_ string, endpoint string, payload any) ([]byte, error) {
		calls++
		req := payload.(map[string]any)
		if endpoint != "/relay/files" || req["operation"] != "share_search" || req["file_id"] != "saved-manifest" || req["file_index"] != 2 || req["start_line"] != 10001 || req["query"] != "needle" {
			t.Fatal(req)
		}
		return []byte(`{"hits":[],"truncated":false}`), nil
	}
	var out bytes.Buffer
	err := runRelayShare([]string{"search", "--from", "a", "--session-key", "test:a", "--to", "b@pc", "--share", "docs", "--manifest-id", "saved-manifest", "--file-index", "2", "--start-line", "10001", "--query", "needle"}, &out, io.Discard, call)
	if err != nil || calls != 1 || !strings.Contains(out.String(), `"truncated":false`) {
		t.Fatal(err, calls, out.String())
	}
}
