package core

import (
	"context"
	"fmt"
	"time"
)

const encryptedCleanupContinuePrompt = "\u8bf7\u7ee7\u7eed\u4e4b\u524d\u7684\u5de5\u4f5c"

func (e *Engine) encryptedCleanupCurrent(r *autoRetryRun, state *interactiveState, session *Session, sm *SessionManager, key string, gen uint64, id string, selection time.Time, runtime AgentSession) bool {
	if session.contextHistoryBlocked() {
		return false
	}
	if r == nil || r.ctx.Err() != nil || !e.encryptedCleanupAutoEnabled() || !session.ownsTurn(gen) ||
		session.GetAgentSessionID() != id ||
		!session.GetExplicitActivatedAt().Equal(selection) {
		return false
	}
	state.mu.Lock()
	held := state.encryptedQueueHeld && r.encryptedBarrierPrepared
	allowed := !state.stopped && !state.attentionStopRequested && state.agentSession == runtime &&
		(len(state.pendingMessages) == 0 || held) && !state.fromHeartbeat && state.schedule == nil &&
		state.activeRelayTurn == nil && state.activeSetup == nil
	sourceKey, actor := state.ccSessionKey, state.currentUserID
	state.mu.Unlock()
	if sourceKey == "" {
		sourceKey = key
	}
	if sm.ActiveSessionID(sourceKey) != session.ID {
		return false
	}
	e.userRolesMu.RLock()
	disabled, roles := e.disabledCmds["clean-encrypted"], e.userRoles
	e.userRolesMu.RUnlock()
	if roles != nil {
		if role := roles.ResolveRole(actor); role != nil {
			disabled = role.DisabledCmds["clean-encrypted"]
		}
	}
	if disabled || !allowed || (!held && (e.queue.hasReady(key, session.ID) ||
		(sourceKey != key && e.queue.hasReady(sourceKey, session.ID)))) {
		return false
	}
	e.interactiveMu.Lock()
	current := e.interactiveStates[key] == state
	e.interactiveMu.Unlock()
	return current
}

