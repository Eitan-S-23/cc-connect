package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// A checkpoint pins an exact native prefix, not a substring search in history.
// The first request is retained even if that attempt failed.
type RetryHistoryCheckpoint struct {
	ThreadID          string `json:"thread_id"`
	Offset            int64  `json:"offset"`
	PrefixDigest      string `json:"prefix_digest"`
	PromptDigest      string `json:"prompt_digest"`
	StoreDigest       string `json:"store_digest"`
	KeepRequest       bool   `json:"keep_request,omitempty"`
	ChainID           string `json:"chain_id,omitempty"`
	AttemptID         string `json:"attempt_id,omitempty"`
	FailureKind       string `json:"failure_kind,omitempty"`
	Succeeded         bool   `json:"succeeded,omitempty"`
	LocalInputID      string `json:"local_input_id,omitempty"`
	LocalInputDigest  string `json:"local_input_digest,omitempty"`
	LocalResultID     string `json:"local_result_id,omitempty"`
	LocalResultDigest string `json:"local_result_digest,omitempty"`
}

type RetryHistoryRequest struct {
	Failed            []RetryHistoryCheckpoint `json:"failed"`
	Succeeded         RetryHistoryCheckpoint   `json:"succeeded"`
	NativeTerminal    bool                     `json:"native_terminal"`
	Settled           *RetryHistoryCheckpoint  `json:"settled,omitempty"`
	BackupBudgetBytes int64                    `json:"backup_budget_bytes,omitempty"`
}

func (r RetryHistoryRequest) Checkpoints() []RetryHistoryCheckpoint {
	checkpoints := append(slices.Clone(r.Failed), r.Succeeded)
	if r.Settled != nil {
		checkpoints = append(checkpoints, *r.Settled)
	}
	return checkpoints
}

func (r RetryHistoryRequest) SuccessEnd(size int64) int64 {
	if r.Settled != nil {
		return r.Settled.Offset
	}
	return size
}

type RetryHistoryResult struct {
	Requests, Failures, Bytes int
	BackupPath                string
	LocalHistoryEdits         []RetryHistoryLocalEdit `json:"local_history_edits,omitempty"`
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
	for _, cp := range request.Checkpoints() {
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
	failed          []RetryHistoryCheckpoint
	current         *RetryHistoryCheckpoint
	succeeded       *RetryHistoryCheckpoint
	keepNext        bool
	chainID         string
	lastResult      *RetryHistoryCheckpoint
	settled         *RetryHistoryCheckpoint
	pendingID       string
	maintenanceOnly bool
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
	if state.protected || !allowed || !e.retryCleanupEnabled() || msg.FromHeartbeat || msg.schedule != nil || msg.relayTurn != nil || msg.relaySetup != nil || msg.relayFollowup != nil {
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

func (e *Engine) captureRetryHistory(state *interactiveState, as AgentSession, prompt string, media bool, local ...retryHistoryLocalInput) {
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
	run.settled, run.pendingID = nil, ""
	if err == nil && cp.ThreadID != "" && cp.Offset >= 0 {
		cp.KeepRequest, run.keepNext = run.keepNext, false
		cp.ChainID, cp.AttemptID = run.chainID, queueToken()
		if len(local) == 1 {
			cp.LocalInputID, cp.LocalInputDigest = local[0].id, local[0].digest
		}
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
		request = RetryHistoryRequest{Failed: slices.Clone(run.failed), Succeeded: *run.succeeded, NativeTerminal: true, Settled: run.settled}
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
		e.holdRetryCleanup(state, session)
		e.send(p, rc, e.i18n.T(MsgRetryCleanupReceiptSaveFailed))
		return
	}
	state.mu.Lock()
	if run.pendingID == "" {
		run.pendingID = queueToken()
	}
	pendingID := run.pendingID
	state.mu.Unlock()
	request.BackupBudgetBytes = e.retryCleanupBudget()
	if err := e.saveRetryCleanupReceipt(session, sm, agent, source, actor, pendingID, "running", request, MsgRetryCleanupRetryStarted, ""); err != nil {
		if retryCleanupReason(err) == MsgRetryCleanupReceiptFull {
			retireRetryHistory(state, run)
			e.send(p, rc, e.i18n.T(MsgRetryCleanupReceiptFull)+"\n"+e.i18n.T(MsgRetryCleanupPendingHelp))
			return
		}
		e.holdRetryCleanup(state, session)
		e.send(p, rc, e.i18n.T(retryCleanupReason(err))+"\n"+e.i18n.T(MsgRetryCleanupReceiptSaveFailed))
		return
	}
	defer retireRetryHistory(state, run)
	if err := e.closeContextMaintenanceRuntime(key, state, id); err != nil {
		e.holdRetryCleanup(state, session)
		e.retryCleanupFailure(state, p, rc, session, sm, agent, source, actor, pendingID, request, ErrSessionResumeUnsafe, "")
		return
	}
	var err error
	if err = captureSettledRetryHistory(e.ctx, as, &request); err == nil {
		err = e.saveRetryCleanupReceipt(session, sm, agent, source, actor, pendingID, "prepared", request, MsgRetryCleanupRetryStarted, "")
	}
	sm.mu.Lock()
	current := sm.activeSession[source] == session.ID && sm.sessions[session.ID] == session && session.ownsTurn(gen) &&
		session.GetAgentSessionID() == id && session.GetExplicitActivatedAt().Equal(selection) && !state.isStopped()
	var result RetryHistoryResult
	if current && e.retryCleanupEnabled() && err == nil {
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
		e.retryCleanupFailure(state, p, rc, session, sm, agent, source, actor, pendingID, request, err, result.BackupPath)
	} else {
		settleErr := e.saveRetryCleanupReceipt(session, sm, agent, source, actor, pendingID, "committed", request, MsgRetryCleanupReceiptCommitted, result.BackupPath, result)
		localChanges := 0
		if settleErr == nil {
			localChanges, settleErr = settleRetryCleanupReceipt(session, sm, pendingID)
		}
		if settleErr != nil {
			e.holdRetryCleanup(state, session)
			slog.Error("settle retry cleanup receipt", "project", e.name, "thread", id, "error", settleErr)
			e.send(p, rc, e.i18n.T(MsgRetryCleanupLocalSyncFailed))
		}
		if result.Requests+result.Failures > 0 {
			e.send(p, rc, e.i18n.Tf(MsgRetryCleanupDone, result.Requests, result.Failures, result.Bytes, id, result.BackupPath))
		} else {
			e.send(p, rc, e.i18n.T(MsgRetryCleanupNoChanges))
		}
		if settleErr == nil && localChanges > 0 {
			e.send(p, rc, e.i18n.Tf(MsgRetryCleanupLocalSynced, localChanges))
		}
	}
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
		e.holdRetryCleanup(state, session)
		e.send(p, rc, e.i18n.T(MsgRetryCleanupUnsafe))
	}
}

// Retire execution provenance after the durable maintenance receipt exists.
// A refused cleanup is retried only by an explicit maintenance command.
func retireRetryHistory(state *interactiveState, run *retryHistoryRun) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.retryHistory == run {
		run.failed, run.succeeded, run.lastResult = nil, nil, nil
		if state.queueReceipt != nil && !run.maintenanceOnly {
			state.queueReceipt.retryFailures = nil
		}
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
