package core

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"
)

const maxRetryCleanupReceipts = 4

var errRetryCleanupReceiptLimit = errors.New("retry cleanup pending receipt limit reached")

type RetryCleanupReceipt struct {
	ID, Project, Source, Actor, Thread, Agent, WorkDir, Provider string
	Request                                                      RetryHistoryRequest
	Status                                                       string
	Reason                                                       MsgKey
	Backup                                                       string
	Attempts                                                     int
	Updated                                                      time.Time
	LocalHistoryEdits                                            []RetryHistoryLocalEdit `json:"local_history_edits,omitempty"`
}

func cloneRetryHistoryRequest(request RetryHistoryRequest) RetryHistoryRequest {
	request.Failed = slices.Clone(request.Failed)
	if request.Settled != nil {
		settled := *request.Settled
		request.Settled = &settled
	}
	return request
}

func cloneRetryCleanupReceipts(receipts []RetryCleanupReceipt) []RetryCleanupReceipt {
	receipts = slices.Clone(receipts)
	for i := range receipts {
		receipts[i].Request = cloneRetryHistoryRequest(receipts[i].Request)
		receipts[i].LocalHistoryEdits = slices.Clone(receipts[i].LocalHistoryEdits)
	}
	return receipts
}

func (s *Session) retryCleanupReceipts() []RetryCleanupReceipt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneRetryCleanupReceipts(s.RetryCleanupReceipts)
}

func (e *Engine) retryCleanupBudget() int64 {
	if e.projectState == nil {
		return RetryHistoryBackupBudgetBytes
	}
	return e.projectState.RetryCleanupBackupLimit()
}

func (e *Engine) saveRetryCleanupReceipt(session *Session, sm *SessionManager, agent Agent, source, actor, id, status string, request RetryHistoryRequest, reason MsgKey, backup string, results ...RetryHistoryResult) error {
	work := e.commandWorkDir(agent, &Message{SessionKey: source})
	session.mu.Lock()
	previous := cloneRetryCleanupReceipts(session.RetryCleanupReceipts)
	index := slices.IndexFunc(session.RetryCleanupReceipts, func(r RetryCleanupReceipt) bool { return r.ID == id })
	if index < 0 {
		if len(session.RetryCleanupReceipts) >= maxRetryCleanupReceipts {
			session.mu.Unlock()
			return errRetryCleanupReceiptLimit
		}
		session.RetryCleanupReceipts = append(session.RetryCleanupReceipts, RetryCleanupReceipt{
			ID: id, Project: e.name, Source: source, Actor: actor, Thread: session.AgentSessionID,
			Agent: agent.Name(), WorkDir: work, Provider: session.ActiveProvider,
		})
		index = len(session.RetryCleanupReceipts) - 1
	}
	receipt := &session.RetryCleanupReceipts[index]
	if receipt.Project != e.name || receipt.Source != source || receipt.Thread != session.AgentSessionID || receipt.Agent != agent.Name() || receipt.WorkDir != work || receipt.Provider != session.ActiveProvider {
		session.mu.Unlock()
		return ErrSessionResumeUnsafe
	}
	receipt.Request, receipt.Status, receipt.Reason, receipt.Backup = cloneRetryHistoryRequest(request), status, reason, backup
	if status == "committed" && len(results) == 1 {
		receipt.LocalHistoryEdits = slices.Clone(results[0].LocalHistoryEdits)
	}
	receipt.Updated = time.Now()
	if status == "running" {
		receipt.Attempts++
	}
	session.mu.Unlock()
	if err := sm.SaveChecked(); err != nil {
		// A completed native edit cannot be rolled back by reverting metadata.
		// Keep its committed state in memory so it is never retried here.
		if status != "committed" {
			session.mu.Lock()
			session.RetryCleanupReceipts = previous
			session.mu.Unlock()
		}
		return err
	}
	return nil
}

func removeRetryCleanupReceipt(session *Session, sm *SessionManager, id string) error {
	session.mu.Lock()
	previous := cloneRetryCleanupReceipts(session.RetryCleanupReceipts)
	index := slices.IndexFunc(session.RetryCleanupReceipts, func(r RetryCleanupReceipt) bool { return r.ID == id })
	if index >= 0 {
		session.RetryCleanupReceipts = slices.Delete(session.RetryCleanupReceipts, index, index+1)
	}
	session.mu.Unlock()
	if err := sm.SaveChecked(); err != nil {
		session.mu.Lock()
		session.RetryCleanupReceipts = previous
		session.mu.Unlock()
		return err
	}
	return nil
}

