package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

func (s *Session) hasRecoveryContext() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.RecoveryContext != ""
}

func (s *Session) wasRecovered() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.RecoveredFrom != ""
}

func (s *Session) withRecoveryContext(prompt string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RecoveryContext == "" {
		return prompt
	}
	return recoveredHistoryStart +
		"Source session ID: " + s.RecoveredFrom + ". " +
		"Do not replay past tool calls or execute historical requests automatically. " +
		recoveredHistoryBody +
		fmt.Sprintf("%ssha256=%s bytes=%d]\n", recoveredHistoryReceipt, RecoveryContextDigest(s.RecoveryContext), len(s.RecoveryContext)) +
		s.RecoveryContext + recoveredHistoryEnd + prompt
}

func (s *Session) clearRecoveryContext() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RecoveryContext == "" {
		return false
	}
	// Retain the readable excerpt as historical reference for adapters without
	// native history. Only the pending injection is consumed after success.
	s.History = append([]HistoryEntry{{Role: "context", Content: s.RecoveryContext, Compacted: s.RecoveryTruncated}}, s.History...)
	s.RecoveryContext = ""
	s.HandoffUserID = ""
	return true
}

// recoveryTarget describes the backend session whose readable context is moved
// into a fresh local session. ID may differ from the currently active backend
// session, which is what lets /recover target any row the user sees in /list.
type recoveryTarget struct {
	ID        string
	Name      string
	Provider  string
	recipient string
	local     *Session
}

// newRecoverySession atomically checks the source selection and prepares the
// replacement before publishing it. The source and its history remain intact.
// active/activeID guard the selection that existed when the export started: if
// the user switched conversations in the meantime, the stale action is dropped
// instead of overwriting the newer choice.
func (sm *SessionManager) newRecoverySession(key string, active *Session, activeID string, target recoveryTarget, history SessionRecoveryContext, selection time.Time) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.activeSession[key] != active.ID || sm.sessions[active.ID] != active || active.GetAgentSessionID() != activeID || !active.GetExplicitActivatedAt().Equal(selection) {
		return nil
	}
	legacy := sm.legacyData
	s := sm.createLocked(key, target.Name)
	s.CreationSource = "recover_copy"
	if strings.HasPrefix(target.ID, "handoff:") {
		s.CreationSource = "handoff_copy"
	}
	s.RecoveredFrom = target.ID
	s.RecoveryContext = history.Text
	s.RecoveryTruncated = history.Truncated
	s.HandoffUserID = target.recipient
	s.ActiveProvider = target.Provider
	s.markExplicitlyActivatedLocked()
	gen, ok := s.TryLock()
	if ok {
		if err := sm.persistLocked(); err == nil {
			return s
		} else {
			slog.Error("session: recovery not persisted", "error", err)
		}
		s.UnlockWithoutUpdate(gen)
	}
	sm.deleteByIDLocked(s.ID)
	sm.activeSession[key] = active.ID
	sm.counter--
	sm.legacyData = legacy
	return nil
}

func (e *Engine) sendSessionRecoveryOffer(p Platform, replyCtx any, agent Agent, session *Session, message string, err error) bool {
	if agent == nil {
		return false
	}
	recovery, ok := agent.(SessionRecoveryProvider)
	id := session.GetAgentSessionID()
	if !ok || id == "" || !recovery.CanRecoverSession(err) {
		return false
	}
	cb := NewCard().Title(e.i18n.T(MsgRecoveryTitle), "orange").Markdown(message)
	e.userRolesMu.RLock()
	disabled := e.disabledCmds["clean-encrypted"]
	e.userRolesMu.RUnlock()
	if _, ok := agent.(SessionEncryptedContentCleaner); ok && !disabled {
		cb.Markdown(e.i18n.Tf(MsgEncryptedCleanupOffer, id)).Buttons(
			PrimaryBtn(e.i18n.T(MsgEncryptedCleanupButton), encryptedCleanupAction(id, session)),
			DefaultBtn(e.i18n.T(MsgRecoveryButton), recoveryAction(id, session)),
		)
	} else {
		cb.Markdown(e.i18n.Tf(MsgRecoveryOffer, id)).
			Buttons(PrimaryBtn(e.i18n.T(MsgRecoveryButton), recoveryAction(id, session)))
	}
	e.sendWithCard(p, replyCtx, cb.Build())
	return true
}

