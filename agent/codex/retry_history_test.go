package codex

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func codexRetryFixture(t *testing.T, failures int, partial bool) (string, string, []byte, core.RetryHistoryRequest, *sql.DB) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "30")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "rollout-2026-12-30T00-00-00-"+encryptedCleanupTestID+".jsonl")
	var data []byte
	var records []map[string]any
	appendRow := func(kind string, payload map[string]any) {
		row := map[string]any{"type": kind, "payload": payload, "timestamp": "keep"}
		raw, _ := json.Marshal(row)
		data = append(data, append(raw, '\n')...)
		records = append(records, row)
	}
	appendRow("session_meta", map[string]any{"id": encryptedCleanupTestID, "cwd": home, "model_provider": "openai"})
	var request core.RetryHistoryRequest
	prompt := strings.Repeat("original task requirement ", 15)
	for i := 0; i <= failures; i++ {
		cp := core.NewRetryHistoryCheckpoint(data, encryptedCleanupTestID, prompt)
		cp.StoreDigest = core.RecoveryContextDigest(name)
		cp.KeepRequest = i == 0
		if i < failures {
			request.Failed = append(request.Failed, cp)
		} else {
			request.Succeeded = cp
		}
		turn := fmt.Sprintf("turn-%d", i)
		appendRow("event_msg", map[string]any{"type": "task_started", "turn_id": turn})
		appendRow("response_item", map[string]any{"type": "message", "id": fmt.Sprintf("rs-user-%d", i), "role": "user", "turn_id": turn, "content": []any{map[string]any{"type": "input_text", "text": prompt}}})
		appendRow("event_msg", map[string]any{"type": "item_completed", "thread_id": encryptedCleanupTestID, "turn_id": turn, "item": map[string]any{"type": "UserMessage", "id": fmt.Sprintf("native-user-%d", i), "content": []any{map[string]any{"type": "text", "text": prompt}}, "unknown": json.Number("9007199254740993")}})
		if i < failures {
			failure := strings.Repeat("upstream quota limit error ", 30)
			appendRow("event_msg", map[string]any{"type": "error", "turn_id": turn, "error": map[string]any{"code": "rate_limit_exceeded", "message": failure, "param": "keep"}})
			appendRow("response_item", map[string]any{"type": "message", "id": fmt.Sprintf("rs-error-%d", i), "role": "assistant", "turn_id": turn, "content": []any{map[string]any{"type": "output_text", "text": failure}}})
			appendRow("event_msg", map[string]any{"type": "item_completed", "turn_id": turn, "thread_id": encryptedCleanupTestID, "item": map[string]any{"type": "AgentMessage", "id": fmt.Sprintf("native-error-%d", i), "text": failure}})
			if partial && i == 1 {
				appendRow("response_item", map[string]any{"type": "function_call", "call_id": "valid-call", "turn_id": turn, "name": "Read", "arguments": "useful"})
				appendRow("response_item", map[string]any{"type": "function_call_output", "call_id": "valid-call", "turn_id": turn, "output": "useful result"})
			}
		} else {
			appendRow("response_item", map[string]any{"type": "message", "role": "assistant", "turn_id": turn, "content": []any{map[string]any{"type": "output_text", "text": "successful useful output"}}})
			appendRow("event_msg", map[string]any{"type": "task_complete", "turn_id": turn, "last_agent_message": "successful useful output"})
		}
	}
	request.NativeTerminal = true
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(home, contextProjectionDatabase)
	if err := os.WriteFile(database, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", contextProjectionDSN(database, true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, statement := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE thread_items(thread_id TEXT,turn_id TEXT,item_id TEXT,item_json TEXT,rollout_ordinal INTEGER,PRIMARY KEY(thread_id,turn_id,item_id))", "CREATE TABLE thread_history_projection_state(thread_id TEXT PRIMARY KEY,next_rollout_byte_offset INTEGER,next_rollout_ordinal INTEGER)", `INSERT INTO thread_items VALUES('other','other-turn','other-item','{"id":"other-item","type":"AgentMessage","text":"keep"}',0)`, `INSERT INTO thread_history_projection_state VALUES('other',42,7)`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for ordinal, row := range records {
		p := row["payload"].(map[string]any)
		if p["type"] != "item_completed" {
			continue
		}
		item := p["item"].(map[string]any)
		raw, _ := json.Marshal(item)
		if _, err := db.Exec("INSERT INTO thread_items VALUES(?,?,?,?,?)", encryptedCleanupTestID, p["turn_id"], item["id"], string(raw), ordinal); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO thread_history_projection_state VALUES(?,?,?)", encryptedCleanupTestID, len(data), len(records)); err != nil {
		t.Fatal(err)
	}
	return home, name, data, request, db
}

