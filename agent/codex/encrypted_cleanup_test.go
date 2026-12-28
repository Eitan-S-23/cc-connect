package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const encryptedCleanupTestID = "11111111-2222-4333-8444-555555555555"

func encryptedCleanupFixture(t *testing.T, separator string, finalNewline bool) (string, string, []byte) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "29")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	header := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"source\":\"cli\"}}", encryptedCleanupTestID)
	first := `{"type":"response_item","payload":{"type":"reasoning","id":"rs_one","summary":[{"type":"summary_text","text":"keep this summary"}],"unknown":9007199254740993,"encrypted_content":"` + strings.Repeat("opaque", 200) + `"}}`
	second := `{"type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":null}}`
	tool := `{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"literal encrypted_content is readable tool data"}}`
	last := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"\u4fdd\u7559\u4e0a\u4e0b\u6587"}]}}`
	data := []byte(strings.Join([]string{header, first, second, tool, last}, separator))
	if finalNewline {
		data = append(data, []byte(separator)...)
	}
	path := filepath.Join(dir, "rollout-2026-12-29T00-00-00-"+encryptedCleanupTestID+".jsonl")
	if err := os.WriteFile(path, data, 0o640); err != nil {
		t.Fatal(err)
	}
	return home, path, data
}

func TestEncryptedCleanupPreservesReadableHistoryAndOffsets(t *testing.T) {
	for _, separator := range []string{"\n", "\r\n"} {
		for _, final := range []bool{false, true} {
			t.Run(fmt.Sprintf("%q-final-%t", separator, final), func(t *testing.T) {
				home, path, original := encryptedCleanupFixture(t, separator, final)
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				a := &Agent{codexHome: home}
				result, err := a.CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID)
				if err != nil {
					t.Fatal(err)
				}
				if result.Removed != 2 || result.BackupPath == "" {
					t.Fatalf("result = %+v", result)
				}
				updated, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				before, after := bytes.SplitAfter(original, []byte{'\n'}), bytes.SplitAfter(updated, []byte{'\n'})
				if len(original) != len(updated) || len(before) != len(after) {
					t.Fatal("record offsets changed")
				}
				for i := range before {
					if len(before[i]) != len(after[i]) {
						t.Fatalf("record %d changed length", i)
					}
					if i != 1 && i != 2 && !bytes.Equal(before[i], after[i]) {
						t.Fatalf("record %d unexpectedly changed", i)
					}
				}
				var reasoning map[string]json.RawMessage
				var row map[string]json.RawMessage
				if err := json.Unmarshal(after[1], &row); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(row["payload"], &reasoning); err != nil {
					t.Fatal(err)
				}
				if _, exists := reasoning["encrypted_content"]; exists {
					t.Fatal("ciphertext remains")
				}
				if string(reasoning["unknown"]) != "9007199254740993" || !bytes.Contains(reasoning["summary"], []byte("keep this summary")) {
					t.Fatal("readable or unknown data changed")
				}
				saved, err := os.ReadFile(result.BackupPath)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(saved, original) {
					t.Fatal("backup is not the exact original")
				}
				afterInfo, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if afterInfo.Mode().Perm() != info.Mode().Perm() {
					t.Fatal("original mode changed")
				}
				again, err := a.CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID)
				if err != nil || again.Removed != 0 || again.BackupPath != "" {
					t.Fatalf("not idempotent: %+v, %v", again, err)
				}
				backups, err := filepath.Glob(filepath.Join(home, encryptedBackupDirectory, "*.jsonl"))
				if err != nil || len(backups) != 1 {
					t.Fatal("zero-field cleanup created another backup")
				}
				assertEncryptedCleanupNoTemps(t, filepath.Dir(path))
			})
		}
	}
}

func assertEncryptedCleanupNoTemps(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".cc-connect-encrypted-cleanup-") {
			t.Fatal("temporary history file leaked")
		}
	}
}

func TestEncryptedCleanupRejectsInvalidOrUnsupportedHistory(t *testing.T) {
	for _, name := range []string{"wrong-header", "invalid-json", "parent-reference", "unsupported-opaque", "empty"} {
		t.Run(name, func(t *testing.T) {
			home, path, original := encryptedCleanupFixture(t, "\n", true)
			switch name {
			case "wrong-header":
				original = bytes.Replace(original, []byte(encryptedCleanupTestID), []byte("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), 1)
			case "invalid-json":
				original = append(original, []byte("{bad json}\n")...)
			case "parent-reference":
				original = bytes.Replace(original, []byte(`"source":"cli"`), []byte(`"history_base":{"thread_id":"parent"},"source":"cli"`), 1)
			case "unsupported-opaque":
				original = append(original, []byte(`{"type":"response_item","payload":{"type":"unknown","encrypted_content":"do-not-touch"}}`+"\n")...)
			case "empty":
				original = nil
			}
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID)
			if err == nil || result.Removed != 0 {
				t.Fatal("invalid history was reported repaired")
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, original) {
				t.Fatal("invalid history was modified")
			}
			if _, err := os.Stat(filepath.Join(home, encryptedBackupDirectory)); !os.IsNotExist(err) {
				t.Fatal("invalid history produced backup output")
			}
		})
	}
}

func TestEncryptedCleanupValidatesUUIDAndUniqueRollout(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	a := &Agent{codexHome: home}
	for _, id := range []string{"*", "", "11111111", "../" + encryptedCleanupTestID} {
		if _, err := a.CleanSessionEncryptedContent(context.Background(), id); err == nil {
			t.Fatal("invalid UUID accepted")
		}
	}
	duplicate := filepath.Join(filepath.Dir(path), "rollout-duplicate-"+encryptedCleanupTestID+".jsonl")
	if err := os.WriteFile(duplicate, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID); err == nil {
		t.Fatal("ambiguous rollout accepted")
	}
}

func TestEncryptedCleanupBackupFailureLeavesOriginal(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	if err := os.WriteFile(filepath.Join(home, encryptedBackupDirectory), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID); err == nil {
		t.Fatal("backup failure ignored")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("backup failure modified history")
	}
	assertEncryptedCleanupNoTemps(t, filepath.Dir(path))
}

func TestEncryptedCleanupRejectsLinkedBackupBoundary(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, encryptedBackupDirectory)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID); err == nil {
		t.Fatal("linked backup accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("linked boundary modified history")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("cleanup escaped the Codex home")
	}
}

func TestEncryptedCleanupRefusesHeldFile(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	held, err := lockEncryptedCleanupFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_, cleanErr := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if cleanErr == nil {
		t.Fatal("in-use history was modified")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatal("held history changed")
	}
}

func TestEncryptedCleanupDetectsChangedSnapshot(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	root, name, err := openEncryptedCleanupRoot(home, encryptedCleanupTestID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	source, err := lockEncryptedCleanupFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := source.Stat()
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(original, []byte("keep this summary"), []byte("keep THAT summary"), 1)
	if _, err := source.WriteAt(changed, 0); err != nil {
		t.Fatal(err)
	}
	updated, _, err := buildEncryptedCleanup(context.Background(), original, encryptedCleanupTestID)
	if err != nil {
		t.Fatal(err)
	}
	err = replaceEncryptedHistory(context.Background(), root, name, source, info, original, updated)
	if closeErr := source.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil {
		t.Fatal("concurrent history change was overwritten")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, changed) {
		t.Fatal("newer history was replaced")
	}
	assertEncryptedCleanupNoTemps(t, filepath.Dir(path))
}

func TestEncryptedCleanupCompactedReplacementHistory(t *testing.T) {
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	record := []byte(`{"type":"compacted","payload":{"message":"keep compact summary","replacement_history":[{"type":"reasoning","summary":[],"encrypted_content":"opaque"},{"type":"message","role":"user","content":[{"type":"input_text","text":"keep request"}]}]}}` + "\n")
	original = append(original, record...)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID)
	if err != nil || result.Removed != 3 {
		t.Fatalf("nested reasoning not cleaned: %+v %v", result, err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(original) || !bytes.Contains(after, []byte("keep compact summary")) || !bytes.Contains(after, []byte("keep request")) {
		t.Fatal("compacted history changed")
	}
}

func TestEncryptedCleanupCanceledAndSizeBounded(t *testing.T) {
	home, path, _ := encryptedCleanupFixture(t, "\n", true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(ctx, encryptedCleanupTestID); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if err := os.Truncate(path, maxEncryptedCleanupBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID); err == nil {
		t.Fatal("oversized history accepted")
	}
}

func TestEncryptedCleanupExternalFileHolder(t *testing.T) {
	if path := os.Getenv("CC_ENCRYPTED_TEST_HOLDER"); path != "" {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		})
		fmt.Println("holder-ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("external descriptor detection is Windows/Linux specific")
	}
	home, path, original := encryptedCleanupFixture(t, "\n", true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptedCleanupExternalFileHolder$")
	command.Dir = t.TempDir()
	command.Env = append(os.Environ(), "CC_ENCRYPTED_TEST_HOLDER="+path)
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = command.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "holder-ready" {
		t.Fatalf("holder did not open: %q %v", line, err)
	}
	if _, err := (&Agent{codexHome: home}).CleanSessionEncryptedContent(context.Background(), encryptedCleanupTestID); err == nil {
		t.Fatal("external holder was ignored")
	}
	_ = stdin.Close()
	_ = command.Wait()
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatal("external holder history changed")
	}
}
