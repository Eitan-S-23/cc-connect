package core

import (
	"fmt"
	"log/slog"
	"slices"
)

func (s *Session) contextHistoryBlocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ContextBlockedThreadID != "" && s.ContextBlockedThreadID == s.AgentSessionID
}

func (s *Session) historyBlocked() bool {
	return s.contextHistoryBlocked() || s.encryptedHistoryBlocked()
}

func (s *Session) contextIdentityProtected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ContextProtectedThreadID != "" && s.ContextProtectedThreadID == s.AgentSessionID ||
		s.RecoveryContext != "" && (s.RecoveryAttempts[s.AgentSessionID+":"+RecoveryContextDigest(s.RecoveryContext)] || s.RecoveryAttempts[":"+RecoveryContextDigest(s.RecoveryContext)])
}

func (e *Engine) historyPauseMessage(s *Session) string {
	if s.contextHistoryBlocked() {
		return e.i18n.T(MsgContextPaused)
	}
	return e.i18n.T(MsgEncryptedQueuePaused)
}

func (e *Engine) contextQueueScopeBlocked(scope queueScope) bool {
	if e.sessions == nil {
		return false
	}
	_, sm := e.sessionContextForKey(scope.Session)
	s := sm.FindByID(scope.Conversation)
	return s != nil && s.contextHistoryBlocked()
}

func (q *sessionQueue) contextHold(key, conversation string, hold bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	var next []queueItem
	for i, v := range q.items {
		if (v.Key != key && v.Session != key) || v.Conversation != conversation {
			continue
		}
		if hold && (v.Paused && !v.EncryptedHold || v.Uncertain || v.Claim == "steer") || !hold && !v.ContextHold {
			continue
		}
		if next == nil {
			next = slices.Clone(q.items)
		}
		next[i].ContextHold = hold
		next[i].Paused = hold || v.EncryptedHold
		next[i].Revision = queueToken()
	}
	if next != nil {
		return q.storeLocked(next)
	}
	return nil
}

// The error barrier is installed before the failed turn relinquishes its lock.
// No deletion, compaction, fresh thread or failed-prompt replay is automatic.
func (e *Engine) holdContextQueueFailure(state *interactiveState, session *Session, sm *SessionManager, key string, err error, retry *autoRetryRun) bool {
	state.mu.Lock()
	agent := state.agent
	state.mu.Unlock()
	if agent == nil {
		agent = e.agent
	}
	classifier, ok := agent.(ContextWindowErrorClassifier)
	if !ok || !classifier.IsContextWindowExceeded(err) {
		return false
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return false
	}
	state.mu.Lock()
	state.contextQueueHeld = true
	state.contextResumeOne = false
	state.mu.Unlock()
	if retry != nil {
		retry.cancel()
	}
	session.mu.Lock()
	session.ContextBlockedThreadID = id
	session.ContextProtectedThreadID = id
	session.ContextRepairReady = false
	session.mu.Unlock()
	sm.Save()
	if err := e.queue.contextHold(key, session.ID, true); err != nil {
		slog.Error("pause exhausted-context queue", "error", err)
		state.mu.Lock()
		p, reply := state.platform, state.replyCtx
		state.mu.Unlock()
		e.send(p, reply, e.i18n.T(qWriteError))
	}
	return true
}

func (e *Engine) enqueueContextBlockedMessage(p Platform, msg *Message, session *Session, agent Agent, key string, managed bool) {
	if managed {
		e.enqueueSessionMessage(p, msg, session, agent, key)
		return
	}
	e.ensureInteractiveStateForQueueing(key, p, msg.ReplyCtx)
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	state.mu.Lock()
	state.contextQueueHeld = true
	state.busySession = session
	state.mu.Unlock()
	e.interactiveMu.Unlock()
	if !e.queueMessageForBusySession(p, msg, key) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextPaused))
	}
}

func (e *Engine) contextPendingCounts(key string, session *Session) (int, int) {
	queued := 0
	e.queue.mu.Lock()
	for _, v := range e.queue.items {
		if (v.Key == key || v.Session == key) && v.Conversation == session.ID && v.Done < v.Total {
			remaining := v.Total - v.Done
			if v.Claim == "run" {
				remaining--
			}
			if remaining > 0 {
				queued++
			}
		}
	}
	e.queue.mu.Unlock()
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if state != nil {
		state.mu.Lock()
		queued += len(state.pendingMessages)
		state.mu.Unlock()
	}
	children := 0
	if rm := e.relayManager; rm != nil {
		rm.tasksMu.Lock()
		store := rm.tasks
		rm.tasksMu.Unlock()
		if store != nil {
			tasks, err := store.List()
			if err != nil {
				slog.Warn("count paused parent results", "error", err)
			} else {
				for _, task := range tasks {
					if task.SourceRoute.Project == e.name && task.SourceRoute.Conversation == session.ID && needsRelayWake(&task) {
						children++
					}
				}
			}
		}
	}
	return queued, children
}

func (e *Engine) contextPauseCard(key string, session *Session, detail string) *Card {
	queued, children := e.contextPendingCounts(key, session)
	cb := NewCard().Title(e.i18n.T(MsgContextTitle), "orange").
		Markdown(e.i18n.Tf(MsgContextOffer, session.GetAgentSessionID(), queued, children))
	if detail != "" {
		cb.Markdown(detail)
	}
	if !e.relayCommandDisabled("compress", "") {
		cb.Buttons(PrimaryBtn(e.i18n.T(MsgContextCompress), "cmd:/clean-context compress @"+recoverySelectionToken(session)))
	}
	if !e.relayCommandDisabled("clean-context", "") {
		cb.Buttons(DefaultBtn(e.i18n.T(MsgContextAnalyze), "cmd:/clean-context analyze @"+recoverySelectionToken(session)))
	}
	cb.Buttons(DefaultBtn(e.i18n.T(MsgContextQueue), "cmd:/queue"))
	cb.Buttons(DefaultBtn(e.i18n.T(MsgContextKeepPaused), "cmd:/clean-context pause @"+recoverySelectionToken(session)))
	return cb.Build()
}

func (e *Engine) markContextRepaired(session *Session, sm *SessionManager) error {
	if !session.contextHistoryBlocked() {
		return nil
	}
	session.mu.Lock()
	session.ContextRepairReady = true
	session.mu.Unlock()
	sm.Save()
	return nil
}

func (e *Engine) contextRepairCard(session *Session, text string) *Card {
	token := recoverySelectionToken(session)
	return NewCard().Title(e.i18n.T(MsgContextRepairedTitle), "green").Markdown(text).
		Markdown(e.i18n.T(MsgContextResumeChoice)).
		Buttons(PrimaryBtn(e.i18n.T(MsgContextContinue), "cmd:/clean-context continue @"+token)).
		Buttons(DefaultBtn(e.i18n.T(MsgContextResumeQueue), "cmd:/clean-context resume @"+token)).Build()
}

var errContextPaused = fmt.Errorf("original conversation is paused for context maintenance")
