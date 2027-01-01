package core

import (
	"fmt"
	"slices"
	"time"
)

// Adapters return these only for records changed by a committed native cleanup.
type RetryHistoryLocalEdit struct {
	AttemptID    string `json:"attempt_id"`
	EntryID      string `json:"entry_id"`
	Role         string `json:"role"`
	BeforeDigest string `json:"before_digest"`
	Content      string `json:"content"`
}

type retryHistoryLocalInput struct {
	id, digest string
}

func (e *Engine) addRetryHistoryInput(session *Session, content string) retryHistoryLocalInput {
	if !e.retryCleanupEnabled() {
		session.AddHistory("user", content)
		return retryHistoryLocalInput{}
	}
	id := queueToken()
	session.mu.Lock()
	session.History = append(session.History, HistoryEntry{ID: id, Role: "user", Content: content, Timestamp: time.Now()})
	session.mu.Unlock()
	return retryHistoryLocalInput{id, RecoveryContextDigest(content)}
}

func (e *Engine) addRetryHistoryResult(state *interactiveState, session *Session, content string) {
	state.mu.Lock()
	run := state.retryHistory
	var checkpoint *RetryHistoryCheckpoint
	if run != nil {
		checkpoint = run.current
	}
	state.mu.Unlock()
	if checkpoint == nil {
		session.AddHistory("assistant", content)
		return
	}
	id := queueToken()
	session.mu.Lock()
	session.History = append(session.History, HistoryEntry{ID: id, Role: "assistant", Content: content, Timestamp: time.Now()})
	session.mu.Unlock()
	state.mu.Lock()
	if state.retryHistory == run && run.current == checkpoint {
		checkpoint.LocalResultID, checkpoint.LocalResultDigest = id, RecoveryContextDigest(content)
	}
	state.mu.Unlock()
}

// Native input may contain sender/preamble text absent from local history. Its
// exact dispatch reference authorizes removing only that automatic local copy.
func (cp RetryHistoryCheckpoint) LocalHistoryEdit(role, before, after string) (RetryHistoryLocalEdit, bool) {
	edit := RetryHistoryLocalEdit{AttemptID: cp.AttemptID, Role: role}
	if cp.AttemptID == "" || cp.Succeeded {
		return edit, false
	}
	switch role {
	case "user":
		if cp.KeepRequest || cp.LocalInputID == "" || len(cp.LocalInputDigest) != 64 {
			return edit, false
		}
		edit.EntryID, edit.BeforeDigest = cp.LocalInputID, cp.LocalInputDigest
	case "assistant":
		if cp.LocalResultID == "" || cp.LocalResultDigest != RecoveryContextDigest(before) {
			return edit, false
		}
		edit.EntryID, edit.BeforeDigest, edit.Content = cp.LocalResultID, cp.LocalResultDigest, after
	default:
		return edit, false
	}
	return edit, true
}

