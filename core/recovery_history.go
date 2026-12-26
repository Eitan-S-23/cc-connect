package core

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// startSessionForRecovery preserves explicit fresh-start semantics even for
// adapters normally attached to a shared process. No backend is touched by
// /recover itself; the next user message starts the prepared conversation.
func startSessionForRecovery(ctx context.Context, agent Agent, session *Session, id string) (AgentSession, error) {
	if id == "" && (session.hasRecoveryContext() || session.wasRecovered()) {
		if starter, ok := agent.(RecoverySessionStarter); ok {
			return starter.StartRecoverySession(ctx)
		}
	}
	if starter, ok := agent.(ThreadProviderSwitcher); ok {
		if name := session.GetActiveProvider(); name != "" {
			return starter.StartProviderSession(ctx, id, name)
		}
	}
	return agent.StartSession(ctx, id)
}

// listSessionsForChat keeps native list failures from hiding readable local
// records. Every command uses the same ordering, including numeric selections.
func (e *Engine) listSessionsForChat(agent Agent, sm *SessionManager, key string) ([]AgentSessionInfo, error) {
	list, err := e.listAgentSessions(agent)
	if err != nil {
		list = nil // A partially read native list is not a complete listing.
	}
	list = e.applySessionFilter(list, sm, key)
	if err != nil && len(list) == 0 {
		return nil, err
	}
	if err != nil {
		slog.Warn("session list unavailable; showing this chat's recorded sessions", "agent", agent.Name())
	}
	return list, nil
}

func recordedSessionID(s *Session) string {
	id := s.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return "local:" + s.ID
	}
	return id
}

func findRecordedSession(sm *SessionManager, key, id string) *Session {
	for _, local := range sm.ListSessions(key) {
		if recordedSessionID(local) == id {
			return local
		}
	}
	return nil
}

func recoveryContext(ctx context.Context, agent Agent, target recoveryTarget) (SessionRecoveryContext, error) {
	nativeID := !strings.HasPrefix(target.ID, "local:") && target.ID != "" && target.ID != ContinueSession
	if nativeID {
		if provider, ok := agent.(SessionRecoveryProvider); ok {
			// A specialized exporter can detect broken ancestry/opaque state. Its
			// errors must not silently become a seemingly complete chat-only recovery.
			return provider.GetSessionRecoveryContext(ctx, target.ID)
		}
		if provider, ok := agent.(HistoryProvider); ok {
			entries, err := provider.GetSessionHistory(ctx, target.ID, 0)
			if ctx.Err() != nil {
				return SessionRecoveryContext{}, ctx.Err()
			}
			if err == nil && len(entries) > 0 {
				if history := formatRecoveryHistory(entries); history.Text != "" {
					return history, nil
				}
			}
			if err != nil {
				slog.Warn("recovery: native chat history unavailable; using recorded conversation", "agent", agent.Name())
				if target.local == nil {
					return SessionRecoveryContext{}, err
				}
			}
		}
	}
	if target.local == nil {
		return SessionRecoveryContext{}, nil
	}
	target.local.mu.Lock()
	entries := make([]HistoryEntry, 0, len(target.local.History)+1)
	if target.local.RecoveryContext != "" {
		entries = append(entries, HistoryEntry{Role: "context", Content: target.local.RecoveryContext, Compacted: target.local.RecoveryTruncated})
	}
	entries = append(entries, target.local.History...)
	target.local.mu.Unlock()
	return formatRecoveryHistory(entries), ctx.Err()
}

const recoveryHistoryLimit = 128 * 1024
const recoveryEntryLimit = 16 * 1024

