package core

import (
	"os"
	"path/filepath"
)

func (e *Engine) closeContextMaintenanceRuntime(key string, state *interactiveState, id string) error {
	if state == nil {
		if !e.awaitSessionClose(key) || e.checkUnsafeResume(key, id, true) {
			return ErrSessionResumeUnsafe
		}
		return nil
	}
	state.mu.Lock()
	as := state.agentSession
	if as != nil && as.CurrentSessionID() != id || state.pending != nil || state.pendingUserInput != nil {
		state.mu.Unlock()
		return ErrSessionResumeUnsafe
	}
	state.mu.Unlock()
	e.stopUnsolicitedReader(state)
	e.cancelAgentSessionIdleClose(state)
	state.mu.Lock()
	as = state.agentSession
	state.agentSession = nil
	state.mu.Unlock()
	if as != nil {
		e.closeAgentSessionWithTimeout(key, as, state.platform, state.replyCtx)
	}
	if !e.awaitSessionClose(key) || e.checkUnsafeResume(key, id, true) {
		return ErrSessionResumeUnsafe
	}
	return nil
}

func (e *Engine) injectContextMaintenanceEnvironment(agent Agent, p Platform, source string) {
	if inj, ok := agent.(SessionEnvInjector); ok {
		vars := []string{"CC_PROJECT=" + e.name, "CC_SESSION_KEY=" + source}
		if e.dataDir != "" {
			vars = append(vars, "CC_DATA_DIR="+e.dataDir)
		}
		if exe, err := os.Executable(); err == nil {
			vars = append(vars, "CC_CONNECT_BIN="+exe, "PATH="+filepath.Dir(exe)+string(filepath.ListSeparator)+os.Getenv("PATH"))
		}
		inj.SetSessionEnv(vars)
	}
	if inj, ok := agent.(PlatformPromptInjector); ok {
		prompt := ""
		if formatting, ok := p.(FormattingInstructionProvider); ok {
			prompt = formatting.FormattingInstructions()
		}
		inj.SetPlatformPrompt(prompt)
	}
}

func (e *Engine) cmdSavedNativeCompress(p Platform, msg *Message, agent Agent, sm *SessionManager, key string, session *Session, starter ContextMaintenanceStarter) {
	id, selection := session.GetAgentSessionID(), session.GetExplicitActivatedAt()
	gen, locked := session.TryLock()
	if !locked {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	e.cancelAutoRetry(msg.SessionKey)
	e.send(p, msg.ReplyCtx, e.i18n.T(MsgCompressing))
	go func() {
		transferred := false
		defer func() {
			if !transferred {
				session.UnlockWithoutUpdate(gen)
			}
		}()
		e.ensureInteractiveStateForQueueing(key, p, msg.ReplyCtx)
		e.interactiveMu.Lock()
		state := e.interactiveStates[key]
		e.interactiveMu.Unlock()
		if !contextSelectionCurrent(sm, msg.SessionKey, session, id, selection) || e.closeContextMaintenanceRuntime(key, state, id) != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUnsafeResume))
			return
		}
		e.interactiveMu.Lock()
		if e.interactiveStates[key] != state || state.isStopped() || !contextSelectionCurrent(sm, msg.SessionKey, session, id, selection) {
			e.interactiveMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextStale))
			return
		}
		e.injectContextMaintenanceEnvironment(agent, p, msg.SessionKey)
		as, err := starter.StartContextMaintenance(e.ctx, id, session.GetActiveProvider())
		if err != nil || as == nil || as.CurrentSessionID() != id || state.isStopped() || !contextSelectionCurrent(sm, msg.SessionKey, session, id, selection) {
			e.interactiveMu.Unlock()
			if as != nil {
				e.closeAgentSessionWithTimeout(key, as, p, msg.ReplyCtx)
			}
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextUnsafeResume))
			return
		}
		if _, native := as.(NativeContextCompressor); !native {
			e.interactiveMu.Unlock()
			e.closeAgentSessionWithTimeout(key, as, p, msg.ReplyCtx)
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgCompressNotSupported))
			return
		}
		state.mu.Lock()
		state.agentSession, state.agent, state.busySession = as, agent, session
		state.platform, state.replyCtx, state.ccSessionKey = p, msg.ReplyCtx, msg.SessionKey
		state.compacting, state.eventsNeedResync = true, true
		state.contextQueueHeld = session.contextHistoryBlocked()
		state.mu.Unlock()
		e.interactiveMu.Unlock()
		transferred = true
		e.runCompress(state, session, sm, key, p, msg.ReplyCtx, false, gen)
	}()
}
