package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePiWorkLogFixture(t *testing.T, workDir, id, content string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := piSessionDir(workDir)
	if dir == "" {
		t.Fatal("cannot resolve pi session dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "2026-12-26T00-00-00-000Z_"+id+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPiWorkLogExportsToolsResultsAndCompaction(t *testing.T) {
	work := t.TempDir()
	lines := []string{
		`{"type":"session","id":"pi-worklog-session"}`,
		`{"type":"message","message":{"role":"user","content":"PI_INITIAL_REQUEST"}}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"thinking","thinking":"SECRET_PI_THINKING"},{"type":"text","text":"PI_VISIBLE_REPORT"},{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"PI_BASH_CMD"}}]}}`,
		`{"type":"message","message":{"role":"toolResult","toolCallId":"call-1","toolName":"bash","content":[{"type":"text","text":"PI_TOOL_OUTPUT"}]}}`,
		`{"type":"compaction","summary":"PI_COMPACT_SUMMARY"}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"PI_FINAL_REPORT"}]}}`,
	}
	writePiWorkLogFixture(t, work, "pi-worklog-session", strings.Join(lines, "\n")+"\n")
	a := &Agent{workDir: work}
	got, err := a.GetSessionWorkLog(context.Background(), "pi-worklog-session")
	if err != nil {
		t.Fatal(err)
	}
	wantRoles := []string{"user", "assistant", "tool call", "tool result", "context", "assistant"}
	if len(got.Entries) != len(wantRoles) || !got.Truncated {
		t.Fatalf("entries=%+v truncated=%v", got.Entries, got.Truncated)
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
	for _, want := range []string{"PI_INITIAL_REQUEST", "PI_VISIBLE_REPORT", "PI_BASH_CMD", "PI_TOOL_OUTPUT", "PI_COMPACT_SUMMARY", "PI_FINAL_REPORT"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in work log: %s", want, joined)
		}
	}
	if strings.Contains(joined, "SECRET_PI_THINKING") {
		t.Fatal("work log exported thinking content")
	}

	// 既有 readPiHistory 语义保持不变：不包含工具调用与工具结果。
	history, err := readPiHistory(context.Background(), filepath.Join(piSessionDir(work), "2026-12-26T00-00-00-000Z_pi-worklog-session.jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range history {
		if strings.Contains(entry.Content, "PI_TOOL_OUTPUT") || strings.Contains(entry.Content, "PI_BASH_CMD") {
			t.Fatalf("readPiHistory changed behavior: %+v", history)
		}
	}
}

func TestPiWorkLogMissingAndCancelledFailSafely(t *testing.T) {
	work := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a := &Agent{workDir: work}
	got, err := a.GetSessionWorkLog(context.Background(), "missing-session")
	if err != nil || len(got.Entries) != 0 {
		t.Fatalf("missing session should return empty snapshot without error: %+v %v", got, err)
	}
	writePiWorkLogFixture(t, work, "pi-cancel-session", `{"type":"message","message":{"role":"user","content":"PI_CONTENT"}}`+"\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.GetSessionWorkLog(ctx, "pi-cancel-session"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
}
