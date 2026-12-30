package core

import (
	"context"
	"crypto/rand"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const handoffTTL = 10 * time.Minute

// handoffReadTimeout 限制原生工作记录读取耗时；超时或读取失败时回退到
// 本地已记录的聊天内容，避免交接请求被上游阻塞。
var handoffReadTimeout = 30 * time.Second

// An invitation is neither an execution grant nor a backend resume token. Only
// the addressed private inbox can consume it, once, on this daemon.
type sessionHandoff struct {
	from, to *Engine
	link     relayLiveLink
	store    *SessionManager
	source   *Session
	ref      string
	history  SessionRecoveryContext
	expires  time.Time
	outbound *remoteBinding
	remote   *remoteHandoffTransfer
	sendID   string
	accepted bool // local acceptance, protected by RelayManager.mu
}

func (h *sessionHandoff) linkedLocked(rm *RelayManager) bool {
	if h.remote != nil {
		return h.to != nil && rm.engines[h.to.name] == h.to && rm.live.Inboxes[h.to.name] == h.link.Target &&
			rm.live.InboxGenerations[h.to.name] == h.remote.header.Inbox && rm.tasks != nil && rm.tasks.Generation == h.remote.header.ReceiverGeneration
	}
	if h.from == nil || h.to == nil || h.from == h.to || h.link.Disabled || operationDenied(h.link.DeniedOperations, "submit") {
		return false
	}
	link, bound := rm.live.Links[relaySourceKey(h.from.name, h.link.Source.SessionKey)][h.to.name]
	inbox, registered := rm.live.Inboxes[h.to.name]
	return bound && registered && link == h.link && inbox == link.Target &&
		rm.engines[h.from.name] == h.from && rm.engines[h.to.name] == h.to
}

func (e *Engine) allowsHandoff(user string) bool {
	if user == "" || e.ctx.Err() != nil || !e.isAdmin(user) {
		return false
	}
	for _, command := range []string{"handoff", "bind", "relay", "history", "recover"} {
		if e.relayCommandDisabled(command, user) {
			return false
		}
	}
	return true
}

func (h *sessionHandoff) allowedLocked(rm *RelayManager) bool {
	if h.remote != nil {
		return rm.liveEnabledLocked() && h.linkedLocked(rm) && h.to.allowsHandoff(h.link.Target.UserID)
	}
	return rm.liveEnabledLocked() && h.linkedLocked(rm) && h.from.allowsHandoff(h.link.Source.UserID) && h.to.allowsHandoff(h.link.Target.UserID)
}

func privateHandoffMessage(p Platform, msg *Message) bool {
	return msg.queueReceipt == nil && privateHandoffUserMessage(p, msg)
}

func privateHandoffUserMessage(p Platform, msg *Message) bool {
	detector, ok := p.(PrivateChatDetector)
	return ok && msg.SessionKey != "" && msg.UserID != "" && msg.schedule == nil && !msg.FromHeartbeat &&
		msg.relayTurn == nil && msg.relaySetup == nil && msg.relayFollowup == nil && detector.IsPrivateChat(msg.ReplyCtx)
}

func (e *Engine) handoffTurnAllowed(p Platform, msg *Message, s *Session) bool {
	s.mu.Lock()
	user := s.HandoffUserID
	s.mu.Unlock()
	if user == "" {
		return true
	}
	if msg.UserID != user || !privateHandoffUserMessage(p, msg) || !e.allowsHandoff(user) {
		return false
	}
	if receipt := msg.queueReceipt; receipt != nil {
		// A genuine user's queued turn is not an automatic replay of the handoff.
		e.queue.mu.Lock()
		defer e.queue.mu.Unlock()
		i := queueIndex(e.queue.items, receipt.id)
		if i < 0 {
			return false
		}
		v := e.queue.items[i]
		return v.Claim == "run" && !v.Paused && v.Actor == user && v.Platform == p.Name() && v.Session == msg.SessionKey && v.Conversation == s.ID
	}
	return true
}

func (e *Engine) handoffCard(p Platform, targets []string) *Card {
	var body string
	if len(targets) == 0 {
		body = e.i18n.T(MsgHandoffSetup)
	} else {
		body = e.i18n.Tf(MsgHandoffUsage, strings.Join(targets, ", "))
	}
	card := NewCard().Title(e.i18n.T(MsgHandoff), "orange").Markdown(body)
	if len(targets) == 0 {
		return card.Build()
	}
	// 统一走 cmd: 派发：卡片动作层没有 /handoff 处理器，且私聊判定依赖
	// cmd: 路径构造的 ReplyCtx。
	for _, target := range targets {
		card.ButtonsEqual(DefaultBtn(target, "cmd:/handoff "+target))
	}
	return card.Build()
}

// handoffInviteCard builds the recipient's consent card. The accept button
// dispatches the same one-time command as manual confirmation, so clicking is
// the only way to switch the recipient session; sending an offer never switches
// it automatically.
func (e *Engine) handoffInviteCard(from, code string) *Card {
	return NewCard().
		Title(e.i18n.Tf(MsgHandoffInviteTitle, from), "orange").
		Markdown(e.i18n.T(MsgHandoffInviteBody)).
		ButtonsEqual(PrimaryBtn(e.i18n.T(MsgHandoffAcceptButton), "cmd:/handoff accept "+code)).
		Build()
}

func (e *Engine) cmdHandoff(p Platform, msg *Message, args []string) {
	rm := e.relayManager
	if rm == nil {
		e.replyWithCard(p, msg.ReplyCtx, e.handoffCard(p, nil))
		return
	}
	if !privateHandoffMessage(p, msg) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayLivePrivateOnly))
		return
	}
	if !e.allowsHandoff(msg.UserID) {
		e.replyWithCard(p, msg.ReplyCtx, e.handoffCard(p, nil))
		return
	}
	if !rm.LiveEnabled() {
		e.replyWithCard(p, msg.ReplyCtx, e.handoffCard(p, nil))
		return
	}
	actor := relayInbox{p.Name(), msg.SessionKey, msg.UserID}
	agent, sm, key, workspace, err := e.commandContextWithWorkspace(p, msg)
	if err != nil || (e.multiWorkspace && workspace == "") {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffUnavailable))
		return
	}
	if len(args) == 0 {
		e.openHandoffPicker(p, msg, agent, sm)
		return
	}
	if e.handleHandoffPicker(p, msg, args, agent, sm) {
		return
	}
	if len(args) > 2 || (args[0] == "accept" && len(args) != 2) {
		e.openHandoffPicker(p, msg, agent, sm)
		return
	}
	var notice string
	if args[0] == "accept" {
		rm.mu.RLock()
		invitation := rm.handoffs[args[1]]
		rm.mu.RUnlock()
		notice = e.acceptHandoff(actor, args[1], agent, sm, key)
		if detacher, ok := p.(CardFormReplyDetacher); ok {
			// A form reply is only callback feedback. Keep a durable result in
			// the same chat as well, instead of putting the entire result in a toast.
			rm.mu.RLock()
			accepted := invitation != nil && (invitation.accepted || invitation.remote != nil && invitation.remote.state == "accepted")
			retryable := rm.handoffs[args[1]] == invitation && invitation != nil && time.Now().Before(invitation.expires)
			rm.mu.RUnlock()
			if accepted || !retryable {
				e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgHandoff), "blue").Markdown(notice).Build())
				e.reply(p, detacher.DetachCardFormReply(msg.ReplyCtx), notice)
			} else {
				e.reply(p, msg.ReplyCtx, notice)
			}
			return
		}
	} else {
		notice = e.offerHandoff(actor, args, agent, sm)
	}
	e.reply(p, msg.ReplyCtx, notice)
}

