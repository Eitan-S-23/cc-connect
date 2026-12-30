package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// A checkpoint pins an exact native prefix, not a substring search in history.
// The first request is retained even if that attempt failed.
type RetryHistoryCheckpoint struct {
	ThreadID     string `json:"thread_id"`
	Offset       int64  `json:"offset"`
	PrefixDigest string `json:"prefix_digest"`
	PromptDigest string `json:"prompt_digest"`
	StoreDigest  string `json:"store_digest"`
	KeepRequest  bool   `json:"keep_request,omitempty"`
	ChainID      string `json:"chain_id,omitempty"`
	AttemptID    string `json:"attempt_id,omitempty"`
	FailureKind  string `json:"failure_kind,omitempty"`
	Succeeded    bool   `json:"succeeded,omitempty"`
}

type RetryHistoryRequest struct {
	Failed         []RetryHistoryCheckpoint
	Succeeded      RetryHistoryCheckpoint
	NativeTerminal bool
}

type RetryHistoryResult struct {
	Requests, Failures, Bytes int
	BackupPath                string
}

type RetryHistoryCheckpointProvider interface {
	CaptureRetryHistory(context.Context, string) (RetryHistoryCheckpoint, error)
}

// Called only after a genuine terminal success and exclusive runtime teardown.
// Adapters independently corroborate pure failures and preserve native links.
type SessionRetryHistoryCleaner interface {
	CleanRetryHistory(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error)
}

func NewRetryHistoryCheckpoint(data []byte, id, prompt string) RetryHistoryCheckpoint {
	return RetryHistoryCheckpoint{ThreadID: id, Offset: int64(len(data)), PrefixDigest: RecoveryContextDigest(string(data)), PromptDigest: RecoveryContextDigest(prompt)}
}

func ValidateRetryHistoryCheckpoint(data []byte, id string, cp RetryHistoryCheckpoint) error {
	if err := validateRetryHistoryBoundary(data, id, cp); err != nil {
		return err
	}
	if RecoveryContextDigest(string(data[:cp.Offset])) != cp.PrefixDigest {
		return fmt.Errorf("retry history prefix changed or belongs to another native thread")
	}
	return nil
}

func validateRetryHistoryBoundary(data []byte, id string, cp RetryHistoryCheckpoint) error {
	if id == "" || cp.ThreadID != id || cp.Offset < 0 || cp.Offset > int64(len(data)) || len(cp.PromptDigest) != 64 || cp.Offset > 0 && data[cp.Offset-1] != '\n' {
		return fmt.Errorf("retry history prefix changed or belongs to another native thread")
	}
	return nil
}

func ValidateRetryHistoryRequest(data []byte, id string, request RetryHistoryRequest) error {
	if !request.NativeTerminal || len(request.Failed) == 0 || len(request.Failed) > 1000 {
		return fmt.Errorf("retry cleanup requires a confirmed native success and a bounded failed chain")
	}
	previous := int64(-1)
	h := sha256.New()
	hashed := int64(0)
	for _, cp := range append(slices.Clone(request.Failed), request.Succeeded) {
		if err := validateRetryHistoryBoundary(data, id, cp); err != nil {
			return err
		}
		if cp.Offset <= previous {
			return fmt.Errorf("retry attempt boundaries are not distinct and ordered")
		}
		_, _ = h.Write(data[hashed:cp.Offset])
		if hex.EncodeToString(h.Sum(nil)) != cp.PrefixDigest {
			return fmt.Errorf("retry history prefix changed or belongs to another native thread")
		}
		hashed = cp.Offset
		previous = cp.Offset
	}
	if len(data) == 0 || !bytes.HasSuffix(data, []byte{'\n'}) {
		return fmt.Errorf("native retry history is not settled")
	}
	return nil
}

type retryHistoryRun struct {
	failed     []RetryHistoryCheckpoint
	current    *RetryHistoryCheckpoint
	succeeded  *RetryHistoryCheckpoint
	keepNext   bool
	chainID    string
	lastResult *RetryHistoryCheckpoint
}

