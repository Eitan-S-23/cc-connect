package core

import (
	"context"
	"strings"
	"time"
)

// Keep both the native identity and selection intact in a bounded callback.
func encryptedCleanupAction(id string, session *Session) string {
	return "cmd:/clean-encrypted now " + recoveryTargetReference(id) + " @" + recoverySelectionToken(session)
}

func IsEncryptedCleanupCommand(text string) bool {
	parts := splitCommandArgs(text)
	if len(parts) == 0 {
		return false
	}
	command := strings.TrimPrefix(strings.ToLower(parts[0]), "/")
	command, _, _ = strings.Cut(command, "@")
	return matchPrefix(command, builtinCommands) == "clean-encrypted"
}

func (e *Engine) encryptedCleanupAutoEnabled() bool {
	e.userRolesMu.RLock()
	disabled := e.disabledCmds["clean-encrypted"]
	e.userRolesMu.RUnlock()
	return !disabled && e.projectState != nil && e.projectState.EncryptedCleanupAutoEnabled()
}

func (e *Engine) encryptedCleanupError(agent Agent, result EncryptedContentCleanupResult, err error) string {
	detail := err.Error()
	if switcher, ok := agent.(ProviderSwitcher); ok {
		for _, provider := range switcher.ListProviders() {
			detail = RedactToken(detail, provider.APIKey)
		}
	}
	if result.BackupPath != "" {
		detail += "\n" + e.i18n.Tf(MsgEncryptedCleanupBackup, result.BackupPath)
	}
	return detail
}

func (e *Engine) encryptedCleanupMenu(session *Session) *Card {
	status, label, action := MsgEncryptedCleanupDisabled, MsgEncryptedCleanupEnable, "cmd:/clean-encrypted on"
	if e.encryptedCleanupAutoEnabled() {
		status, label, action = MsgEncryptedCleanupEnabled, MsgEncryptedCleanupDisable, "cmd:/clean-encrypted off"
	}
	cb := NewCard().Title(e.i18n.T(MsgEncryptedCleanupTitle), "orange").
		Markdown(e.i18n.Tf(MsgEncryptedCleanupMenu, e.i18n.T(status)))
	id := session.GetAgentSessionID()
	if id != "" && id != ContinueSession {
		cb.Buttons(PrimaryBtn(e.i18n.T(MsgEncryptedCleanupButton), encryptedCleanupAction(id, session)),
			DefaultBtn(e.i18n.T(label), action))
	} else {
		cb.Markdown(e.i18n.T(MsgEncryptedCleanupNoSession)).Buttons(DefaultBtn(e.i18n.T(label), action))
	}
	return cb.Build()
}

func (e *Engine) cmdCleanEncrypted(p Platform, msg *Message, args []string) {
	agent, sessions, key, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}
	cleaner, ok := agent.(SessionEncryptedContentCleaner)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupUnsupported))
		return
	}
	active := sessions.GetOrCreateActive(msg.SessionKey)
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		e.replyWithCard(p, msg.ReplyCtx, e.encryptedCleanupMenu(active))
		return
	}
	if len(args) == 1 && (args[0] == "on" || args[0] == "off") {
		if e.projectState == nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, "project state is unavailable"))
			return
		}
		if err := e.projectState.SetEncryptedCleanupAuto(args[0] == "on"); err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, err))
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.encryptedCleanupMenu(active))
		return
	}
	if args[0] == "now" {
		args = args[1:]
	}
	id := active.GetAgentSessionID()
	selection := active.GetExplicitActivatedAt()
	if id == "" || id == ContinueSession {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupNoSession))
		return
	}
	if len(args) == 2 && strings.HasPrefix(args[1], "@") {
		if strings.TrimPrefix(args[1], "@") != recoverySelectionToken(active) {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupStale))
			return
		}
		args = args[:1]
	}
	if len(args) > 1 {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupUsage))
		return
	}
	if len(args) == 1 && args[0] != id && args[0] != recoveryTargetReference(id) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupStale))
		return
	}
	gen, locked := active.TryLock()
	if !locked {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	unlockHere := true
	defer func() {
		if unlockHere {
			active.UnlockWithoutUpdate(gen)
		}
	}()

	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if state != nil {
		state.mu.Lock()
		as := state.agentSession
		held := state.encryptedQueueHeld
		state.mu.Unlock()
		if as != nil && as.CurrentSessionID() != id {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupStale))
			return
		}
		if held {
			e.closeEncryptedHeldState(key, state)
		} else {
			e.cleanupInteractiveState(key, state)
			state = nil
		}
	}
	if !e.awaitSessionClose(key) || e.checkUnsafeResume(key, id, true) {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, ErrSessionResumeUnsafe))
		return
	}

	// Pin selection during local file I/O, never during process teardown.
	sessions.mu.Lock()
	if sessions.activeSession[msg.SessionKey] != active.ID || sessions.sessions[active.ID] != active ||
		active.GetAgentSessionID() != id || !active.GetExplicitActivatedAt().Equal(selection) {
		sessions.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgEncryptedCleanupStale))
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	result, err := cleaner.CleanSessionEncryptedContent(ctx, id)
	cancel()
	sessions.mu.Unlock()
	if err != nil {
		detail := e.encryptedCleanupError(agent, result, err)
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedCleanupFailed, detail))
		return
	}
	text := e.i18n.Tf(MsgEncryptedCleanupUnchanged, id)
	if result.Removed > 0 {
		text = e.i18n.Tf(MsgEncryptedCleanupSuccess, result.Removed, id, result.BackupPath)
	}
	e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgEncryptedCleanupTitle), "green").Markdown(text).Build())
	if err := e.prepareEncryptedManualQueue(state, active, sessions, key, msg.SessionKey, agent, p, msg.ReplyCtx); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedQueueResumeFailed, err))
		return
	}
	if err := e.releaseEncryptedQueue(state, active, sessions, key, msg.SessionKey, id, selection); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgEncryptedQueueResumeFailed, err))
		return
	}
	if state != nil {
		state.mu.Lock()
		pending := len(state.pendingMessages) > 0
		state.mu.Unlock()
		if pending {
			unlockHere = false
			go func() {
				defer active.Unlock(gen)
				e.drainPendingMessages(state, active, sessions, key, gen)
			}()
		}
	}
}
