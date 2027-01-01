package core

import (
	"strings"
	"time"
)

var queueNoticeChoices = []struct {
	event queueNoticeEvent
	value string
	label MsgKey
}{
	{queueNoticeAdmitted, "admitted", qNoticeAdmitted},
	{queueNoticeStarted, "started", qNoticeStarted},
	{queueNoticeSucceeded, "succeeded", qNoticeSucceeded},
	{queueNoticeFailed, "failed", qNoticeFailed},
	{queueNoticePaused, "paused", qNoticePaused},
	{queueNoticeCompleted, "completed", qNoticeCompleted},
}

func (e *Engine) queueNotificationFields(v queueItem) []CardFormField {
	var events []CardSelectOption
	for _, choice := range queueNoticeChoices {
		events = append(events, CardSelectOption{Text: e.i18n.T(choice.label), Value: choice.value})
	}
	modes := []CardSelectOption{
		{Text: e.i18n.T(qNotifyInherit), Value: "inherit"},
		{Text: e.i18n.T(qNotifyOff), Value: queueNoticeOff},
		{Text: e.i18n.T(qNotifyCustom), Value: queueNoticeCustom},
	}
	mode := func(selection queueNoticeSelection) string {
		if selection.Mode == "" {
			return "inherit"
		}
		return selection.Mode
	}
	values := func(selection queueNoticeSelection) string {
		var selected []string
		for _, choice := range queueNoticeChoices {
			if selection.Events&choice.event != 0 {
				selected = append(selected, choice.value)
			}
		}
		return strings.Join(selected, ",")
	}
	return []CardFormField{
		{Name: "notify_mode", Label: e.i18n.T(qNotifyMessage), Required: true, DefaultValue: mode(v.Notifications.Message), Options: modes},
		{Name: "notify_events", Label: e.i18n.T(qNotifyMessageEvents), DefaultValue: values(v.Notifications.Message), Multi: true, Options: events},
		{Name: "mention_mode", Label: e.i18n.T(qNotifyMention), Required: true, DefaultValue: mode(v.Notifications.Mention), Options: modes},
		{Name: "mention_events", Label: e.i18n.T(qNotifyMentionEvents), DefaultValue: values(v.Notifications.Mention), Multi: true, Options: events},
	}
}

func (e *Engine) queueNotificationCard(v queueItem) *Card {
	return NewCard().Title(e.i18n.T(qNotify), "blue").Note(e.i18n.T(qNotifyHint)).Form(CardForm{
		ID: v.Revision, Fields: e.queueNotificationFields(v), StackButtons: true,
		Submit: PrimaryBtn(e.i18n.T(qSave), queueActionValue("notify-save "+v.ref())),
		Cancel: DefaultBtn(e.i18n.T(qBack), queueActionValue("show "+v.ID)),
	}).Build()
}

func (q *sessionQueue) notificationItem(id string, scope queueScope) (queueItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := queueIndex(q.items, id)
	if i < 0 || q.items[i].queueScope != scope {
		return queueItem{}, false
	}
	return q.items[i], true
}

func inheritedQueueTerminal(cfg AttentionNotifyCfg, kind MsgKey, silent bool, started time.Time) bool {
	if !cfg.Enabled {
		return false
	}
	if kind == MsgAttentionTurnComplete {
		return cfg.OnTurnComplete && !silent && (cfg.MinDuration <= 0 || time.Since(started) >= cfg.MinDuration)
	}
	if isInterruptedAttentionFailure(kind) {
		return cfg.OnInterrupted
	}
	return cfg.OnError
}

func (n *attentionTurn) finishQueueAttention(success, silent bool) {
	e := n.engine
	result := n.queue.result.Load()
	event, kind := queueNoticeEvent(0), n.failure
	switch result {
	case queueSucceeded:
		event = queueNoticeSucceeded
		if success {
			kind = MsgAttentionTurnComplete
		}
	case queueFailed:
		event = queueNoticeFailed
		if success {
			kind = MsgAttentionTurnFailed
		}
	default:
		if success {
			return // An empty or synthetic completion is not a success notice.
		}
	}
	v, ok := e.queue.notificationItem(n.queue.id, n.queue.scope)
	if !ok {
		return
	}
	text := e.i18n.T(kind)
	if v.Notifications.Message.Mode == queueNoticeCustom && event == queueNoticeSucceeded {
		text = e.i18n.Tf(qNoticeRunSucceeded, v.Done+1, v.Total)
	} else if v.Notifications.Message.Mode == queueNoticeCustom && event == queueNoticeFailed {
		text = e.i18n.Tf(qNoticeRunFailed, v.Done+1, v.Total)
	} else if kind == MsgAttentionTurnComplete {
		if content := strings.TrimSpace(e.effectiveAttentionNotify().Content); content != "" {
			text = content
		}
	}
	n.sendWithPolicy(kind, text, true, func() attentionDeliveryPolicy {
		current, found := e.queue.notificationItem(n.queue.id, n.queue.scope)
		if !found || current.Actor != n.userID || current.Platform != n.platform.Name() {
			return attentionDeliveryPolicy{}
		}
		cfg := e.effectiveAttentionNotify()
		return attentionDeliveryPolicy{
			enabled: current.Notifications.Message.enabled(event, inheritedQueueTerminal(cfg, kind, silent, n.startedAt)),
			mention: current.Notifications.Mention.enabled(event, cfg.MentionUser),
		}
	})
}