func (e *Engine) retryCleanupEnabled() bool {
	return e.projectState != nil && e.projectState.RetryCleanupEnabled()
}

func (e *Engine) beginRetryHistory(state *interactiveState, msg *Message) {
	command := "autoretry"
	if msg.queueReceipt != nil {
		command = "queue"
	}
	allowed := !e.relayCommandDisabled(command, msg.UserID)
	state.mu.Lock()
	defer state.mu.Unlock()
	state.retryHistory = nil
	if !allowed || !e.retryCleanupEnabled() || msg.FromHeartbeat || msg.schedule != nil || msg.relayTurn != nil || msg.relaySetup != nil || msg.relayFollowup != nil {
		return
	}
	if _, ok := state.agent.(SessionRetryHistoryCleaner); !ok {
		return
	}
	run := &retryHistoryRun{keepNext: true, chainID: queueToken()}
	if receipt := msg.queueReceipt; receipt != nil {
		run.failed, run.keepNext = slices.Clone(receipt.retryFailures), receipt.original
		run.chainID = receipt.id
	}
	state.retryHistory = run
}

func (e *Engine) captureRetryHistory(state *interactiveState, as AgentSession, prompt string, media bool) {
	state.mu.Lock()
	run := state.retryHistory
	state.mu.Unlock()
	provider, supported := as.(RetryHistoryCheckpointProvider)
	if run == nil || media || !supported || !e.retryCleanupEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	cp, err := provider.CaptureRetryHistory(ctx, prompt)
	cancel()
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.retryHistory != run {
		return
	}
	run.current, run.succeeded, run.lastResult = nil, nil, nil
	if err == nil && cp.ThreadID != "" && cp.Offset >= 0 {
		cp.KeepRequest, run.keepNext = run.keepNext, false
		cp.ChainID, cp.AttemptID = run.chainID, queueToken()
		run.current = &cp
	}
}

func (state *interactiveState) finishRetryHistoryLocked(success bool, failures ...error) {
	run := state.retryHistory
	if run == nil || run.current == nil {
		if run != nil {
			run.lastResult = nil
		}
		if success && state.queueReceipt != nil {
			state.queueReceipt.retryFailures = nil
		}
		return
	}
	cp := *run.current
	run.current = nil
	if success {
		cp.Succeeded = true
		run.succeeded = &cp
	} else if len(run.failed) < 1000 {
		if len(failures) > 0 {
			cp.FailureKind = retryHistoryFailureKind(failures[0])
		}
		if len(run.failed) == 0 || run.failed[len(run.failed)-1].Offset < cp.Offset {
			run.failed = append(run.failed, cp)
		}
	}
	run.lastResult = &cp
	if state.queueReceipt != nil {
		state.queueReceipt.retryFailures = slices.Clone(run.failed)
	}
}

func retryHistoryNeedsSettlement(state *interactiveState) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.retryHistory != nil && len(state.retryHistory.failed) > 0 && state.retryHistory.current != nil
}