// This runs inside the original interactive turn, not a detached chat send.
// The existing queue owner, platform, reply context and native thread stay pinned.
func (e *Engine) repairEncryptedAttempt(r *autoRetryRun, state *interactiveState, session *Session, sm *SessionManager, key string, gen uint64, old AgentSession) (next AgentSession, repaired bool) {
	state.mu.Lock()
	agent, platform, replyCtx, sourceKey := state.agent, state.platform, state.replyCtx, state.ccSessionKey
	state.mu.Unlock()
	if sourceKey == "" {
		sourceKey = key
	}
	cleaner, supported := agent.(SessionEncryptedContentCleaner)
	id, selection := session.GetAgentSessionID(), session.GetExplicitActivatedAt()
	if r != nil && r.threadID == "" {
		r.threadID = id
	}
	if r != nil && (r.threadID != id || !r.selection.Equal(selection)) {
		return nil, false
	}
	if !supported || id == "" || id == ContinueSession || old == nil || old.CurrentSessionID() != id ||
		!e.encryptedCleanupCurrent(r, state, session, sm, key, gen, id, selection, old) {
		return nil, false
	}
	e.send(platform, replyCtx, e.i18n.T(MsgEncryptedCleanupAutoStart))
	e.stopUnsolicitedReader(state)
	e.cancelAgentSessionIdleClose(state)
	state.mu.Lock()
	if state.agentSession != old || state.stopped {
		state.mu.Unlock()
		return nil, false
	}
	state.agentSession = nil
	pending := state.pending
	state.pending = nil
	state.pendingUserInput = nil
	state.mu.Unlock()
	if pending != nil {
		pending.resolve()
	}
	e.closeAgentSessionWithTimeout(key, old, platform, replyCtx)
	if !e.awaitSessionClose(key) || e.checkUnsafeResume(key, id, true) {
		e.send(platform, replyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, ErrSessionResumeUnsafe))
		return nil, false
	}
	// If new input canceled continuation, restore only the same runtime so the
	// original drain loop can still process it. Never start another identity.
	restoreAttempted := false
	defer func() {
		if restoreAttempted || next != nil || e.ctx.Err() != nil || state.isStopped() || !session.ownsTurn(gen) ||
			sm.ActiveSessionID(sourceKey) != session.ID || session.GetAgentSessionID() != id ||
			!session.GetExplicitActivatedAt().Equal(selection) {
			return
		}
		restored := e.getOrCreateInteractiveStateWithPolicy(key, platform, replyCtx, session, sm, agent, sourceKey, true, state)
		if restored == state {
			state.mu.Lock()
			next = state.agentSession
			state.mu.Unlock()
		}
	}()
	if !e.encryptedCleanupCurrent(r, state, session, sm, key, gen, id, selection, nil) {
		return nil, false
	}
	sm.mu.Lock()
	if sm.activeSession[sourceKey] != session.ID || sm.sessions[session.ID] != session ||
		session.GetAgentSessionID() != id || !session.GetExplicitActivatedAt().Equal(selection) {
		sm.mu.Unlock()
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	result, err := cleaner.CleanSessionEncryptedContent(ctx, id)
	cancel()
	sm.mu.Unlock()
	if err != nil {
		if r.ctx.Err() == nil {
			e.send(platform, replyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, e.encryptedCleanupError(agent, result, err)))
		}
		return nil, false
	}
	if !e.encryptedCleanupCurrent(r, state, session, sm, key, gen, id, selection, nil) {
		return nil, false
	}
	restoreAttempted = true
	restored := e.getOrCreateInteractiveStateWithPolicy(key, platform, replyCtx, session, sm, agent, sourceKey, true, state)
	if restored != state {
		return nil, false
	}
	state.mu.Lock()
	next, startErr := state.agentSession, state.startError
	state.mu.Unlock()
	if next == nil || next.CurrentSessionID() != id {
		if startErr == nil {
			startErr = fmt.Errorf("original thread could not be resumed")
		}
		e.send(platform, replyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, startErr))
		return next, false
	}
	if !e.encryptedCleanupCurrent(r, state, session, sm, key, gen, id, selection, next) {
		return next, false
	}
	receipt := e.i18n.Tf(MsgEncryptedCleanupAutoDone, result.Removed, id)
	if result.BackupPath != "" {
		receipt += "\n" + e.i18n.Tf(MsgEncryptedCleanupBackup, result.BackupPath)
	}
	e.send(platform, replyCtx, receipt)
	return next, true
}

func (e *Engine) dispatchEncryptedContinuation(r *autoRetryRun, state *interactiveState, session *Session, sm *SessionManager, key string, gen uint64, as AgentSession) <-chan error {
	e.autoRetryMu.Lock()
	defer e.autoRetryMu.Unlock()
	id, selection := r.threadID, r.selection
	if !e.encryptedCleanupCurrent(r, state, session, sm, key, gen, id, selection, as) {
		return nil
	}
	if err := e.releaseEncryptedQueue(state, session, sm, key, encryptedSelectionKey(key, state), id, selection); err != nil {
		state.mu.Lock()
		platform, replyCtx := state.platform, state.replyCtx
		state.mu.Unlock()
		e.send(platform, replyCtx, e.i18n.Tf(MsgEncryptedQueueResumeFailed, err))
		return nil
	}
	session.AddHistory("user", encryptedCleanupContinuePrompt)
	sm.Save()
	next := make(chan error, 1)
	go func() {
		prepared, err := e.recoveryPrompt(state.agent, session, sm, encryptedCleanupContinuePrompt, as)
		if err == nil {
			err = as.Send(prepared, "", nil, nil)
		}
		next <- err
	}()
	return next
}