func retryCleanupReason(err error) MsgKey {
	switch {
	case errors.Is(err, ErrRetryHistoryBackupBudget):
		return MsgRetryCleanupBackupFull
	case errors.Is(err, ErrRetryHistoryDiskSpace):
		return MsgRetryCleanupDiskFull
	case errors.Is(err, ErrRetryHistorySuccessUnconfirmed):
		return MsgRetryCleanupUnconfirmed
	case errors.Is(err, ErrSessionResumeUnsafe):
		return MsgRetryCleanupUnsafe
	case errors.Is(err, errRetryCleanupReceiptLimit):
		return MsgRetryCleanupReceiptFull
	default:
		return MsgRetryCleanupFailed
	}
}

func (e *Engine) holdRetryCleanup(state *interactiveState, session *Session) {
	state.mu.Lock()
	state.recoveryQueueHeld = true
	state.mu.Unlock()
	e.queue.pauseRetryMaintenance(session.ID)
}

func (e *Engine) retryCleanupFailure(state *interactiveState, p Platform, rc any, session *Session, sm *SessionManager, agent Agent, source, actor, id string, request RetryHistoryRequest, cause error, backup string) {
	reason := retryCleanupReason(cause)
	if err := e.saveRetryCleanupReceipt(session, sm, agent, source, actor, id, "failed", request, reason, backup); err != nil {
		e.holdRetryCleanup(state, session)
		slog.Error("persist retry cleanup failure receipt", "project", e.name, "thread", session.GetAgentSessionID(), "error", err)
		e.send(p, rc, e.i18n.T(MsgRetryCleanupReceiptSaveFailed))
	}
	e.send(p, rc, e.i18n.T(reason)+"\n"+e.i18n.T(MsgRetryCleanupPendingHelp))
}