func retryLocalHistoryCandidate(history []HistoryEntry, request RetryHistoryRequest, edits []RetryHistoryLocalEdit) ([]HistoryEntry, int, error) {
	if len(edits) == 0 {
		return slices.Clone(history), 0, nil
	}
	success := request.Succeeded
	if !request.NativeTerminal || !success.Succeeded || success.ThreadID == "" || success.StoreDigest == "" || success.ChainID == "" || success.AttemptID == "" || len(request.Failed) > 1000 || len(edits) > 2000 {
		return nil, 0, fmt.Errorf("local retry synchronization lacks a committed successful chain")
	}
	protected := map[string]bool{success.LocalInputID: true, success.LocalResultID: true}
	for _, cp := range request.Failed {
		if cp.KeepRequest {
			protected[cp.LocalInputID] = true
		}
	}
	allowed := make(map[string]RetryHistoryLocalEdit)
	for _, cp := range request.Failed {
		if cp.ThreadID != success.ThreadID || cp.StoreDigest != success.StoreDigest || cp.ChainID != success.ChainID || cp.AttemptID == "" || cp.AttemptID == success.AttemptID || cp.Succeeded {
			continue
		}
		for _, role := range []string{"user", "assistant"} {
			id, digest := cp.LocalInputID, cp.LocalInputDigest
			if role == "assistant" {
				id, digest = cp.LocalResultID, cp.LocalResultDigest
			}
			if id == "" || len(digest) != 64 || protected[id] {
				continue
			}
			ref := RetryHistoryLocalEdit{AttemptID: cp.AttemptID, EntryID: id, Role: role, BeforeDigest: digest}
			if previous, exists := allowed[id]; exists && previous != ref {
				return nil, 0, fmt.Errorf("local retry record has ambiguous dispatch references")
			}
			allowed[id] = ref
		}
	}
	byID := make(map[string]RetryHistoryLocalEdit, len(edits))
	for _, edit := range edits {
		ref, found := allowed[edit.EntryID]
		if !found || ref.AttemptID != edit.AttemptID || ref.Role != edit.Role || ref.BeforeDigest != edit.BeforeDigest || edit.Role == "user" && edit.Content != "" {
			return nil, 0, fmt.Errorf("local retry edit does not match its exact failed dispatch")
		}
		if previous, exists := byID[edit.EntryID]; exists && previous != edit {
			return nil, 0, fmt.Errorf("local retry edits disagree about the same record")
		}
		byID[edit.EntryID] = edit
	}
	seen := make(map[string]bool, len(byID))
	candidate := make([]HistoryEntry, 0, len(history))
	changes := 0
	for _, entry := range history {
		edit, found := byID[entry.ID]
		if !found {
			candidate = append(candidate, entry)
			continue
		}
		if seen[entry.ID] || entry.Role != edit.Role || entry.Compacted || HasRecoveredHistoryEnvelope(entry.Content) || RecoveryContextDigest(entry.Content) != edit.BeforeDigest && entry.Content != edit.Content || len(edit.Content) > len(entry.Content) {
			return nil, 0, fmt.Errorf("local retry history changed or has an ambiguous record identity")
		}
		seen[entry.ID] = true
		if entry.Content != edit.Content {
			changes++
		}
		if edit.Content != "" {
			entry.Content = edit.Content
			candidate = append(candidate, entry)
		}
	}
	return candidate, changes, nil
}

// Commit local edits and remove their receipt together. A retained committed
// receipt can retry this transaction without invoking an agent or native cleaner.
func settleRetryCleanupReceipt(session *Session, sm *SessionManager, id string) (int, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	session.mu.Lock()
	index := slices.IndexFunc(session.RetryCleanupReceipts, func(r RetryCleanupReceipt) bool { return r.ID == id })
	if index < 0 {
		session.mu.Unlock()
		return 0, nil
	}
	receipt := session.RetryCleanupReceipts[index]
	if receipt.Status != "committed" || sm.sessions[session.ID] != session || sm.activeSession[receipt.Source] != session.ID || session.AgentSessionID != receipt.Thread || session.ActiveProvider != receipt.Provider || len(receipt.LocalHistoryEdits) > 0 && receipt.Request.Succeeded.ThreadID != receipt.Thread {
		session.mu.Unlock()
		return 0, ErrSessionResumeUnsafe
	}
	previousHistory := slices.Clone(session.History)
	candidate, changes, err := retryLocalHistoryCandidate(previousHistory, receipt.Request, receipt.LocalHistoryEdits)
	if err != nil {
		session.mu.Unlock()
		return 0, err
	}
	previousReceipts := cloneRetryCleanupReceipts(session.RetryCleanupReceipts)
	session.History = candidate
	session.RetryCleanupReceipts = slices.Delete(session.RetryCleanupReceipts, index, index+1)
	session.mu.Unlock()
	if err := sm.persistLocked(); err != nil {
		session.mu.Lock()
		// Background output may append while the snapshot is being written.
		// Restore our edit without dropping that later output.
		if len(session.History) >= len(candidate) && slices.Equal(session.History[:len(candidate)], candidate) {
			session.History = append(previousHistory, session.History[len(candidate):]...)
		}
		session.RetryCleanupReceipts = previousReceipts
		session.mu.Unlock()
		return 0, err
	}
	return changes, nil
}
