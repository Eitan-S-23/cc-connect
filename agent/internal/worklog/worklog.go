// Package worklog 为会话交接构造有界、可读的原生工作记录快照缓冲。
// 它只保存可读角色（user/assistant/context/tool call/tool result），按与
// 核心恢复上下文一致的总量/单条上限截断，并记录是否发生过压缩、截断或条目省略。
package worklog

import (
	"strings"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
)

const (
	MaxBytes      = 128 * 1024
	MaxEntryBytes = 16 * 1024
)

// Buffer 保留首条 user/context 锚点与最近的条目，避免无限增长。
type Buffer struct {
	first     *core.HistoryEntry
	recent    []core.HistoryEntry
	bytes     int
	truncated bool
}

func entrySize(entry core.HistoryEntry) int {
	// 与 core.formatRecoveryHistory 的 "[role]\n" + content + "\n\n" 对齐。
	return len(entry.Role) + 5 + len(entry.Content)
}

// Add 追加一条可读工作记录，空白内容会被忽略。
func (b *Buffer) Add(role, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	limit := MaxEntryBytes
	if role == "context" {
		limit = MaxBytes / 2
	}
	if len(text) > limit {
		text = utf8Prefix(text, limit/2) + "\n[truncated]\n" + utf8Suffix(text, limit/2-32)
		b.truncated = true
	}
	entry := core.HistoryEntry{Role: role, Content: text}
	if role == "context" {
		entry.Compacted = true
	}
	if b.first == nil && (role == "user" || role == "context") {
		b.first = &entry
		return
	}
	b.recent = append(b.recent, entry)
	b.bytes += entrySize(entry)
	for b.total() > MaxBytes && len(b.recent) > 0 {
		b.bytes -= entrySize(b.recent[0])
		b.recent = b.recent[1:]
		b.truncated = true
	}
}

func (b *Buffer) total() int {
	total := b.bytes
	if b.first != nil {
		total += entrySize(*b.first)
	}
	return total
}

// MarkTruncated 标记来源历史已被压缩或截断。
func (b *Buffer) MarkTruncated() { b.truncated = true }

// Truncated 报告是否发生过压缩、截断或条目省略。
func (b *Buffer) Truncated() bool { return b.truncated }

// Entries 返回按原始顺序排列的工作记录副本。
func (b *Buffer) Entries() []core.HistoryEntry {
	out := make([]core.HistoryEntry, 0, 1+len(b.recent))
	if b.first != nil {
		out = append(out, *b.first)
	}
	return append(out, b.recent...)
}

func utf8Prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Suffix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