func (e *Engine) queueNoticeScopeActive(v queueItem) bool {
	_, sm := e.sessionContextForKey(v.Session)
	return sm.ActiveSessionID(v.Session) == v.Conversation && e.interactiveKeyForSessionKey(v.Session) == v.Key
}

func (e *Engine) sendQueueLifecycle(p Platform, rc any, v queueItem, event queueNoticeEvent, text string, inherited bool) {
	if p == nil || p.Name() != v.Platform || v.Actor == "" {
		return
	}
	n := attentionTurn{engine: e, platform: p, replyCtx: rc, userID: v.Actor, userName: v.UserName,
		queue: &sessionQueueReceipt{id: v.ID, scope: v.queueScope}}
	n.sendWithPolicy(queueNoticeKind(event), text, true, func() attentionDeliveryPolicy {
		if !e.queueNoticeScopeActive(v) {
			return attentionDeliveryPolicy{}
		}
		current, found := e.queue.notificationItem(v.ID, v.queueScope)
		if !found && event != queueNoticeCompleted {
			return attentionDeliveryPolicy{}
		}
		if found {
			v.Notifications = current.Notifications
			if event == queueNoticeStarted && (current.Claim != "run" || current.Paused) || event == queueNoticePaused && !current.Paused {
				return attentionDeliveryPolicy{}
			}
		}
		cfg := e.effectiveAttentionNotify()
		mention := cfg.MentionUser
		if inherited {
			mention = false // The legacy unknown-outcome notice was plain text.
		}
		return attentionDeliveryPolicy{
			enabled: v.Notifications.Message.enabled(event, inherited),
			mention: v.Notifications.Mention.enabled(event, mention),
		}
	})
}

func queueNoticeKind(event queueNoticeEvent) MsgKey {
	for _, choice := range queueNoticeChoices {
		if event == choice.event {
			return choice.label
		}
	}
	return qNotify
}

func (e *Engine) notifyQueueRunStarted(receipt *sessionQueueReceipt, p Platform, rc any) {
	v, ok := e.queue.notificationItem(receipt.id, receipt.scope)
	if ok {
		e.sendQueueLifecycle(p, rc, v, queueNoticeStarted, e.i18n.Tf(qNoticeRunStarted, v.Done+1, v.Total), false)
	}
}

func (e *Engine) notifyQueueFinished(p Platform, rc any, finished queueTurnFinished, result int32) {
	if !finished.Found || e.ctx.Err() != nil {
		return
	}
	v := finished.Item
	if result == 0 {
		e.sendQueueLifecycle(p, rc, v, queueNoticePaused, e.i18n.T(qUnknown), true)
	} else if !finished.Completed && v.Paused {
		e.sendQueueLifecycle(p, rc, v, queueNoticePaused, e.i18n.Tf(qNoticeTaskPaused, v.Done, v.Total), false)
	}
	if finished.Completed {
		e.sendQueueLifecycle(p, rc, v, queueNoticeCompleted, e.i18n.Tf(qNoticeTaskCompleted, v.Done, v.Total, v.Failed), false)
	}
}

// Command feedback is immediate; optional proactive notices use reconstructed,
// detached routes and never become native-form responses or agent input.
func (e *Engine) notifyQueueTransitions(before, after []queueItem) {
	var paused []queueItem
	for _, v := range after {
		if v.Claim == "run" {
			continue // The running turn publishes its pause after settlement.
		}
		i := queueIndex(before, v.ID)
		if i >= 0 && v.Paused && !before[i].Paused && v.Notifications.Message.enabled(queueNoticePaused, false) {
			paused = append(paused, v)
		}
	}
	if len(paused) == 0 {
		return
	}
	go func() {
		for _, v := range paused {
			p, ok := e.lookupReadyPlatform(v.Platform).(queuePlatform)
			if !ok || e.ctx.Err() != nil {
				continue
			}
			message := v.ReplyMessage
			if message == "" {
				message = v.Message
			}
			rc, err := p.QueueReplyContext(v.Session, v.Actor, message)
			if err == nil {
				e.sendQueueLifecycle(p, rc, v, queueNoticePaused, e.i18n.Tf(qNoticeTaskPaused, v.Done, v.Total), false)
			}
		}
	}()
}
