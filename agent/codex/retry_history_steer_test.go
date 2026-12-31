package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func codexRetryRow(t *testing.T, kind string, payload map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": kind, "timestamp": "keep", "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func codexRetrySupplement(t *testing.T, original []byte, request core.RetryHistoryRequest) ([]byte, []byte) {
	t.Helper()
	var offset int64
	for _, line := range bytes.SplitAfter(original, []byte{'\n'}) {
		var row struct {
			Type    string
			Payload struct{ Type, Role string }
		}
		_ = json.Unmarshal(line, &row)
		if offset >= request.Succeeded.Offset && row.Type == "response_item" && row.Payload.Role == "assistant" {
			supplement := codexRetryRow(t, "response_item", map[string]any{"type": "message", "role": "user", "id": "manual-supplement", "turn_id": "turn-3", "content": []any{map[string]any{"type": "input_text", "text": "keep the manual instruction added during execution"}}, "unknown": "retain"})
			updated := append(bytes.Clone(original[:offset]), supplement...)
			return append(updated, original[offset:]...), supplement
		}
		offset += int64(len(line))
	}
	t.Fatal("success response not found")
	return nil, nil
}

func TestRetryHistoryCodexSuccessWithSteeredInputPreservesSupplement(t *testing.T) {
	_, _, original, request, _ := codexRetryFixture(t, 3, false)
	original, supplement := codexRetrySupplement(t, original, request)
	result, err := buildCodexRetryCleanup(context.Background(), original, encryptedCleanupTestID, request)
	if err != nil || result.plan.RetryRequests != 2 {
		t.Fatal("same-turn manual supplement prevented successful retry cleanup", result.plan, err)
	}
	if !bytes.Contains(result.updated, supplement) || !bytes.Contains(result.updated, []byte("successful useful output")) || len(result.updated) != len(original) {
		t.Fatal("cleanup changed the supplement, success or native offsets")
	}
}

func TestRetryHistoryCodexRejectsSuccessAcrossDifferentTurns(t *testing.T) {
	_, _, original, request, _ := codexRetryFixture(t, 3, false)
	for _, row := range [][]byte{
		codexRetryRow(t, "event_msg", map[string]any{"type": "task_started", "turn_id": "different-turn"}),
		codexRetryRow(t, "response_item", map[string]any{"type": "message", "role": "user", "turn_id": "different-turn", "content": []any{map[string]any{"type": "input_text", "text": "unrelated later work"}}}),
		codexRetryRow(t, "event_msg", map[string]any{"type": "task_complete", "turn_id": "different-turn", "last_agent_message": "unrelated later success"}),
	} {
		original = append(original, row...)
	}
	if _, err := buildCodexRetryCleanup(context.Background(), original, encryptedCleanupTestID, request); err == nil {
		t.Fatal("another completed turn corroborated the original retry")
	}
}

func TestRetryHistoryCodexSettledWindowPreservesLaterWork(t *testing.T) {
	_, _, original, request, _ := codexRetryFixture(t, 3, false)
	original, supplement := codexRetrySupplement(t, original, request)
	settled := core.NewRetryHistoryCheckpoint(original, encryptedCleanupTestID, "")
	settled.StoreDigest = request.Succeeded.StoreDigest
	request.Settled = &settled
	later := append(codexRetryRow(t, "event_msg", map[string]any{"type": "task_started", "turn_id": "later-turn"}),
		codexRetryRow(t, "response_item", map[string]any{"type": "message", "role": "user", "turn_id": "later-turn", "content": []any{map[string]any{"type": "input_text", "text": "keep later work"}}})...)
	later = append(later, codexRetryRow(t, "event_msg", map[string]any{"type": "task_complete", "turn_id": "later-turn", "last_agent_message": "keep later result"})...)
	original = append(original, later...)
	result, err := buildCodexRetryCleanup(context.Background(), original, encryptedCleanupTestID, request)
	if err != nil || result.plan.RetryRequests != 2 || !bytes.Contains(result.updated, supplement) || !bytes.Equal(result.updated[settled.Offset:], later) {
		t.Fatal("settled retry window included or changed later work", result.plan, err)
	}
	request.Settled.PrefixDigest = core.RecoveryContextDigest("changed settled prefix")
	if _, err := buildCodexRetryCleanup(context.Background(), original, encryptedCleanupTestID, request); err == nil {
		t.Fatal("changed settled boundary was accepted")
	}
}

func TestRetryHistoryCodexBackupsIgnoreUnrelatedEncryptedHistory(t *testing.T) {
	home, name, original, request, _ := codexRetryFixture(t, 3, false)
	request.BackupBudgetBytes = int64(len(original))*8 + 65536
	directory := filepath.Join(home, encryptedBackupDirectory)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	old := bytes.Repeat([]byte("x"), int(request.BackupBudgetBytes)+1)
	oldName := filepath.Join(directory, "unrelated-encrypted-history.jsonl")
	if err := os.WriteFile(oldName, old, 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{codexHome: home, workDir: home}
	result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
	if err != nil || result.Requests != 2 || result.BackupPath == "" {
		t.Fatal("unrelated encrypted backups prevented this thread's cleanup", result, err)
	}
	relative, err := filepath.Rel(home, result.BackupPath)
	if err != nil || !bytes.HasPrefix([]byte(relative), []byte(core.RetryHistoryBackupDirectory(encryptedCleanupTestID)+string(filepath.Separator))) {
		t.Fatal("retry backup was not isolated by native thread", result.BackupPath)
	}
	backup, err := os.ReadFile(result.BackupPath)
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatal("isolated retry backup was not byte-exact")
	}
	retained, err := os.ReadFile(oldName)
	if err != nil || !bytes.Equal(retained, old) {
		t.Fatal("unrelated encrypted backup was deleted or moved")
	}
	after, err := os.ReadFile(name)
	if err != nil || len(after) != len(original) {
		t.Fatal("cleanup moved native record offsets")
	}
}

func TestRetryHistoryCodexRejectsForeignThreadSuccess(t *testing.T) {
	_, _, original, request, _ := codexRetryFixture(t, 3, false)
	var updated []byte
	for _, line := range bytes.SplitAfter(original, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		payload := row["payload"].(map[string]any)
		if payload["type"] == "task_complete" {
			payload["thread_id"] = "other-native-thread"
			raw, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			line = append(raw, '\n')
		}
		updated = append(updated, line...)
	}
	if _, err := buildCodexRetryCleanup(context.Background(), updated, encryptedCleanupTestID, request); err == nil {
		t.Fatal("a foreign thread corroborated this retry chain")
	}
}
