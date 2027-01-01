package codex

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/google/uuid"
)

func (a *Agent) IsContextWindowExceeded(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "context_length_exceeded") || strings.Contains(text, "context_window_exceeded") ||
		strings.Contains(text, "codex ran out of room in the model's context window")
}

// Use the native app-server maintenance RPC even for an exec-backed chat. This
// changes no configured backend, provider, permission mode or conversation.
func (a *Agent) StartContextMaintenance(ctx context.Context, id, provider string) (core.AgentSession, error) {
	if a.protectionEnabled() {
		return nil, credentialguard.ErrRuntime
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || len(id) != 36 {
		return nil, fmt.Errorf("%w: maintenance requires a complete saved thread ID", core.ErrSessionResumeUnsafe)
	}
	a.mu.RLock()
	home, dir := a.codexHome, a.workDir
	a.mu.RUnlock()
	if _, err := originalThreadProvider(home, dir, id); err != nil {
		return nil, fmt.Errorf("%w: %v", core.ErrSessionResumeUnsafe, err)
	}
	if err := reconcileContextRepair(ctx, resolveCodexHomeDir(home), id, true); err != nil {
		return nil, err
	}
	session, err := a.startProviderSession(ctx, id, provider, true)
	if err != nil {
		return nil, err
	}
	if session.CurrentSessionID() != id {
		_ = session.Close()
		return nil, core.ErrSessionResumeUnsafe
	}
	if reported, ok := session.(interface{ GetWorkDir() string }); ok && dir != "" {
		want, wantErr := filepath.EvalSymlinks(dir)
		actual, actualErr := filepath.EvalSymlinks(reported.GetWorkDir())
		rel, relErr := filepath.Rel(want, actual)
		if wantErr != nil || actualErr != nil || relErr != nil || rel != "." {
			_ = session.Close()
			return nil, fmt.Errorf("%w: maintenance resumed a different workspace", core.ErrSessionResumeUnsafe)
		}
	}
	return session, nil
}

var _ core.ContextWindowErrorClassifier = (*Agent)(nil)
var _ core.ContextMaintenanceStarter = (*Agent)(nil)