func TestRetryHistoryCodexCleansOnlyFailedChainAndSynchronizesProjection(t *testing.T) {
	home, name, original, request, db := codexRetryFixture(t, 3, true)
	other, otherState := contextFixtureProjection(t, db, "other")
	_, boundary := contextFixtureProjection(t, db, encryptedCleanupTestID)
	a := &Agent{codexHome: home, workDir: home}
	result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
	if err != nil || result.Requests != 1 || result.Failures < 3 || result.Bytes <= 0 || result.BackupPath == "" {
		t.Fatal(result, err)
	}
	after, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	beforeLines, afterLines := bytes.SplitAfter(original, []byte{'\n'}), bytes.SplitAfter(after, []byte{'\n'})
	for i := range beforeLines {
		if len(beforeLines[i]) != len(afterLines[i]) {
			t.Fatal("native record offsets moved", i)
		}
	}
	if !bytes.Contains(after, []byte("successful useful output")) || !bytes.Contains(after, []byte("valid-call")) || !bytes.Contains(after, []byte("9007199254740993")) {
		t.Fatal("useful results/tools/unknown metadata were lost")
	}
	items, state := contextFixtureProjection(t, db, encryptedCleanupTestID)
	for _, item := range items {
		if item["item_id"] == "native-user-2" && !strings.Contains(item["item_json"].(string), "[retry]") {
			t.Fatal("projected duplicate request remained")
		}
		if item["item_id"] == "native-user-0" || item["item_id"] == "native-user-1" {
			if !strings.Contains(item["item_json"].(string), "original task requirement") {
				t.Fatal("original/partly useful request was removed")
			}
		}
	}
	otherAfter, otherStateAfter := contextFixtureProjection(t, db, "other")
	if !reflect.DeepEqual(state, boundary) || !reflect.DeepEqual(other, otherAfter) || !reflect.DeepEqual(otherState, otherStateAfter) {
		t.Fatal("other thread/projection boundaries changed")
	}
	backup, err := os.ReadFile(result.BackupPath)
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatal("backup is not byte-exact")
	}
	if _, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request); err == nil {
		t.Fatal("stale checkpoints accepted after cleanup")
	}
}

func TestRetryHistoryCodexRejectsUnprovenSuccessAndChangedPrefixes(t *testing.T) {
	for _, mode := range []string{"terminal", "prefix", "thread", "success", "projection", "supplement"} {
		t.Run(mode, func(t *testing.T) {
			home, name, original, request, db := codexRetryFixture(t, 3, false)
			switch mode {
			case "terminal":
				request.NativeTerminal = false
			case "prefix":
				request.Failed[0].PrefixDigest = strings.Repeat("a", 64)
			case "thread":
				request.Failed[1].ThreadID = "other"
			case "success":
				original = bytes.ReplaceAll(original, []byte(`"task_complete"`), []byte(`"task_finished"`))
				if err := os.WriteFile(name, original, 0600); err != nil {
					t.Fatal(err)
				}
			case "projection":
				if _, err := db.Exec("UPDATE thread_history_projection_state SET next_rollout_byte_offset=1 WHERE thread_id=?", encryptedCleanupTestID); err != nil {
					t.Fatal(err)
				}
			case "supplement":
				request.Failed[1].PromptDigest = core.RecoveryContextDigest("manual supplement")
			}
			a := &Agent{codexHome: home, workDir: home}
			_, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
			if mode != "supplement" && err == nil {
				t.Fatal("unsafe cleanup was accepted")
			}
			after, _ := os.ReadFile(name)
			if mode != "supplement" && !bytes.Equal(after, original) {
				t.Fatal("rejected cleanup changed native history")
			}
			if mode == "supplement" {
				var row map[string]json.RawMessage
				_ = json.Unmarshal(bytes.Split(after, []byte{'\n'})[8], &row)
				if !bytes.Contains(row["payload"], []byte("original task requirement")) {
					t.Fatal("unmatched request was removed")
				}
			}
		})
	}
}

func TestRetryHistoryCodexRollsBackAfterAtomicRename(t *testing.T) {
	home, name, original, request, db := codexRetryFixture(t, 2, false)
	items, state := contextFixtureProjection(t, db, encryptedCleanupTestID)
	build := func(ctx context.Context, data []byte, id string) (contextHistoryCandidate, error) {
		return buildCodexRetryCleanup(ctx, data, id, request)
	}
	plan, err := analyzeCodexContextWithBuilder(context.Background(), home, encryptedCleanupTestID, build)
	if err != nil {
		t.Fatal(err)
	}
	result, err := cleanCodexContextWithBuilder(context.Background(), home, encryptedCleanupTestID, plan.Revision, build, func() error { return errors.New("injected failure after rename") })
	if err == nil || result.BackupPath == "" {
		t.Fatal("no rollback receipt", err)
	}
	after, _ := os.ReadFile(name)
	afterItems, afterState := contextFixtureProjection(t, db, encryptedCleanupTestID)
	if !bytes.Equal(after, original) || !reflect.DeepEqual(items, afterItems) || !reflect.DeepEqual(state, afterState) {
		t.Fatal("retry repair did not roll back both stores")
	}
}

func TestRetryHistoryCodexFiveHundredFailuresKeepOriginalAndSuccess(t *testing.T) {
	_, _, original, request, _ := codexRetryFixture(t, 500, false)
	result, err := buildCodexRetryCleanup(context.Background(), original, encryptedCleanupTestID, request)
	if err != nil || result.plan.RetryRequests != 499 || result.plan.TextBytesBefore-result.plan.TextBytesAfter < 500000 {
		t.Fatal("long retry chain was not safely bounded", result.plan, err)
	}
	if len(result.updated) != len(original) || !bytes.Contains(result.updated, []byte("successful useful output")) {
		t.Fatal("long chain changed offsets or lost success")
	}
}
