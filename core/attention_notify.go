package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// 本文件实现「Agent 需要你」提醒（attention notify）。
//
// 背景：部分平台在 cc-connect 现有的完成信号上是静默的。飞书只在「新建消息」
// 且该消息真正 @ 到用户时才推送；流式卡片的增量更新和 reaction 表情都不会触发
// 推送。因此用户把手机飞书设置为「仅 @ 我的消息提醒」后，Agent 干完活或卡住等
// 人工确认时都不会响铃。
//
// 解决方式：在这些时刻额外补发一条独立短消息，消息里带一个真正生效的 @提及，
// 由平台侧可选接口 AttentionNotifier 实现。未实现该接口的平台退化为普通新消息
// （多数平台对新消息本身就会推送）。
//
// 该能力默认关闭，只有显式开启的项目才会补发消息，因此不影响任何既有部署。

// attentionNotifyTimeout bounds the extra platform call. The alert is
// best-effort: it must never stall the agent event loop, so a slow platform
// gives up long before the user notices.
const attentionNotifyTimeout = 10 * time.Second

// Scheduled turns have a synthetic sender. Only the platform can identify the
// owner of the reconstructed reply context; never substitute it for the actor.
type scheduledAttention struct {
	source string
	jobID  string
	muted  bool
}

// attentionTurn belongs to one event-loop turn. Snapshot routing before a
// queued message can replace it, and allow only one terminal notification.
type attentionTurn struct {
	engine    *Engine
	state     *interactiveState
	platform  Platform
	replyCtx  any
	userID    string
	userName  string
	startedAt time.Time
	failure   MsgKey
	finished  bool
	blocked   map[string]bool
	heartbeat *heartbeatAttention
	schedule  *scheduledAttention
	queue     *sessionQueueReceipt
	workCard  func(context.Context) (string, error)
}

func (n *attentionTurn) trackWorkCard(p Platform, handle func() any) {
	linker, ok := p.(WorkCardLinker)
	if !ok {
		return
	}
	n.workCard = func(ctx context.Context) (string, error) {
		if receipt := handle(); receipt != nil {
			return linker.WorkCardLink(ctx, receipt, n.engine.i18n.T(MsgAttentionWorkCard))
		}
		return "", nil
	}
}

func (e *Engine) newAttentionTurn(state *interactiveState, replyCtx any, startedAt time.Time) *attentionTurn {
	state.mu.Lock()
	defer state.mu.Unlock()
	n := &attentionTurn{
		engine: e, state: state, platform: state.platform, replyCtx: replyCtx,
		userID: state.currentUserID, userName: state.currentUserName,
		startedAt: startedAt, failure: MsgAttentionTurnFailed, schedule: state.schedule, queue: state.queueReceipt,
	}
	if state.fromHeartbeat {
		n.heartbeat = &heartbeatAttention{}
	}
	return n
}

func (n *attentionTurn) finish(success, silent bool) {
	if n == nil || n.finished {
		return
	}
	n.finished = true
	n.state.mu.Lock()
	stopped, silentStop := n.state.attentionStopRequested, n.state.attentionStopSilent
	n.state.mu.Unlock()
	if stopped {
		if silentStop {
			return
		}
		success = false
		n.failure = MsgAttentionStopped
	}
	if n.queue != nil {
		n.finishQueueAttention(success, silent)
		return
	}
	cfg := n.engine.effectiveAttentionNotify()
	if success {
		if silent || !cfg.OnTurnComplete || n.heartbeat != nil && !n.heartbeat.hasReply {
			return
		}
		if cfg.MinDuration > 0 && time.Since(n.startedAt) < cfg.MinDuration {
			return
		}
		text := strings.TrimSpace(cfg.Content)
		if text == "" {
			text = n.engine.i18n.T(MsgAttentionTurnComplete)
		}
		n.send(MsgAttentionTurnComplete, text, true)
		return
	}
	if !isInterruptedAttentionFailure(n.failure) && cfg.Enabled && cfg.OnError {
		// Raw errors may contain provider URLs, headers or credentials. The
		// normal error reply has the details; the alert only names the category.
		n.send(n.failure, n.engine.i18n.T(n.failure), n.heartbeat == nil)
		return
	}
	if isInterruptedAttentionFailure(n.failure) && cfg.Enabled && cfg.OnInterrupted {
		n.send(n.failure, n.engine.i18n.T(n.failure), n.heartbeat == nil)
	}
}

// isInterruptedAttentionFailure reports whether the terminal failure was a
// timeout, process exit or user interruption rather than an execution error.
func isInterruptedAttentionFailure(kind MsgKey) bool {
	switch kind {
	case MsgAttentionIdleTimeout, MsgAttentionTurnTimeout, MsgAttentionProcessExited, MsgAttentionStopped:
		return true
	default:
		return false
	}
}

func (n *attentionTurn) notifyQuestion(requestID string) {
	if n == nil {
		return
	}
	n.notifyBlockedOnce(requestID, MsgAttentionBlockedQuestion, n.engine.i18n.T(MsgAttentionBlockedQuestion), false)
}

func (n *attentionTurn) notifyBlocked(requestID, text string) {
	n.notifyBlockedOnce(requestID, MsgAttentionBlockedPermission, text, true)
}

func (n *attentionTurn) notifyBlockedOnce(requestID string, kind MsgKey, text string, permission bool) {
	if n == nil || n.finished {
		return
	}
	if requestID != "" {
		if n.blocked[requestID] {
			return
		}
		if n.blocked == nil {
			n.blocked = make(map[string]bool)
		}
		n.blocked[requestID] = true
	}
	cfg := n.engine.effectiveAttentionNotify()
	if permission && cfg.OnPermission || !permission && cfg.OnQuestion {
		n.send(kind, text, n.heartbeat == nil)
	}
}