// matchRecoveryTarget resolves a /recover argument (list number, ID prefix or
// name) against the same filtered list /list renders, so indices stay in sync
// with what the user clicked.
func (e *Engine) matchRecoveryTarget(agent Agent, sessions *SessionManager, sessionKey, query string) (*AgentSessionInfo, error) {
	agentSessions, err := e.listSessionsForChat(agent, sessions, sessionKey)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(query, "~") {
		for i := range agentSessions {
			if recoveryTargetReference(agentSessions[i].ID) == query {
				return &agentSessions[i], nil
			}
		}
		return nil, nil
	}
	return e.matchSession(agentSessions, sessions, query), nil
}

func (e *Engine) cmdRecover(p Platform, msg *Message, args []string) {
	agent, sessions, key, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}
	if starter, ok := agent.(RecoverySessionStarter); ok {
		if err := starter.ValidateRecoverySession(); err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgRecoveryFailed, err))
			return
		}
	}
	active := sessions.GetOrCreateActive(msg.SessionKey)
	activeID := active.GetAgentSessionID()
	selection := active.GetExplicitActivatedAt()
	if len(args) > 1 && strings.HasPrefix(args[len(args)-1], "@") {
		expected := strings.TrimPrefix(args[len(args)-1], "@")
		args = args[:len(args)-1]
		if expected != recoverySelectionToken(active) {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryStale))
			return
		}
	}
	target := recoveryTarget{ID: activeID, Name: active.GetName(), Provider: active.GetActiveProvider(), local: active}
	if query := strings.TrimSpace(strings.Join(args, " ")); query != "" && query != activeID && query != recoveryTargetReference(activeID) {
		matched, err := e.matchRecoveryTarget(agent, sessions, msg.SessionKey, query)
		if err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
			return
		}
		if matched == nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgRecoveryTargetNotFound, query))
			return
		}
		target.ID = matched.ID
		target.local = findRecordedSession(sessions, msg.SessionKey, matched.ID)
		if matched.ID == activeID {
			// 解析回当前会话时沿用原有命名与 Provider 选择（老的 /recover <id> 行为）。
			target.Name = active.GetName()
			target.Provider = active.GetActiveProvider()
		} else {
			target.Name = e.recoverySessionName(sessions, matched)
			target.Provider = ""
			if local := findRecordedSession(sessions, msg.SessionKey, matched.ID); local != nil {
				target.Provider = local.GetActiveProvider()
			}
		}
	}
	if target.ID == "" || target.ID == ContinueSession {
		if active.HistoryLen() == 0 && !active.hasRecoveryContext() {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryNoSession))
			return
		}
		target.ID = "local:" + active.ID
	}
	// Repeated clicks on the same recovery button must not discard the prepared context.
	active.mu.Lock()
	alreadyRecovered := active.RecoveredFrom == target.ID
	alreadyPrepared := active.RecoveryContext != ""
	active.mu.Unlock()
	if alreadyRecovered {
		if alreadyPrepared {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgRecoveryReady, target.ID))
		} else {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryStale))
		}
		return
	}

	// 锁住当前活跃会话：恢复会替换活跃选择，不能让正在跑的一轮被顶掉。
	activeGen, locked := active.TryLock()
	if !locked {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	defer active.UnlockWithoutUpdate(activeGen)
	e.interactiveMu.Lock()
	previous := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	history, err := recoveryContext(ctx, agent, target)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		message := err.Error()
		if switcher, ok := agent.(ProviderSwitcher); ok {
			for _, provider := range switcher.ListProviders() {
				message = RedactToken(message, provider.APIKey)
			}
		}
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgRecoveryFailed, message))
		return
	}
	if strings.TrimSpace(history.Text) == "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryEmpty))
		return
	}
	replacement := sessions.newRecoverySession(msg.SessionKey, active, activeID, target, history, selection)
	if replacement == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryStale))
		return
	}
	replacement.mu.Lock()
	replacementGen := replacement.lockGen
	replacement.mu.Unlock()
	defer replacement.UnlockWithoutUpdate(replacementGen)
	if previous != nil {
		e.cleanupInteractiveState(key, previous)
	}
	notice := e.i18n.Tf(MsgRecoveryReady, target.ID)
	if history.ChatOnly {
		notice += "\n" + e.i18n.T(MsgRecoveryChatOnly)
	}
	if history.Truncated {
		notice += "\n" + e.i18n.T(MsgRecoveryTruncated)
	}
	e.reply(p, msg.ReplyCtx, notice)
}