// handoffHistory snapshots the source work record. When the agent supports it,
// the native readable work log (visible messages, tool calls/results and native
// summaries) is used directly; any read error, timeout or empty result falls
// back to the local recorded conversation. Sensitive entries are always dropped
// before truncation so secrets never reach the recipient.
func handoffHistory(ctx context.Context, s *Session, ref string, agent Agent) SessionRecoveryContext {
	var providers []ProviderConfig
	if ps, ok := agent.(ProviderSwitcher); ok {
		providers = ps.ListProviders()
	}
	nativeID := ref != "" && ref != ContinueSession && !strings.HasPrefix(ref, "local:")
	if nativeID {
		if provider, ok := agent.(SessionWorkLogProvider); ok {
			workLog, err := provider.GetSessionWorkLog(ctx, ref)
			if err == nil && len(workLog.Entries) > 0 {
				entries, omitted := handoffFilterEntries(workLog.Entries, providers, true)
				history := formatRecoveryHistory(entries)
				if strings.TrimSpace(history.Text) != "" {
					history.ChatOnly = false
					history.Truncated = history.Truncated || workLog.Truncated || omitted
					return history
				}
				if omitted {
					slog.Info("handoff: native work log had no safe entries; using recorded conversation", "agent", agent.Name())
				}
			}
			if err != nil {
				slog.Warn("handoff: native work log unavailable; using recorded conversation", "agent", agent.Name(), "error", err)
			}
		}
	}
	entries := s.GetHistory(0)
	chat, omitted := handoffFilterEntries(entries, providers, false)
	omitted = omitted || s.hasRecoveryContext()
	history := formatRecoveryHistory(chat)
	history.Truncated = history.Truncated || omitted
	return history
}