// Some CLI transports report question tools without a separate input-request
// event. Recognize explicit tool signals; never infer questions from prose.
func (n *attentionTurn) notifyQuestionTool(event Event) {
	if n == nil {
		return
	}
	name := strings.ToLower(strings.ReplaceAll(event.ToolName, "_", ""))
	switch name {
	case "askuserquestion", "askuser", "askquestion", "requestuserinput", "question", "extensionselect":
	case "notifyuser":
		input := event.ToolInputRaw
		if input == nil {
			_ = json.Unmarshal([]byte(event.ToolInput), &input)
		}
		blocked, _ := input["BlockedOnUser"].(bool)
		if !blocked {
			return
		}
	default:
		return
	}
	id := event.RequestID
	if id == "" {
		input := event.ToolInput
		if input == "" && event.ToolInputRaw != nil {
			data, _ := json.Marshal(event.ToolInputRaw)
			input = string(data)
		}
		id = fmt.Sprintf("question-tool:%s:%x", name, sha256.Sum256([]byte(input)))
	}
	n.notifyQuestion(id)
}

// Direct supervisor alerts are not synthetic scheduler turns.
func (e *Engine) notifyBlocked(p Platform, replyCtx any, userID, userName, text string, allowMention bool) {
	if e.effectiveAttentionNotify().OnPermission {
		n := attentionTurn{engine: e, platform: p, replyCtx: replyCtx, userID: userID, userName: userName}
		n.send(MsgAttentionBlockedPermission, text, allowMention)
	}
}

func (n *attentionTurn) recipient() (userID, userName, result string) {
	if n.schedule == nil && n.heartbeat == nil {
		if strings.TrimSpace(n.userID) == "" {
			return "", "", "missing_sender"
		}
		return n.userID, n.userName, "sender"
	}
	resolver, ok := n.platform.(AttentionRecipientResolver)
	if !ok {
		return "", "", "no_resolver"
	}
	id, name, err := resolver.ResolveAttentionRecipient(n.replyCtx)
	if err != nil {
		return "", "", "unresolved"
	}
	if strings.TrimSpace(id) == "" || id == n.userID {
		return "", "", "invalid_recipient"
	}
	return id, name, "session_owner"
}

func (n *attentionTurn) logger(kind MsgKey) *slog.Logger {
	log := slog.With("project", n.engine.name, "platform", n.platform.Name(), "kind", kind)
	switch {
	case n.schedule != nil:
		return log.With("source", n.schedule.source, "job_id", n.schedule.jobID)
	case n.heartbeat != nil:
		return log.With("source", "heartbeat")
	case n.queue != nil:
		return log.With("source", "queue", "queue_item", n.queue.id)
	default:
		return log.With("source", "interactive")
	}
}

// Send exactly one independent alert. A failed mention may already have been
// delivered, so only fall back to plain text before attempting delivery.
func (n *attentionTurn) send(kind MsgKey, text string, allowMention bool) {
	n.sendWithPolicy(kind, text, allowMention, nil)
}

type attentionDeliveryPolicy struct {
	enabled bool
	mention bool
}

func (n *attentionTurn) sendWithPolicy(kind MsgKey, text string, allowMention bool, override func() attentionDeliveryPolicy) {
	e, p := n.engine, n.platform
	policy := func() attentionDeliveryPolicy {
		if override != nil {
			return override()
		}
		cfg := e.effectiveAttentionNotify()
		return attentionDeliveryPolicy{enabled: cfg.Enabled, mention: cfg.MentionUser}
	}
	if p == nil || strings.TrimSpace(text) == "" || n.schedule != nil && n.schedule.muted || !policy().enabled {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, attentionNotifyTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	log := n.logger(kind)
	if e.outgoingRL != nil {
		if err := e.outgoingRL.Wait(ctx, p.Name()); err != nil {
			log.Warn("attention notify failed", "reason", "rate_limit_wait", "mention_requested", false)
			return
		}
	}
	if n.workCard != nil && kind != MsgAttentionBlockedQuestion && kind != MsgAttentionBlockedPermission {
		linkCtx, linkCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		link, err := n.workCard(linkCtx)
		linkCancel()
		if err != nil {
			log.Debug("attention work card link unavailable")
		} else if link != "" {
			text += "\n" + link
		}
	}
	// Settings may have changed while waiting for a send slot or a card link.
	cfg := policy()
	if !cfg.enabled {
		return
	}
	notifier, supportsMention := p.(AttentionNotifier)
	userID, userName, recipient := "", "", "disabled"
	if cfg.mention && allowMention {
		if supportsMention {
			userID, userName, recipient = n.recipient()
		} else {
			recipient = "unsupported"
		}
	}
	log = log.With("recipient", recipient, "mention_requested", userID != "")
	var err error
	if userID != "" {
		err = notifier.NotifyAttention(ctx, n.replyCtx, userID, userName, text)
	} else {
		err = p.Send(ctx, n.replyCtx, text)
	}
	if err != nil {
		// Platform errors can include raw identifiers, URLs and message text.
		reason := "send_failed"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			reason = "timeout"
		case errors.Is(err, context.Canceled):
			reason = "canceled"
		}
		log.Warn("attention notify failed", "reason", reason, "error_type", fmt.Sprintf("%T", err))
		return
	}
	log.Info("attention notify sent")
}

// attentionBlockedPermissionText renders the alert body for a permission
// request, naming the tool the agent wants to use.
func (e *Engine) attentionBlockedPermissionText(toolName string) string {
	if toolName == "" {
		toolName = "?"
	}
	return fmt.Sprintf(e.i18n.T(MsgAttentionBlockedPermission), toolName)
}