// This maintenance point precedes both FIFO drain and the persistent queue's
// next claim. A stopped/switched conversation never becomes an implicit resume.
func (e *Engine) completeRetryHistory(state *interactiveState, session *Session, sm *SessionManager, key string, gen uint64) {
	state.mu.Lock()
	run, agent, as := state.retryHistory, state.agent, state.agentSession
	p, rc, source, actor := state.platform, state.replyCtx, state.ccSessionKey, state.currentUserID
	blocked := state.stopped || state.attentionStopRequested || state.pending != nil || state.pendingUserInput != nil
	command := "autoretry"
	if state.queueReceipt != nil {
		command = "queue"
	}
	var request RetryHistoryRequest
	if run != nil && run.succeeded != nil {
		request = RetryHistoryRequest{slices.Clone(run.failed), *run.succeeded, true}
	}
	state.mu.Unlock()
	cleaner, supported := agent.(SessionRetryHistoryCleaner)
	if blocked || e.relayCommandDisabled(command, actor) || !supported || !e.retryCleanupEnabled() || len(request.Failed) == 0 || as == nil || e.ctx.Err() != nil {
		return
	}
	id, selection := session.GetAgentSessionID(), session.GetExplicitActivatedAt()
	if !session.ownsTurn(gen) || session.historyBlocked() || as.CurrentSessionID() != id || !contextSelectionCurrent(sm, source, session, id, selection) {
		return
	}
	session.mu.Lock()
	previousProtection := session.ContextProtectedThreadID
	session.ContextProtectedThreadID = id
	session.mu.Unlock()
	if err := sm.SaveChecked(); err != nil {
		session.mu.Lock()
		session.ContextProtectedThreadID = previousProtection
		session.mu.Unlock()
		e.send(p, rc, e.i18n.T(MsgRetryCleanupFailed))
		return
	}
	if err := e.closeContextMaintenanceRuntime(key, state, id); err != nil {
		state.mu.Lock()
		state.recoveryQueueHeld = true
		state.mu.Unlock()
		e.queue.pauseRetryMaintenance(session.ID)
		e.send(p, rc, e.i18n.T(MsgRetryCleanupUnsafe))
		return
	}
	sm.mu.Lock()
	current := sm.activeSession[source] == session.ID && sm.sessions[session.ID] == session && session.ownsTurn(gen) &&
		session.GetAgentSessionID() == id && session.GetExplicitActivatedAt().Equal(selection) && !state.isStopped()
	var result RetryHistoryResult
	var err error
	if current && e.retryCleanupEnabled() {
		ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
		result, err = cleaner.CleanRetryHistory(ctx, id, request)
		cancel()
	}
	sm.mu.Unlock()
	if !current {
		return
	}
	if err != nil {
		slog.Warn("retry history cleanup refused", "project", e.name, "thread", id, "error", e.contextMaintenanceError(agent, err))
		message := MsgRetryCleanupFailed
		if errors.Is(err, ErrRetryHistoryBackupBudget) {
			message = MsgRetryCleanupBackupFull
		}
		e.send(p, rc, e.i18n.T(message))
	} else {
		if result.Requests+result.Failures > 0 {
			e.send(p, rc, e.i18n.Tf(MsgRetryCleanupDone, result.Requests, result.Failures, result.Bytes, id, result.BackupPath))
		}
	}
	// The work already succeeded. Retain refused native content, but do not
	// retry the same maintenance after every subsequent successful queue turn.
	state.mu.Lock()
	if state.retryHistory == run {
		run.failed, run.succeeded, run.lastResult = nil, nil, nil
		if state.queueReceipt != nil {
			state.queueReceipt.retryFailures = nil
		}
	}
	state.mu.Unlock()
	// Restore only the exact selected thread, keeping the originating chat and
	// its pending input. No work prompt is sent by maintenance itself.
	if state.isStopped() || !session.ownsTurn(gen) || !contextSelectionCurrent(sm, source, session, id, selection) {
		return
	}
	e.injectContextMaintenanceEnvironment(agent, p, source)
	restored := e.getOrCreateInteractiveStateWithPolicy(key, p, rc, session, sm, agent, source, true, state)
	restored.mu.Lock()
	runtime := restored.agentSession
	restored.currentUserID = actor
	restored.mu.Unlock()
	if restored != state || runtime == nil || runtime.CurrentSessionID() != id || !runtime.Alive() {
		state.mu.Lock()
		state.recoveryQueueHeld = true
		state.mu.Unlock()
		e.queue.pauseRetryMaintenance(session.ID)
		e.send(p, rc, e.i18n.T(MsgRetryCleanupUnsafe))
	}
}

func (q *sessionQueue) pauseRetryMaintenance(conversation string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := slices.Clone(q.items)
	for i, item := range items {
		if item.Conversation == conversation {
			items[i].Paused = true
			items[i].Revision = queueToken()
		}
	}
	if err := q.storeLocked(items); err != nil {
		q.items = items
		slog.Error("pause unsafe retry maintenance", "error", err)
	}
}
