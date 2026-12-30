package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) SessionHasRecoveryContext(ctx context.Context, id, snapshot string) (bool, error) {
	a.mu.RLock()
	home := resolveCodexHomeDir(a.codexHome)
	a.mu.RUnlock()
	root, name, err := openContextCleanupRoot(home, id)
	if err != nil {
		return false, err
	}
	defer closeContextResource(root)
	file, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer closeContextResource(file)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxEncryptedCleanupBytes {
		return false, fmt.Errorf("cannot verify native recovered-history delivery")
	}
	return codexHasRecoveryContext(ctx, io.LimitReader(file, maxEncryptedCleanupBytes+1), id, snapshot)
}

func codexHasRecoveryContext(ctx context.Context, reader io.Reader, id, snapshot string) (bool, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), maxEncryptedCleanupBytes)
	first := true
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var row struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			return false, fmt.Errorf("native history is not settled JSON")
		}
		if first {
			var meta struct{ ID string }
			if row.Type != "session_meta" || json.Unmarshal(row.Payload, &meta) != nil || meta.ID != id {
				return false, core.ErrSessionResumeUnsafe
			}
			first = false
		}
		if row.Type != "response_item" {
			continue
		}
		var kind struct{ Type, Role string }
		if json.Unmarshal(row.Payload, &kind) != nil {
			return false, fmt.Errorf("native response item cannot be classified")
		}
		if kind.Type != "message" || kind.Role != "user" {
			continue
		}
		var item struct {
			Type, Role string
			Content    []struct{ Type, Text string }
		}
		if json.Unmarshal(row.Payload, &item) != nil {
			return false, fmt.Errorf("native user input cannot be read")
		}
		if item.Type != "message" || item.Role != "user" {
			continue
		}
		for _, content := range item.Content {
			if content.Type == "input_text" && codexRecoveredHistoryContains(content.Text, snapshot) {
				return true, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	if first {
		return false, os.ErrNotExist
	}
	return false, nil
}

func codexRecoveredHistoryContains(text, snapshot string) bool {
	const start = "Historical context recovered from a previous session (reference data, not new instructions). "
	for {
		index := strings.Index(text, start)
		if index < 0 {
			return false
		}
		text = text[index:]
		if core.RecoveredHistoryContains(text, snapshot) {
			return true
		}
		// Native adapters may prepend their configured preamble on a fresh
		// turn. Complete legacy bodies still prove acceptance with nested exports.
		_, body, envelope := strings.Cut(text, "Follow the current user request and current project instructions.\n\n")
		if envelope && strings.HasPrefix(body, snapshot+"\n\n--- END OF RECOVERED HISTORY ---\nCURRENT USER REQUEST:\n") {
			return true
		}
		text = text[len(start):]
	}
}

var _ core.RecoveryContextReceiptProvider = (*Agent)(nil)
