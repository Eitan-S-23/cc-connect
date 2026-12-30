package core

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

func (s *Session) encryptedHistoryBlocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.EncryptedBlockedThreadID != "" && s.EncryptedBlockedThreadID == s.AgentSessionID
}

func encryptedSelectionKey(key string, state *interactiveState) string {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.ccSessionKey != "" {
		return state.ccSessionKey
	}
	return key
}

func (e *Engine) encryptedQueueScopeBlocked(scope queueScope) bool {
	if e.sessions == nil {
		return false
	}
	_, sm := e.sessionContextForKey(scope.Session)
	session := sm.FindByID(scope.Conversation)
	return session != nil && session.encryptedHistoryBlocked()
}

func (q *sessionQueue) hasPendingConversation(key, conversation string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, v := range q.items {
		if (v.Key == key || v.Session == key) && v.Conversation == conversation && v.Done < v.Total {
			return true
		}
	}
	return false
}

// Only this error's automatic holds are released. Explicit user pauses survive.
func (q *sessionQueue) encryptedHold(key, conversation string, hold bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	var next []queueItem
	for i, v := range q.items {
		if (v.Key != key && v.Session != key) || v.Conversation != conversation {
			continue
		}
		if hold && (v.Paused || v.Uncertain || v.Claim == "steer") || !hold && !v.EncryptedHold {
			continue
		}
		if next == nil {
			next = slices.Clone(q.items)
		}
		next[i].Paused = hold || v.ContextHold
		next[i].EncryptedHold = hold
		next[i].Revision = queueToken()
	}
	if next != nil {
		return q.storeLocked(next)
	}
	return nil
}

// Establish the barrier before the original turn can relinquish its queue owner.
// Inputs already queued before the error do not cancel repair; later inputs do.
func (e *Engine) holdEncryptedQueueFailure(state *interactiveState, session *Session, sm *SessionManager, key string, err error, r *autoRetryRun) bool {
	if err == nil {
		return false
	}
	state.mu.Lock()
	agent := state.agent
	state.mu.Unlock()
	if agent == nil {
		agent = e.agent
	}
	recovery, ok := agent.(SessionRecoveryProvider)
	if _, capable := agent.(SessionEncryptedContentCleaner); !ok || !capable || !recovery.CanRecoverSession(err) {
		return false
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return false
	}
	hasQueued := e.queue.hasPendingConversation(key, session.ID)
	e.autoRetryMu.Lock()
	state.mu.Lock()
	first := !state.encryptedQueueHeld
	hasQueued = hasQueued || len(state.pendingMessages) > 0
	state.encryptedQueueHeld = true
	platform, replyCtx := state.platform, state.replyCtx
	if r != nil && !r.encryptedBarrierPrepared && !state.stopped && !state.attentionStopRequested {
		r.encryptedBarrierPrepared = true
		if r.ctx.Err() != nil && hasQueued && e.encryptedCleanupAutoEnabled() {
			r.cancel()
			r.ctx, r.cancel = context.WithCancel(e.ctx)
		}
	}
	state.mu.Unlock()
	e.autoRetryMu.Unlock()
	session.mu.Lock()
	session.EncryptedBlockedThreadID = id
	session.mu.Unlock()
	sm.Save()
	if err := e.queue.encryptedHold(key, session.ID, true); err != nil {
		slog.Error("pause encrypted-history queue", "error", err)
		e.send(platform, replyCtx, e.i18n.T(qWriteError))
	}
	if first {
		e.send(platform, replyCtx, e.i18n.T(MsgEncryptedQueuePaused))
	}
	return true
}

func (e *Engine) releaseEncryptedQueue(state *interactiveState, session *Session, sm *SessionManager, key, sourceKey, id string, selection time.Time) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.activeSession[sourceKey] != session.ID || sm.sessions[session.ID] != session ||
		session.GetAgentSessionID() != id || !session.GetExplicitActivatedAt().Equal(selection) {
		return ErrSessionResumeUnsafe
	}
	if err := e.queue.encryptedHold(key, session.ID, false); err != nil {
		return fmt.Errorf("resume saved queue: %w", err)
	}
	session.mu.Lock()
	session.EncryptedBlockedThreadID = ""
	session.mu.Unlock()
	sm.saveLocked()
	if state != nil {
		state.mu.Lock()
		state.encryptedQueueHeld = false
		state.mu.Unlock()
	}
	return nil
}

func (e *Engine) enqueueEncryptedBlockedMessage(p Platform, msg *Message, session *Session, agent Agent, key string, managed bool) {
	if managed {
		e.enqueueSessionMessage(p, msg, session, agent, key)
		return
	}
	e.ensureInteractiveStateForQueueing(key, p, msg.ReplyCtx)
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	state.mu.Lock()
	state.encryptedQueueHeld = true
	state.busySession = session
	state.mu.Unlock()
	e.interactiveMu.Unlock()
	if !e.queueMessageForBusySession(p, msg, key) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedQueuePaused))
	}
}

// A manual repair may release previously submitted work, but never replays the
// failed original prompt. Its existing queue retains every sender's reply route.
func (e *Engine) prepareEncryptedManualQueue(state *interactiveState, session *Session, sm *SessionManager, key, sourceKey string, agent Agent, p Platform, replyCtx any) error {
	if state == nil {
		return nil
	}
	state.mu.Lock()
	pending := len(state.pendingMessages) > 0
	state.mu.Unlock()
	if !pending {
		return nil
	}
	restored := e.getOrCreateInteractiveStateWithPolicy(key, p, replyCtx, session, sm, agent, sourceKey, true, state)
	if restored != state {
		return ErrSessionResumeUnsafe
	}
	state.mu.Lock()
	runtime, startErr := state.agentSession, state.startError
	state.mu.Unlock()
	if runtime == nil || runtime.CurrentSessionID() != session.GetAgentSessionID() {
		if startErr != nil {
			return startErr
		}
		return ErrSessionResumeUnsafe
	}
	return nil
}

func (e *Engine) closeEncryptedHeldState(key string, state *interactiveState) {
	e.stopUnsolicitedReader(state)
	e.cancelAgentSessionIdleClose(state)
	state.mu.Lock()
	runtime, pending := state.agentSession, state.pending
	platform, replyCtx := state.platform, state.replyCtx
	state.agentSession, state.pending, state.pendingUserInput = nil, nil, nil
	state.mu.Unlock()
	if pending != nil {
		pending.resolve()
	}
	if runtime != nil {
		e.closeAgentSessionWithTimeout(key, runtime, platform, replyCtx)
	}
}