// Keep the initial request and a bounded recent tail. The source stays intact.
func formatRecoveryHistory(entries []HistoryEntry) SessionRecoveryContext {
	result := SessionRecoveryContext{ChatOnly: true}
	var first string
	var tail []string
	size := 0
	for _, entry := range entries {
		result.Truncated = result.Truncated || entry.Compacted
		role := entry.Role
		switch role {
		case "user", "assistant", "context", "tool call", "tool result":
		default:
			continue
		}
		content := strings.TrimSpace(entry.Content)
		if content == "" {
			continue
		}
		limit := recoveryEntryLimit
		if role == "context" {
			limit = recoveryHistoryLimit / 2
		}
		if len(content) > limit {
			content = recoveryUTF8Prefix(content, limit/2) + "\n[truncated]\n" + recoveryUTF8Suffix(content, limit/2-32)
			result.Truncated = true
		}
		block := "[" + role + "]\n" + content + "\n\n"
		if first == "" && (role == "user" || role == "context") {
			first = block
		} else {
			tail = append(tail, block)
			size += len(block)
		}
		for size+len(first) > recoveryHistoryLimit && len(tail) > 0 {
			size -= len(tail[0])
			tail = tail[1:]
			result.Truncated = true
		}
	}
	result.Text = first + strings.Join(tail, "")
	return result
}

func recoveryUTF8Prefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func recoveryUTF8Suffix(text string, limit int) string {
	start := max(0, len(text)-limit)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

// Agents without a native listing still expose recorded conversations through
// /list and its recovery mode. Local-only IDs are UI references, never passed
// to an adapter as backend IDs. Only the current chat's records are accessible.
func appendRecordedSessions(list []AgentSessionInfo, sm *SessionManager, key string) []AgentSessionInfo {
	if sm == nil || key == "" {
		return list
	}
	seen := make(map[string]bool, len(list))
	rows := make([]AgentSessionInfo, 0, len(list))
	for _, row := range list {
		if row.ID == "" || row.ID == ContinueSession || seen[row.ID] {
			continue
		}
		rows = append(rows, row)
		seen[row.ID] = true
	}
	nativeCount := len(rows)
	for _, local := range sm.ListSessions(key) {
		local.mu.Lock()
		id := local.AgentSessionID
		if id == "" || id == ContinueSession {
			id = "local:" + local.ID
		}
		if !seen[id] && (len(local.History) > 0 || local.RecoveryContext != "") {
			name := local.Name
			if name == "" || name == "default" || name == "session" {
				for _, entry := range local.History {
					if entry.Role == "user" && strings.TrimSpace(entry.Content) != "" && !sensitiveReview.MatchString(entry.Content) {
						name = recoveryUTF8Prefix(strings.TrimSpace(entry.Content), 160)
						break
					}
				}
			}
			rows = append(rows, AgentSessionInfo{ID: id, Summary: name, MessageCount: len(local.History), ModifiedAt: local.UpdatedAt})
			seen[id] = true
		}
		local.mu.Unlock()
	}
	// Native indices are shared with /switch, /delete and /recover. Only sort the supplement.
	recorded := rows[nativeCount:]
	sort.SliceStable(recorded, func(i, j int) bool { return recorded[i].ModifiedAt.After(recorded[j].ModifiedAt) })
	return rows
}

// Keep the pending recovery copy until both Send and its event producer have
// settled. A result can precede a child-process exit or a delayed RPC failure.
// Drain while waiting so a full event channel cannot deadlock the producer.
func settleRecoveryTurn(ctx context.Context, as AgentSession, sent <-chan error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var ready <-chan error
	if waiter, ok := as.(TurnCompletionWaiter); ok {
		done := make(chan error, 1)
		ready = done
		go func() { done <- waiter.WaitForTurnCompletion(ctx) }()
	}
	events := as.Events()
	var failed error
	for sent != nil || ready != nil {
		select {
		case err := <-sent:
			sent = nil
			if err != nil {
				failed = err
			}
		case err := <-ready:
			ready = nil
			if err != nil {
				return err
			}
		case event, open := <-events:
			if !open {
				events = nil
			} else if event.Error != nil {
				failed = event.Error
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// A producer can finish while its terminal error remains buffered.
	for events != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, open := <-events:
			if !open {
				events = nil
			} else if event.Error != nil {
				failed = event.Error
			}
		default:
			return failed
		}
	}
	if failed != nil {
		return failed
	}
	if !as.Alive() {
		return fmt.Errorf("agent session closed before recovery completed")
	}
	return nil
}