// handoffFilterEntries keeps only readable roles, drops entries matching known
// sensitive patterns and redacts configured provider keys. Native work logs may
// carry tool progress and compaction summaries; local fallback stays limited to
// visible user/assistant messages and never exports nested recovery blocks.
func handoffFilterEntries(entries []HistoryEntry, providers []ProviderConfig, native bool) ([]HistoryEntry, bool) {
	kept := make([]HistoryEntry, 0, len(entries))
	omitted := false
	for _, entry := range entries {
		allowed := entry.Role == "user" || entry.Role == "assistant"
		if native {
			switch entry.Role {
			case "context", "tool call", "tool result":
				allowed = true
			}
		}
		if !allowed {
			omitted = true
			continue
		}
		if sensitiveReview.MatchString(entry.Content) {
			omitted = true
			continue
		}
		for _, provider := range providers {
			entry.Content = RedactToken(entry.Content, provider.APIKey)
		}
		kept = append(kept, entry)
	}
	return kept, omitted
}

func (e *Engine) offerHandoff(actor relayInbox, args []string, agent Agent, sm *SessionManager) string {
	rm := e.relayManager
	denied := e.i18n.T(MsgHandoffUnavailable)
	var h *sessionHandoff
	var ok bool
	if strings.Contains(args[0], "@") {
		_, binding, bound := rm.findRemoteBinding(e.name, actor.SessionKey, args[0])
		ok = bound && rm.remoteHandoffAllowed(e, actor, binding)
		h = &sessionHandoff{from: e, store: sm, outbound: &binding, link: relayLiveLink{Source: actor}}
	} else {
		rm.mu.RLock()
		link := rm.live.Links[relaySourceKey(e.name, actor.SessionKey)][args[0]]
		h = &sessionHandoff{from: e, to: rm.engines[args[0]], link: link, store: sm}
		ok = link.Source == actor && h.allowedLocked(rm)
		rm.mu.RUnlock()
	}
	if !ok {
		return denied
	}
	s := sm.FindByID(sm.ActiveSessionID(actor.SessionKey))
	if len(args) == 2 {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 || e.relayCommandDisabled("list", actor.UserID) {
			return denied
		}
		rows, err := e.listSessionsForChat(agent, sm, actor.SessionKey)
		if err != nil || n > len(rows) {
			return denied
		}
		s = findRecordedSession(sm, actor.SessionKey, rows[n-1].ID)
	}
	if s == nil || findRecordedSession(sm, actor.SessionKey, recordedSessionID(s)) != s {
		return denied
	}
	gen, ok := s.TryLock()
	if !ok {
		return e.i18n.T(MsgPreviousProcessing)
	}
	ctx, cancel := context.WithTimeout(e.ctx, handoffReadTimeout)
	defer cancel()
	h.source, h.ref = s, recordedSessionID(s)
	h.history = handoffHistory(ctx, s, h.ref, agent)
	s.UnlockWithoutUpdate(gen)
	if h.history.Text == "" {
		return e.i18n.T(MsgRecoveryEmpty)
	}
	return h.deliver(rm)
}

func (h *sessionHandoff) deliver(rm *RelayManager) string {
	if h.outbound != nil {
		return h.deliverRemote(rm)
	}
	notice, _ := h.deliverLocal(rm, h.to.ctx, false)
	return notice
}

func (h *sessionHandoff) deliverLocal(rm *RelayManager, ctx context.Context, keepUnknown bool) (string, handoffDeliveryState) {
	denied := h.from.i18n.T(MsgHandoffUnavailable)
	if ctx.Err() != nil {
		return denied, handoffFailed
	}
	p := h.to.platformForName(h.link.Target.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return denied, handoffFailed
	}
	h.to.platformLifecycleMu.Lock()
	ready := h.to.platformReady[p] && !h.to.stopping
	h.to.platformLifecycleMu.Unlock()
	if !ready {
		return denied, handoffFailed
	}
	replyCtx, err := rc.ReconstructReplyCtx(h.link.Target.SessionKey)
	if err != nil {
		return denied, handoffFailed
	}
	code := rand.Text()
	h.sendID = code
	h.expires = time.Now().Add(handoffTTL)
	rm.mu.Lock()
	if !h.allowedLocked(rm) {
		rm.mu.Unlock()
		return denied, handoffFailed
	}
	if rm.handoffs == nil {
		rm.handoffs = make(map[string]*sessionHandoff)
	}
	for key, old := range rm.handoffs {
		if old.from == h.from && old.to == h.to && old.link.Source == h.link.Source {
			delete(rm.handoffs, key)
		}
	}
	rm.handoffs[code] = h
	rm.mu.Unlock()
	forget := func() {
		rm.mu.Lock()
		delete(rm.handoffs, code)
		rm.mu.Unlock()
	}
	// 支持卡片的平台发送带“同意交接”按钮的交互卡片，点击后以按钮命令触发
	// 一次性 accept；不支持卡片的平台仍回退到纯文本确认命令。
	var sendErr error
	attempted := false
	if sender, ok := p.(CardSender); ok {
		if waitErr := h.to.waitOutgoing(p); waitErr != nil {
			slog.Warn("handoff invite: outgoing rate limit", "platform", p.Name(), "error", waitErr)
			sendErr = waitErr
		} else if ctx.Err() != nil {
			sendErr = ctx.Err()
		} else {
			attempted = true
			sendErr = sender.SendCard(ctx, replyCtx, h.to.renderCardForPlatform(p, h.to.handoffInviteCard(h.from.name, code)))
			if sendErr != nil {
				slog.Error("handoff invite card send failed", "platform", p.Name(), "error", sendErr)
			}
		}
	} else {
		attempted = true
		sendErr = h.to.sendWithError(p, replyCtx, h.to.i18n.Tf(MsgHandoffInvite, h.from.name, code))
	}
	if sendErr != nil {
		// A platform error after sending can hide a visible invitation. Batches
		// retain its one-time code instead of offering a duplicate on retry.
		if keepUnknown && attempted {
			time.AfterFunc(time.Until(h.expires), forget)
			return denied, handoffUnknown
		}
		forget()
		return denied, handoffFailed
	}
	time.AfterFunc(time.Until(h.expires), forget)
	return h.from.i18n.Tf(MsgHandoffSent, h.to.name), handoffSent
}

