package codex

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// Mirrors the real app-server shape: failed turns can end without an error row.
func codexBridgeRetryFixture(t *testing.T) (string, string, []byte, core.RetryHistoryRequest, *sql.DB) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "31")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "rollout-2026-12-31T00-00-00-"+encryptedCleanupTestID+".jsonl")
	var data []byte
	var rows []map[string]any
	appendRow := func(kind string, payload map[string]any) {
		row := map[string]any{"type": kind, "payload": payload}
		raw, _ := json.Marshal(row)
		data = append(data, append(raw, '\n')...)
		rows = append(rows, row)
	}
	appendRow("session_meta", map[string]any{"id": encryptedCleanupTestID, "cwd": home, "model_provider": "openai"})
	request := core.RetryHistoryRequest{NativeTerminal: true}
	prompt := "\u4f60\u597d"
	for i := 0; i < 4; i++ {
		cp := core.NewRetryHistoryCheckpoint(data, encryptedCleanupTestID, prompt)
		cp.StoreDigest = core.RecoveryContextDigest(name)
		cp.KeepRequest = i == 0
		cp.ChainID = "owned-queue"
		cp.AttemptID = fmt.Sprintf("owned-attempt-%d", i)
		if i < 3 {
			cp.FailureKind = "rate_limit"
			request.Failed = append(request.Failed, cp)
		} else {
			cp.Succeeded = true
			request.Succeeded = cp
		}
		turn := fmt.Sprintf("turn-%d", i)
		appendRow("event_msg", map[string]any{"type": "task_started", "turn_id": turn})
		appendRow("response_item", map[string]any{"type": "message", "role": "user", "turn_id": turn, "content": []any{map[string]any{"type": "input_text", "text": prompt}}})
		appendRow("event_msg", map[string]any{"type": "item_completed", "thread_id": encryptedCleanupTestID, "turn_id": turn, "item": map[string]any{"id": fmt.Sprintf("user-%d", i), "type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": prompt}}, "unknown": json.Number("9007199254740993")}})
		last := any(nil)
		if i == 3 {
			last = "successful output"
			appendRow("response_item", map[string]any{"type": "message", "role": "assistant", "channel": "final", "turn_id": turn, "content": []any{map[string]any{"type": "output_text", "text": last}}})
		}
		appendRow("event_msg", map[string]any{"type": "task_complete", "turn_id": turn, "last_agent_message": last})
	}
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
	for ordinal, row := range rows {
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
	if _, err := db.Exec("INSERT INTO thread_history_projection_state VALUES(?,?,?)", encryptedCleanupTestID, len(data), len(rows)); err != nil {
		t.Fatal(err)
	}
	return home, name, data, request, db
}

func TestRetryHistoryCodexBridgeEvidenceCleansShortInputsWithoutNative429(t *testing.T) {
	home, name, original, request, db := codexBridgeRetryFixture(t)
	other, otherState := contextFixtureProjection(t, db, "other")
	_, boundary := contextFixtureProjection(t, db, encryptedCleanupTestID)
	a := &Agent{codexHome: home, workDir: home}
	result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
	if err != nil || result.Requests != 2 || result.Failures != 0 || result.Bytes != 10 || result.BackupPath == "" {
		t.Fatal("live failures did not clean short native inputs", result, err)
	}
	after, _ := os.ReadFile(name)
	beforeLines, afterLines := bytes.SplitAfter(original, []byte{'\n'}), bytes.SplitAfter(after, []byte{'\n'})
	for index := range beforeLines {
		if len(beforeLines[index]) != len(afterLines[index]) {
			t.Fatal("native offsets changed", index)
		}
	}
	items, state := contextFixtureProjection(t, db, encryptedCleanupTestID)
	for _, item := range items {
		text := item["item_json"].(string)
		id := item["item_id"].(string)
		if id == "user-1" || id == "user-2" {
			if !strings.Contains(text, `"text":"."`) {
				t.Fatal("projected short retry was not shortened", id)
			}
		} else if !strings.Contains(text, "\u4f60\u597d") {
			t.Fatal("original or successful request removed")
		}
		if !strings.Contains(text, "9007199254740993") {
			t.Fatal("unknown native metadata changed")
		}
	}
	otherAfter, otherStateAfter := contextFixtureProjection(t, db, "other")
	if !reflect.DeepEqual(other, otherAfter) || !reflect.DeepEqual(otherState, otherStateAfter) || !reflect.DeepEqual(boundary, state) {
		t.Fatal("other thread or projection boundary changed")
	}
	backup, _ := os.ReadFile(result.BackupPath)
	if !bytes.Equal(backup, original) {
		t.Fatal("backup was not exact")
	}
}

