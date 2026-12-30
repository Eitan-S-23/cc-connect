package core

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func IsContextMaintenanceCommand(text string) bool {
	parts := splitCommandArgs(text)
	if len(parts) == 0 {
		return false
	}
	command := strings.TrimPrefix(strings.ToLower(parts[0]), "/")
	command, _, _ = strings.Cut(command, "@")
	return matchPrefix(command, builtinCommands) == "clean-context"
}

type contextCleanupPreview struct {
	token, actor, thread string
	session              *Session
	selection            time.Time
	expires              time.Time
	plan                 ContextCleanupPlan
}

func contextSelectionCurrent(sm *SessionManager, source string, session *Session, id string, selection time.Time) bool {
	return sm.ActiveSessionID(source) == session.ID && sm.FindByID(session.ID) == session &&
		session.GetAgentSessionID() == id && session.GetExplicitActivatedAt().Equal(selection)
}

func (e *Engine) cmdCleanContext(p Platform, msg *Message, args []string) {
	agent, sm, key, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}
	session := sm.GetOrCreateActive(msg.SessionKey)
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextNoSession))
		return
	}
	if len(args) > 0 && strings.HasPrefix(args[len(args)-1], "@") {
		if strings.TrimPrefix(args[len(args)-1], "@") != recoverySelectionToken(session) {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
			return
		}
		args = args[:len(args)-1]
	}
	op := "analyze"
	if len(args) > 0 {
		op = args[0]
	}
	switch op {
	case "pause":
		if len(args) != 1 {
			break
		}
		e.reply(p, msg.ReplyCtx, e.historyPauseMessage(session))
		return
	case "compress":
		if len(args) != 1 {
			break
		}
		e.cmdCompress(p, msg)
		return
	case "continue", "resume":
		if len(args) != 1 {
			break
		}
		e.resumeContextMaintenance(p, msg, agent, sm, key, session, op == "continue")
		return
	case "analyze", "status":
		if len(args) > 1 {
			break
		}
		cleaner, ok := agent.(SessionContextCleaner)
		if !ok {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUnsupported))
			return
		}
		e.analyzeContextCleanup(p, msg, agent, sm, key, session, cleaner)
		return
	case "confirm":
		if len(args) != 2 {
			break
		}
		cleaner, ok := agent.(SessionContextCleaner)
		if !ok {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUnsupported))
			return
		}
		e.confirmContextCleanup(p, msg, agent, sm, key, session, cleaner, args[1])
		return
	}
	e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUsage))
}

func (e *Engine) analyzeContextCleanup(p Platform, msg *Message, agent Agent, sm *SessionManager, key string, session *Session, cleaner SessionContextCleaner) {
	if session.Busy() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	id, selection := session.GetAgentSessionID(), session.GetExplicitActivatedAt()
	ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
	plan, err := cleaner.AnalyzeSessionContext(ctx, id)
	cancel()
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgContextAnalysisFailed, e.contextMaintenanceError(agent, err)))
		return
	}
	if !contextSelectionCurrent(sm, msg.SessionKey, session, id, selection) || plan.Revision == "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	e.ensureInteractiveStateForQueueing(key, p, msg.ReplyCtx)
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	state.mu.Lock()
	preview := &contextCleanupPreview{queueToken(), msg.UserID, id, session, selection, time.Now().Add(15 * time.Minute), plan}
	state.contextPreview = preview
	state.mu.Unlock()
	e.interactiveMu.Unlock()
	cb := NewCard().Title(e.i18n.T(MsgContextAnalyze), "blue").
		Markdown(e.i18n.Tf(MsgContextPlan, id, plan.DuplicateSnapshots, plan.FailureRecords, plan.Messages, plan.TextBytesBefore, plan.TextBytesAfter))
	if plan.DuplicateSnapshots+plan.FailureRecords > 0 {
		cb.Buttons(PrimaryBtn(e.i18n.T(MsgContextConfirm), "cmd:/clean-context confirm "+preview.token+" @"+recoverySelectionToken(session)))
	} else {
		cb.Markdown(e.i18n.T(MsgContextNoChanges))
	}
	cb.Buttons(DefaultBtn(e.i18n.T(MsgContextCompress), "cmd:/clean-context compress @"+recoverySelectionToken(session)))
	cb.Buttons(DefaultBtn(e.i18n.T(MsgContextKeepPaused), "cmd:/clean-context pause @"+recoverySelectionToken(session)))
	e.replyWithCard(p, msg.ReplyCtx, cb.Build())
}