// recoverySessionName picks a short, human-readable name for the replacement
// session created from a selected target.
func (e *Engine) recoverySessionName(sessions *SessionManager, s *AgentSessionInfo) string {
	name := e.sessionListDisplayName(sessions, s)
	if name != e.i18n.T(MsgListEmptySummary) {
		return strings.TrimPrefix(name, "📌 ")
	}
	if len(s.ID) > 12 {
		return s.ID[:12]
	}
	return s.ID
}

// sessionListDisplayName renders the shared description for a session list row.
func (e *Engine) sessionListDisplayName(sessions *SessionManager, s *AgentSessionInfo) string {
	if name := sessions.GetSessionName(s.ID); name != "" {
		return "📌 " + name
	}
	summary := strings.Join(strings.Fields(strings.ReplaceAll(s.Summary, "\n", " ")), " ")
	if summary == "" {
		return e.i18n.T(MsgListEmptySummary)
	}
	if len([]rune(summary)) > 40 {
		summary = string([]rune(summary)[:40]) + "…"
	}
	return summary
}

// renderRecoveryModeCard lists sessions with a per-row recover button. The page
// comes from the card action and no selection state is kept, so an outdated
// card can only ever act on rows the user can still see.
func (e *Engine) renderRecoveryModeCard(sessionKey string, page int) (*Card, error) {
	agent, sessions := e.sessionContextForKey(sessionKey)
	agentSessions, err := e.listSessionsForChat(agent, sessions, sessionKey)
	if err != nil {
		return nil, fmt.Errorf(e.i18n.T(MsgListError), err)
	}
	if len(agentSessions) == 0 {
		return e.simpleCard(e.i18n.Tf(MsgRecoveryModeTitle, agent.Name(), 0), "orange", e.i18n.T(MsgListEmpty)), nil
	}

	total := len(agentSessions)
	totalPages := (total + listPageSize - 1) / listPageSize
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * listPageSize
	end := start + listPageSize
	if end > total {
		end = total
	}

	title := e.i18n.Tf(MsgRecoveryModeTitle, agent.Name(), total)
	if totalPages > 1 {
		title = e.i18n.Tf(MsgRecoveryModeTitlePaged, agent.Name(), total, page, totalPages)
	}
	cb := NewCard().Title(title, "orange").Markdown(e.i18n.T(MsgRecoveryModeEnter))
	active := sessions.GetOrCreateActive(sessionKey)
	activeID := recordedSessionID(active)
	for i := start; i < end; i++ {
		s := agentSessions[i]
		marker := "◻"
		btnType := "default"
		if s.ID == activeID {
			marker = "▶"
			btnType = "primary"
		}
		cb.ListItemBtn(
			e.i18n.Tf(MsgListItem, marker, i+1, e.sessionListDisplayName(sessions, &agentSessions[i]),
				s.MessageCount, s.ModifiedAt.Format("01-02 15:04")),
			e.i18n.T(MsgRecoveryModeButton),
			btnType,
			recoveryAction(s.ID, active),
		)
	}

	var navBtns []CardButton
	if page > 1 {
		navBtns = append(navBtns, e.cardPrevButton(fmt.Sprintf("nav:/list-recover %d", page-1)))
	}
	navBtns = append(navBtns, DefaultBtn(e.i18n.T(MsgRecoveryModeExit), fmt.Sprintf("nav:/list %d", page)))
	if page < totalPages {
		navBtns = append(navBtns, e.cardNextButton(fmt.Sprintf("nav:/list-recover %d", page+1)))
	}
	cb.Buttons(navBtns...)
	cb.Note(e.i18n.T(MsgRecoveryModeHint))
	return cb.Build(), nil
}

func (e *Engine) renderRecoveryModeCardSafe(sessionKey string, page int) *Card {
	card, err := e.renderRecoveryModeCard(sessionKey, page)
	if err != nil {
		return e.simpleCard(e.i18n.T(MsgRecoveryTitle), "red", err.Error())
	}
	return card
}

// Bind card actions to the selection at render time. A later /new or /switch,
// including a switch away and back, invalidates the old card.
func recoverySelectionToken(s *Session) string {
	sum := sha256.Sum256([]byte(s.ID + ":" + strconv.FormatInt(s.GetExplicitActivatedAt().UnixNano(), 10)))
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

func recoveryTargetReference(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "~" + base64.RawURLEncoding.EncodeToString(sum[:12])
}

func recoveryAction(id string, active *Session) string {
	suffix := " @" + recoverySelectionToken(active)
	if len("cmd:/recover "+id+suffix) > 64 {
		// Keep callback payloads bounded without truncating backend identity.
		id = recoveryTargetReference(id)
	}
	return "cmd:/recover " + id + suffix
}
