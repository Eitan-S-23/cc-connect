package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeClaudeWorkLogFixture(t *testing.T, workDir, id, content string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectKey(workDir))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClaudeWorkLogExportsReadableWorkAndSkipsPrivateBlocks(t *testing.T) {
	work := t.TempDir()
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"CLAUDE_INITIAL_REQUEST"}}`,
		`{"type":"system","subtype":"compact_boundary"}`,
		`{"type":"user","isCompactSummary":true,"message":{"role":"user","content":"CLAUDE_COMPACT_SUMMARY"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"SECRET_THINKING"},{"type":"text","text":"CLAUDE_VISIBLE_REPORT"},{"type":"tool_use","id":"tool-1","name":"Bash","input":{"command":"CLAUDE_BASH_CMD"}},{"type":"tool_use","id":"tool-2","name":"Read","input":{"file_path":"CLAUDE_READ_FILE"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":[{"type":"text","text":"CLAUDE_TOOL_OUTPUT"}]},{"type":"text","text":"CLAUDE_USER_FOLLOWUP"}]}}`,
		`{"type":"user","isApiErrorMessage":true,"message":{"role":"user","content":"SYNTHETIC_API_ERROR"}}`,
		`{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"SYNTHETIC_MODEL_ERROR"}]}}`,
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"HIDDEN_META_TEXT"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"image","source":{"type":"base64","data":"SECRET_IMAGE_DATA"}},{"type":"text","text":"CLAUDE_FINAL_REPORT"}]}}`,
	}
	writeClaudeWorkLogFixture(t, work, "worklog-session", strings.Join(lines, "\n")+"\n")
	a := &Agent{workDir: work, activeIdx: -1}
	got, err := a.GetSessionWorkLog(context.Background(), "worklog-session")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated {
		t.Fatal("compaction summary did not mark the work log truncated")
	}
	wantRoles := []string{"user", "context", "assistant", "tool call", "tool call", "tool result", "user", "assistant"}
	if len(got.Entries) != len(wantRoles) {
		t.Fatalf("entries=%+v", got.Entries)
	}
	for i, role := range wantRoles {
		if got.Entries[i].Role != role {
			t.Fatalf("entry %d role=%q, want %q", i, got.Entries[i].Role, role)
		}
	}
	joined := ""
	for _, entry := range got.Entries {
		joined += entry.Content + "\n"
	}
	for _, want := range []string{"CLAUDE_INITIAL_REQUEST", "CLAUDE_COMPACT_SUMMARY", "CLAUDE_VISIBLE_REPORT", "CLAUDE_BASH_CMD", "CLAUDE_READ_FILE", "CLAUDE_TOOL_OUTPUT", "CLAUDE_USER_FOLLOWUP", "CLAUDE_FINAL_REPORT"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in work log: %s", want, joined)
		}
	}
	for _, forbidden := range []string{"SECRET_THINKING", "SYNTHETIC_API_ERROR", "SYNTHETIC_MODEL_ERROR", "HIDDEN_META_TEXT", "SECRET_IMAGE_DATA"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("work log exported %q", forbidden)
		}
	}
	// 既有 GetSessionHistory 语义保持不变：只返回文本内容。
	history, err := a.GetSessionHistory(context.Background(), "worklog-session", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range history {
		if strings.Contains(entry.Content, "CLAUDE_TOOL_OUTPUT") || strings.Contains(entry.Content, "CLAUDE_BASH_CMD") {
			t.Fatalf("GetSessionHistory changed behavior: %+v", history)
		}
	}
}

func TestClaudeWorkLogHandlesLargeLinesAndFailsOnMissingOrCancel(t *testing.T) {
	work := t.TempDir()
	big := strings.Repeat("x", 300*1024)
	line, _ := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": "BIG_" + big}},
		},
	})
	path := writeClaudeWorkLogFixture(t, work, "worklog-large", string(line)+"\n")
	a := &Agent{workDir: work, activeIdx: -1}
	got, err := a.GetSessionWorkLog(context.Background(), "worklog-large")
	if err != nil || len(got.Entries) != 1 || !got.Truncated || len(got.Entries[0].Content) > 16*1024+64 || !strings.HasPrefix(got.Entries[0].Content, "BIG_") {
		t.Fatalf("large work log=%+v err=%v", got, err)
	}
	if _, err := a.GetSessionHistory(context.Background(), "worklog-large", 0); err == nil {
		t.Fatal("GetSessionHistory scanner limit changed")
	}

	if _, err := a.GetSessionWorkLog(context.Background(), "../escape"); err == nil {
		t.Fatal("invalid session ID accepted")
	}
	if _, err := a.GetSessionWorkLog(context.Background(), "missing-session"); err == nil {
		t.Fatal("missing session file returned no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.GetSessionWorkLog(ctx, "worklog-large"); err == nil {
		t.Fatal("cancelled work log read succeeded")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