func (e *Engine) confirmContextCleanup(p Platform, msg *Message, agent Agent, sm *SessionManager, key string, session *Session, cleaner SessionContextCleaner, token string) {
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if state == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	state.mu.Lock()
	preview := state.contextPreview
	valid := preview != nil && preview.token == token && preview.actor == msg.UserID && preview.session == session && time.Now().Before(preview.expires)
	state.mu.Unlock()
	if !valid || !contextSelectionCurrent(sm, msg.SessionKey, session, preview.thread, preview.selection) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	gen, locked := session.TryLock()
	if !locked {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	defer session.UnlockWithoutUpdate(gen)
	if err := e.closeContextMaintenanceRuntime(key, state, preview.thread); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgContextCleanFailed, e.contextMaintenanceError(agent, err)))
		return
	}
	// Selection is pinned only for local history I/O, never for teardown.
	sm.mu.Lock()
	if sm.activeSession[msg.SessionKey] != session.ID || sm.sessions[session.ID] != session ||
		session.GetAgentSessionID() != preview.thread || !session.GetExplicitActivatedAt().Equal(preview.selection) {
		sm.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
	result, err := cleaner.CleanSessionContext(ctx, preview.thread, preview.plan.Revision)
	cancel()
	sm.mu.Unlock()
	if err != nil {
		detail := e.contextMaintenanceError(agent, err)
		if result.BackupPath != "" {
			detail += "\n" + e.i18n.Tf(MsgEncryptedCleanupBackup, result.BackupPath)
		}
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgContextCleanFailed, detail))
		return
	}
	state.mu.Lock()
	if state.contextPreview == preview {
		state.contextPreview = nil
	}
	state.mu.Unlock()
	e.confirmRecoveryDelivery(agent, session, sm)
	text := e.i18n.T(MsgContextNoChanges)
	if result.DuplicateSnapshots+result.FailureRecords > 0 {
		text = e.i18n.Tf(MsgContextCleanDone, result.DuplicateSnapshots, result.FailureRecords, result.TextBytesBefore-result.TextBytesAfter, preview.thread, result.BackupPath)
		if err := e.markContextRepaired(session, sm); err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgContextCleanFailed, err))
			return
		}
	}
	if session.contextHistoryBlocked() {
		session.mu.Lock()
		ready := session.ContextRepairReady
		session.mu.Unlock()
		if ready {
			e.replyWithCard(p, msg.ReplyCtx, e.contextRepairCard(session, text))
		} else {
			e.replyWithCard(p, msg.ReplyCtx, e.contextPauseCard(key, session, text))
		}
	} else {
		e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgContextRepairedTitle), "green").Markdown(text).Build())
	}
}

func (e *Engine) contextMaintenanceError(agent Agent, err error) string {
	detail := err.Error()
	if switcher, ok := agent.(ProviderSwitcher); ok {
		for _, provider := range switcher.ListProviders() {
			detail = RedactToken(detail, provider.APIKey)
		}
	}
	return detail
}

func (e *Engine) resumeContextMaintenance(p Platform, msg *Message, agent Agent, sm *SessionManager, key string, session *Session, one bool) {
	session.mu.Lock()
	ready := session.ContextRepairReady && session.ContextBlockedThreadID != "" && session.ContextBlockedThreadID == session.AgentSessionID
	id, selection := session.AgentSessionID, session.ExplicitActivatedAt
	session.mu.Unlock()
	if !ready || session.encryptedHistoryBlocked() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextNeedsRepair))
		return
	}
	gen, locked := session.TryLock()
	if !locked {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	unlockHere := true
	defer func() {
		if unlockHere {
			session.UnlockWithoutUpdate(gen)
		}
	}()
	if !contextSelectionCurrent(sm, msg.SessionKey, session, id, selection) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	if one {
		continued := *msg
		continued.Content = e.i18n.T(MsgContextContinuePrompt)
		continued.contextMaintenanceResume = true
		unlockHere = false
		go e.processInteractiveMessageWith(p, &continued, session, agent, sm, key, e.commandWorkDir(agent, msg), msg.SessionKey, gen)
		return
	}
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	// Establish an exact-ID runtime before releasing any original queued input.
	if state != nil {
		state.mu.Lock()
		pending := len(state.pendingMessages) > 0
		state.mu.Unlock()
		if pending {
			restored := e.getOrCreateInteractiveStateWithPolicy(key, p, msg.ReplyCtx, session, sm, agent, msg.SessionKey, true, state)
			restored.mu.Lock()
			runtime, stopped := restored.agentSession, restored.stopped
			restored.mu.Unlock()
			if restored != state || runtime == nil || runtime.CurrentSessionID() != id || stopped {
				e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUnsafeResume))
				return
			}
		}
	}
	if err := e.queue.contextHold(key, session.ID, false); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(qWriteError))
		return
	}
	sm.mu.Lock()
	if sm.activeSession[msg.SessionKey] != session.ID || session.GetAgentSessionID() != id || !session.GetExplicitActivatedAt().Equal(selection) {
		sm.mu.Unlock()
		_ = e.queue.contextHold(key, session.ID, true)
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
		return
	}
	session.mu.Lock()
	session.ContextBlockedThreadID, session.ContextRepairReady = "", false
	session.mu.Unlock()
	err := sm.persistLocked()
	if err != nil {
		session.mu.Lock()
		session.ContextBlockedThreadID, session.ContextRepairReady = id, true
		session.mu.Unlock()
	}
	sm.mu.Unlock()
	if err != nil {
		_ = e.queue.contextHold(key, session.ID, true)
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgContextCleanFailed, fmt.Errorf("persist queue resume: %w", err)))
		return
	}
	if state != nil {
		state.mu.Lock()
		state.contextQueueHeld, state.contextResumeOne = false, false
		pending := len(state.pendingMessages) > 0
		state.mu.Unlock()
		if pending {
			unlockHere = false
			go func() {
				defer session.Unlock(gen)
				e.drainPendingMessages(state, session, sm, key, gen)
			}()
		}
	}
	e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextQueueResumed))
}
