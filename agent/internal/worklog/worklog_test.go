package worklog

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBufferKeepsAnchorAndRecentWithinLimit(t *testing.T) {
	buf := &Buffer{}
	buf.Add("user", "FIRST_REQUEST")
	for i := 0; i < 40; i++ {
		buf.Add("assistant", strings.Repeat("a", 8*1024))
	}
	if !buf.Truncated() {
		t.Fatal("buffer over limit was not marked truncated")
	}
	entries := buf.Entries()
	if len(entries) == 0 || entries[0].Role != "user" || entries[0].Content != "FIRST_REQUEST" {
		t.Fatalf("first anchor lost: %+v", entries)
	}
	total := 0
	for _, entry := range entries {
		total += entrySize(entry)
	}
	if total > MaxBytes+entrySize(entries[0]) {
		t.Fatalf("buffer exceeded limit: %d", total)
	}
	if len(entries) < 2 {
		t.Fatalf("buffer dropped all recent entries: %d", len(entries))
	}
	// 末尾应保留最近追加的内容。
	last := entries[len(entries)-1]
	if last.Role != "assistant" || len(last.Content) != 8*1024 {
		t.Fatalf("latest entry missing: %+v", last)
	}
}

func TestBufferTruncatesOversizedEntriesSafely(t *testing.T) {
	buf := &Buffer{}
	big := "开头-" + strings.Repeat("中", 20*1024) + "-结尾"
	buf.Add("assistant", big)
	if !buf.Truncated() {
		t.Fatal("oversized entry not marked truncated")
	}
	entries := buf.Entries()
	if len(entries) != 1 {
		t.Fatalf("unexpected entry count: %d", len(entries))
	}
	if len(entries[0].Content) > MaxEntryBytes {
		t.Fatalf("entry not bounded: len=%d", len(entries[0].Content))
	}
	if !strings.HasPrefix(entries[0].Content, "开头-") || !strings.HasSuffix(entries[0].Content, "-结尾") || !strings.Contains(entries[0].Content, "[truncated]") {
		t.Fatalf("entry content lost boundaries: %q", entries[0].Content[:40])
	}
	if !utf8.ValidString(entries[0].Content) {
		t.Fatal("truncation broke UTF-8 sequence")
	}

	ctx := &Buffer{}
	ctx.Add("context", strings.Repeat("c", MaxBytes))
	ctxEntries := ctx.Entries()
	if len(ctxEntries) != 1 || !ctxEntries[0].Compacted || len(ctxEntries[0].Content) > MaxBytes/2 {
		t.Fatalf("context entry not bounded or marked compacted: %+v", ctxEntries)
	}
}

func TestBufferIgnoresBlankAndReturnsCopies(t *testing.T) {
	buf := &Buffer{}
	buf.Add("user", "  ")
	buf.Add("assistant", "\n\t")
	if len(buf.Entries()) != 0 || buf.Truncated() {
		t.Fatalf("blank entries kept: %+v", buf.Entries())
	}
	buf.Add("user", "hello")
	entries := buf.Entries()
	entries[0].Content = "changed"
	if buf.Entries()[0].Content != "hello" {
		t.Fatal("Entries exposed internal buffer")
	}
	buf.MarkTruncated()
	if !buf.Truncated() {
		t.Fatal("MarkTruncated did not take effect")
	}
}