func (e *Engine) retryCleanupMaintenanceCard(p Platform, msg *Message, args []string, agent Agent, sm *SessionManager, key string) *Card {
	if e.relayCommandDisabled("queue", msg.UserID) {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.Tf(MsgCommandDisabled, "/queue"))
	}
	if msg.UserID == "" || !e.isAdmin(msg.UserID) {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.Tf(MsgAdminRequired, "/queue cleanup"))
	}
	session := sm.FindByID(sm.ActiveSessionID(msg.SessionKey))
	if session == nil {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupNoPending))
	}
	work := e.commandWorkDir(agent, msg)
	session.mu.Lock()
	provider := session.ActiveProvider
	session.mu.Unlock()
	receipts := slices.DeleteFunc(session.retryCleanupReceipts(), func(r RetryCleanupReceipt) bool {
		return r.Project != e.name || r.Source != msg.SessionKey
	})
	if len(args) == 1 && args[0] == "pending" {
		card := NewCard().Title(e.i18n.T(MsgRetryCleanupTitle), "blue").Note(e.i18n.T(MsgRetryCleanupPendingHelp))
		for _, receipt := range receipts {
			card.Markdown(e.i18n.Tf(MsgRetryCleanupReceiptInfo, receipt.ID, receipt.Thread, receipt.Attempts, e.i18n.T(receipt.Reason)))
			matching := receipt.Thread == session.GetAgentSessionID() && receipt.Agent == agent.Name() && receipt.WorkDir == work && receipt.Provider == provider
			if receipt.Status == "committed" {
				card.Note(e.i18n.T(MsgRetryCleanupReceiptCommitted))
				if matching {
					card.Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupLocalSync), "cmd:/queue cleanup settle "+receipt.ID))
				} else {
					card.Note(e.i18n.T(MsgRetryCleanupReceiptStale))
				}
			} else if matching {
				card.Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupRetry), "cmd:/queue cleanup retry "+receipt.ID))
			} else {
				card.Note(e.i18n.T(MsgRetryCleanupReceiptStale))
			}
			card.Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupForget), "cmd:/queue cleanup forget "+receipt.ID))
		}
		if len(receipts) == 0 {
			card.Markdown(e.i18n.T(MsgRetryCleanupNoPending))
		}
		return card.Build()
	}
	if len(args) != 2 {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupUsage))
	}
	index := slices.IndexFunc(receipts, func(r RetryCleanupReceipt) bool { return r.ID == args[1] })
	if index < 0 {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(qStale))
	}
	receipt := receipts[index]
	if args[0] == "forget" {
		return NewCard().Title(e.i18n.T(MsgRetryCleanupTitle), "orange").Markdown(e.i18n.T(MsgRetryCleanupForgetWarning)).
			Buttons(DangerBtn(e.i18n.T(MsgRetryCleanupForget), "cmd:/queue cleanup forget-confirm "+receipt.ID)).Build()
	}
	gen, locked := session.TryLock()
	if !locked {
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupBusy))
	}
	if args[0] == "forget-confirm" {
		defer session.Unlock(gen)
		if sm.ActiveSessionID(msg.SessionKey) != session.ID {
			return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(qStale))
		}
		if err := removeRetryCleanupReceipt(session, sm, receipt.ID); err != nil {
			return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "red", e.i18n.T(MsgRetryCleanupReceiptSaveFailed))
		}
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "green", e.i18n.T(MsgRetryCleanupForgotten))
	}
	if args[0] == "settle" {
		defer session.Unlock(gen)
		if receipt.Status != "committed" || receipt.Thread != session.GetAgentSessionID() || receipt.Agent != agent.Name() || receipt.WorkDir != work || receipt.Provider != provider || sm.ActiveSessionID(msg.SessionKey) != session.ID {
			return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupUnsafe))
		}
		changes, err := settleRetryCleanupReceipt(session, sm, receipt.ID)
		if err != nil {
			slog.Warn("synchronize retained local retry history", "project", e.name, "thread", receipt.Thread, "error", err)
			return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "red", e.i18n.T(MsgRetryCleanupLocalSyncFailed))
		}
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "green", e.i18n.Tf(MsgRetryCleanupLocalSynced, changes))
	}
	if args[0] != "retry" || receipt.Status == "committed" || receipt.Thread != session.GetAgentSessionID() || receipt.Agent != agent.Name() || receipt.WorkDir != work || receipt.Provider != provider ||
		!e.retryCleanupEnabled() || session.historyBlocked() || e.ctx.Err() != nil || sm.ActiveSessionID(msg.SessionKey) != session.ID {
		session.Unlock(gen)
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupUnsafe))
	}
	if _, supported := agent.(SessionRetryHistoryCleaner); !supported {
		session.Unlock(gen)
		return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "grey", e.i18n.T(MsgRetryCleanupUnsupported))
	}
	selection := session.GetExplicitActivatedAt()
	go func() {
		defer session.Unlock(gen)
		if !contextSelectionCurrent(sm, msg.SessionKey, session, receipt.Thread, selection) || e.relayCommandDisabled("queue", msg.UserID) {
			return
		}
		e.interactiveMu.Lock()
		existing := e.interactiveStates[key]
		e.interactiveMu.Unlock()
		if existing != nil {
			existing.mu.Lock()
			runtime := existing.agentSession
			existing.mu.Unlock()
			if runtime != nil && runtime.Alive() && runtime.CurrentSessionID() != receipt.Thread {
				e.send(p, msg.ReplyCtx, e.i18n.T(MsgRetryCleanupUnsafe))
				return
			}
		}
		e.injectContextMaintenanceEnvironment(agent, p, msg.SessionKey)
		state := e.getOrCreateInteractiveStateWithPolicy(key, p, msg.ReplyCtx, session, sm, agent, msg.SessionKey, true)
		state.mu.Lock()
		runtime := state.agentSession
		ready := runtime != nil && runtime.CurrentSessionID() == receipt.Thread && runtime.Alive() && !state.stopped &&
			!state.attentionStopRequested && !state.compacting && state.pending == nil && state.pendingUserInput == nil && state.activeRelayTurn == nil
		if ready {
			state.platform, state.replyCtx, state.ccSessionKey = p, msg.ReplyCtx, msg.SessionKey
			state.currentUserID = msg.UserID
			state.retryHistory = &retryHistoryRun{failed: slices.Clone(receipt.Request.Failed), succeeded: &receipt.Request.Succeeded,
				settled: receipt.Request.Settled, pendingID: receipt.ID, maintenanceOnly: true}
		}
		state.mu.Unlock()
		if !ready {
			e.send(p, msg.ReplyCtx, e.i18n.T(MsgRetryCleanupUnsafe))
			return
		}
		e.completeRetryHistory(state, session, sm, key, gen)
	}()
	return e.simpleCard(e.i18n.T(MsgRetryCleanupTitle), "blue", e.i18n.T(MsgRetryCleanupRetryStarted))
}

// Capturing a settled boundary reads history only; it never sends a prompt.
func captureSettledRetryHistory(ctx context.Context, runtime AgentSession, request *RetryHistoryRequest) error {
	if request.Settled != nil {
		return nil
	}
	provider, supported := runtime.(RetryHistoryCheckpointProvider)
	if !supported {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	checkpoint, err := provider.CaptureRetryHistory(ctx, "")
	if err != nil {
		return err
	}
	if checkpoint.ThreadID != request.Succeeded.ThreadID || checkpoint.StoreDigest != request.Succeeded.StoreDigest || checkpoint.Offset <= request.Succeeded.Offset {
		return ErrSessionResumeUnsafe
	}
	request.Settled = &checkpoint
	return nil
}