func TestRetryHistoryCodexDoesNotGuessMissingBridgeScopeOrReplaySuccessfulWork(t *testing.T) {
	for _, mode := range []string{"missing", "chain", "attempt", "unknown", "native-success"} {
		t.Run(mode, func(t *testing.T) {
			home, name, original, request, _ := codexBridgeRetryFixture(t)
			for index := range request.Failed {
				switch mode {
				case "missing":
					request.Failed[index].FailureKind = ""
				case "chain":
					request.Failed[index].ChainID = "other"
				case "attempt":
					request.Failed[index].AttemptID = request.Succeeded.AttemptID
				case "unknown":
					request.Failed[index].FailureKind = "unconfirmed"
				}
			}
			if mode == "native-success" {
				request.Succeeded.Succeeded = false
			}
			a := &Agent{codexHome: home, workDir: home}
			result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
			if err != nil || result.Requests != 0 {
				t.Fatal("unbound live error became cleanup evidence", result, err)
			}
			after, _ := os.ReadFile(name)
			if !bytes.Equal(after, original) {
				t.Fatal("unknown history was changed")
			}
		})
	}
}

func TestRetryHistoryCodexUnrelatedEmptyHistoryDoesNotBlockButRealReferencesDo(t *testing.T) {
	for _, mode := range []string{"empty", "shared", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			home, name, original, request, _ := codexBridgeRetryFixture(t)
			child := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
			other := filepath.Join(filepath.Dir(name), "rollout-2026-12-31T00-00-01-"+child+".jsonl")
			text := ""
			switch mode {
			case "shared":
				text = fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"history_base":{"thread_id":%q}}}`+"\n", child, encryptedCleanupTestID)
			case "corrupt":
				text = "{"
			}
			if err := os.WriteFile(other, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			a := &Agent{codexHome: home, workDir: home}
			result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
			if mode == "empty" {
				if err != nil || result.Requests != 2 {
					t.Fatal("an unrelated empty history blocked cleanup", result, err)
				}
			} else {
				if err == nil {
					t.Fatal("shared or nonempty unverifiable history was ignored")
				}
				after, _ := os.ReadFile(name)
				if !bytes.Equal(after, original) {
					t.Fatal("guard failure changed native history")
				}
			}
			still, _ := os.ReadFile(other)
			if string(still) != text {
				t.Fatal("another native thread was modified")
			}
		})
	}
}

func TestRetryHistoryCodexProjectionNormalizesOnlyNativeAPIRepresentation(t *testing.T) {
	for _, mode := range []string{"api-shape", "client-id", "unknown-missing", "unknown-changed", "different-text"} {
		t.Run(mode, func(t *testing.T) {
			home, name, original, request, db := codexBridgeRetryFixture(t)
			items, boundary := contextFixtureProjection(t, db, encryptedCleanupTestID)
			for _, row := range items {
				var item map[string]json.RawMessage
				if err := json.Unmarshal([]byte(row["item_json"].(string)), &item); err != nil {
					t.Fatal(err)
				}
				item["type"] = json.RawMessage(`"userMessage"`)
				item["clientId"] = json.RawMessage(`null`)
				if row["item_id"] == "user-1" {
					switch mode {
					case "client-id":
						item["clientId"] = json.RawMessage(`"another-client"`)
					case "unknown-missing":
						delete(item, "unknown")
					case "unknown-changed":
						item["unknown"] = json.RawMessage(`9007199254740992`)
					case "different-text":
						item["content"] = json.RawMessage(`[{"type":"text","text":"other input"}]`)
					}
				}
				raw, err := json.Marshal(item)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec("UPDATE thread_items SET item_json=? WHERE thread_id=? AND item_id=?", string(raw), encryptedCleanupTestID, row["item_id"]); err != nil {
					t.Fatal(err)
				}
			}
			beforeItems, _ := contextFixtureProjection(t, db, encryptedCleanupTestID)
			a := &Agent{codexHome: home, workDir: home}
			result, err := a.CleanRetryHistory(t.Context(), encryptedCleanupTestID, request)
			afterItems, afterBoundary := contextFixtureProjection(t, db, encryptedCleanupTestID)
			after, readErr := os.ReadFile(name)
			if readErr != nil || !reflect.DeepEqual(boundary, afterBoundary) {
				t.Fatal("native projection boundary changed", readErr)
			}
			if mode != "api-shape" {
				if err == nil || !bytes.Equal(after, original) || !reflect.DeepEqual(beforeItems, afterItems) {
					t.Fatal("non-representation projection mismatch was ignored", mode, err)
				}
				return
			}
			if err != nil || result.Requests != 2 || result.Bytes != 10 {
				t.Fatal("native API representation blocked cleanup", result, err)
			}
			for _, row := range afterItems {
				var item map[string]json.RawMessage
				if err := json.Unmarshal([]byte(row["item_json"].(string)), &item); err != nil {
					t.Fatal(err)
				}
				if string(item["type"]) != `"userMessage"` || string(item["clientId"]) != `null` || string(item["unknown"]) != "9007199254740993" {
					t.Fatal("projected API shape or unknown metadata was replaced")
				}
				_, text, _ := retryCodexMessage(json.RawMessage(row["item_json"].(string)), false)
				if (row["item_id"] == "user-1" || row["item_id"] == "user-2") && text != "." {
					t.Fatal("projected short input was not cleaned")
				}
			}
		})
	}
}
