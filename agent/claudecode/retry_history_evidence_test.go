package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func claudeBridgeRetryFixture(t *testing.T) (string, string, string, []byte, core.RetryHistoryRequest) {
	t.Helper()
	config, work := t.TempDir(), t.TempDir()
	dir := filepath.Join(config, "projects", encodeClaudeProjectKey(work))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, claudeRetryID+".jsonl")
	var data []byte
	appendRow := func(row map[string]any) { raw, _ := json.Marshal(row); data = append(data, append(raw, '\n')...) }
	appendRow(map[string]any{"type": "system", "subtype": "init", "sessionId": claudeRetryID})
	request := core.RetryHistoryRequest{NativeTerminal: true}
	parent := "root"
	prompt := "\u4f60\u597d"
	for i := 0; i < 4; i++ {
		cp := core.NewRetryHistoryCheckpoint(data, claudeRetryID, prompt)
		cp.StoreDigest = core.RecoveryContextDigest(name)
		cp.KeepRequest = i == 0
		cp.ChainID = "owned-queue"
		cp.AttemptID = fmt.Sprintf("attempt-%d", i)
		if i < 3 {
			cp.FailureKind = "rate_limit"
			request.Failed = append(request.Failed, cp)
		} else {
			cp.Succeeded = true
			request.Succeeded = cp
		}
		uid := fmt.Sprintf("user-%d", i)
		appendRow(map[string]any{"type": "user", "uuid": uid, "parentUuid": parent, "sessionId": claudeRetryID, "message": map[string]any{"role": "user", "content": prompt}, "unknown": json.Number("9007199254740993")})
		parent = uid
		if i == 3 {
			appendRow(map[string]any{"type": "assistant", "uuid": "final", "parentUuid": parent, "sessionId": claudeRetryID, "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "successful output"}}}})
		}
	}
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	return config, work, name, data, request
}

func TestRetryHistoryClaudeBridgeEvidenceCleansShortInputsWithoutNativeError(t *testing.T) {
	config, work, name, original, request := claudeBridgeRetryFixture(t)
	result, err := cleanClaudeRetryHistory(context.Background(), config, work, claudeRetryID, request, nil)
	if err != nil || result.Requests != 2 || result.Failures != 0 || result.Bytes != 10 || result.BackupPath == "" {
		t.Fatal("live Claude failures did not clean short requests", result, err)
	}
	after, _ := os.ReadFile(name)
	beforeLines, afterLines := bytes.SplitAfter(original, []byte{'\n'}), bytes.SplitAfter(after, []byte{'\n'})
	for index := range beforeLines {
		if len(beforeLines[index]) != len(afterLines[index]) {
			t.Fatal("Claude native offsets changed")
		}
		if len(beforeLines[index]) == 0 {
			continue
		}
		var before, after map[string]json.RawMessage
		_ = json.Unmarshal(beforeLines[index], &before)
		_ = json.Unmarshal(afterLines[index], &after)
		for _, field := range []string{"uuid", "parentUuid", "sessionId", "unknown"} {
			if !bytes.Equal(before[field], after[field]) {
				t.Fatal("Claude native links changed", field)
			}
		}
	}
	backup, _ := os.ReadFile(result.BackupPath)
	if !bytes.Equal(backup, original) {
		t.Fatal("Claude backup was not exact")
	}
}

func TestRetryHistoryClaudeRetainsUnknownBridgeErrorsAndManualRequests(t *testing.T) {
	for _, mode := range []string{"missing", "chain", "manual"} {
		t.Run(mode, func(t *testing.T) {
			config, work, name, original, request := claudeBridgeRetryFixture(t)
			for index := range request.Failed {
				switch mode {
				case "missing":
					request.Failed[index].FailureKind = ""
				case "chain":
					request.Failed[index].ChainID = "other"
				case "manual":
					request.Failed[index].KeepRequest = true
				}
			}
			result, err := cleanClaudeRetryHistory(context.Background(), config, work, claudeRetryID, request, nil)
			if err != nil || result.Requests != 0 {
				t.Fatal("unknown or manual request was selected", result, err)
			}
			after, _ := os.ReadFile(name)
			if !bytes.Equal(original, after) {
				t.Fatal("protected history was changed")
			}
		})
	}
}