func (e *Engine) acceptHandoff(actor relayInbox, code string, agent Agent, sm *SessionManager, key string) string {
	denied := e.i18n.T(MsgHandoffUnavailable)
	rm := e.relayManager
	rm.mu.RLock()
	h := rm.handoffs[code]
	ok := h != nil && h.to == e && h.link.Target == actor && time.Now().Before(h.expires) && h.allowedLocked(rm)
	rm.mu.RUnlock()
	if !ok {
		return denied
	}
	if h.remote != nil {
		return e.acceptRemoteHandoff(actor, code, agent, sm, key, h)
	}
	if starter, ok := agent.(RecoverySessionStarter); ok && starter.ValidateRecoverySession() != nil {
		return denied
	}
	active := sm.GetOrCreateActive(actor.SessionKey)
	gen, ok := active.TryLock()
	if !ok {
		return e.i18n.T(MsgPreviousProcessing)
	}
	defer active.UnlockWithoutUpdate(gen)
	id, selection := active.GetAgentSessionID(), active.GetExplicitActivatedAt()
	e.interactiveMu.Lock()
	previous := e.interactiveStates[key]
	e.interactiveMu.Unlock()

	// Claim once, under the same lock used for inbox changes. Do not hold the
	// relay lock over session persistence, teardown, or platform calls.
	rm.mu.Lock()
	if rm.handoffs[code] != h || !time.Now().Before(h.expires) || !h.allowedLocked(rm) {
		rm.mu.Unlock()
		return denied
	}
	delete(rm.handoffs, code)
	rm.mu.Unlock()
	if findRecordedSession(h.store, h.link.Source.SessionKey, h.ref) != h.source {
		return denied
	}
	target := recoveryTarget{ID: "handoff:" + h.from.name + ":" + h.source.ID, Name: e.i18n.Tf(MsgHandoffName, h.from.name), recipient: actor.UserID}
	replacement := sm.newRecoverySession(actor.SessionKey, active, id, target, h.history, selection)
	if replacement == nil {
		return denied
	}
	rm.mu.Lock()
	h.accepted = true
	rm.mu.Unlock()
	h.notifyAccepted(h.to.name)
	replacement.mu.Lock()
	replacementGen := replacement.lockGen
	replacement.mu.Unlock()
	defer replacement.UnlockWithoutUpdate(replacementGen)
	e.cancelAutoRetry(actor.SessionKey)
	if previous != nil {
		e.cleanupInteractiveState(key, previous)
	}
	notice := e.i18n.Tf(MsgHandoffReady, h.from.name, replacement.ID)
	if h.history.ChatOnly {
		notice += "\n" + e.i18n.T(MsgRecoveryChatOnly)
	}
	if h.history.Truncated {
		notice += "\n" + e.i18n.T(MsgRecoveryTruncated)
	}
	return notice
}

func (h *sessionHandoff) notifyAccepted(label string) {
	p := h.from.platformForName(h.link.Source.Platform)
	if rc, ok := p.(ReplyContextReconstructor); ok {
		replyCtx, err := rc.ReconstructReplyCtx(h.link.Source.SessionKey)
		if err == nil {
			err = h.from.sendWithError(p, replyCtx, h.from.i18n.Tf(MsgHandoffAccepted, label))
		}
		if err != nil {
			slog.Warn("handoff: source receipt notification failed", "project", h.from.name, "error", err)
		}
	}
}
