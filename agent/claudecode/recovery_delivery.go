package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

const maxClaudeMaintenanceBytes = 128 << 20

func (cs *claudeSession) IsFreshRecoverySession(id string) bool {
	return cs.freshRecovery && cs.alive.Load() && !cs.recoveryInputStarted.Load() && id == cs.CurrentSessionID()
}

func (cs *claudeSession) SessionHasRecoveryContext(ctx context.Context, id, snapshot string) (bool, error) {
	if id == "" || id != cs.CurrentSessionID() || cs.sessionConfigDir == "" {
		return false, core.ErrSessionResumeUnsafe
	}
	dir := findProjectDirInConfigDir(cs.sessionConfigDir, cs.workDir)
	if dir == "" || strings.ContainsAny(id, "/\\:") {
		return false, fmt.Errorf("claudecode: native recovery history is unavailable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer closeClaudeRetryResource(root)
	file, err := root.Open(id + ".jsonl")
	if err != nil {
		return false, err
	}
	defer closeClaudeRetryResource(file)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxClaudeMaintenanceBytes {
		return false, fmt.Errorf("claudecode: cannot verify native recovery history")
	}
	return claudeHasRecoveryContext(ctx, io.LimitReader(file, maxClaudeMaintenanceBytes+1), id, snapshot)
}

func (a *Agent) SessionHasRecoveryContext(ctx context.Context, id, snapshot string) (bool, error) {
	configDir, workDir, err := a.sessionStorePaths()
	if err != nil {
		return false, err
	}
	cs := &claudeSession{sessionConfigDir: configDir, workDir: filepath.Clean(workDir)}
	cs.sessionID.Store(id)
	return cs.SessionHasRecoveryContext(ctx, id, snapshot)
}

func claudeHasRecoveryContext(ctx context.Context, reader io.Reader, id, snapshot string) (bool, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), maxClaudeMaintenanceBytes)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		var row struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			return false, fmt.Errorf("claudecode: native history is not settled JSON")
		}
		if row.SessionID != "" && row.SessionID != id {
			return false, core.ErrSessionResumeUnsafe
		}
		if row.Type != "user" || row.Sidechain || row.Message.Role != "user" {
			continue
		}
		if core.RecoveredHistoryContainsAnywhere(extractTextContent(row.Message.Content), snapshot) {
			return true, nil
		}
	}
	return false, scanner.Err()
}

var _ core.FreshRecoverySession = (*claudeSession)(nil)
var _ core.RecoveryContextReceiptProvider = (*claudeSession)(nil)
var _ core.RecoveryContextReceiptProvider = (*Agent)(nil)
