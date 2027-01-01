package core

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type queueCreationDraft struct {
	Item     queueItem
	Expires  time.Time
	Admitted bool
}

type queueDiskState struct {
	Version int
	Items   []queueItem
	Drafts  map[string]queueCreationDraft `json:"drafts,omitempty"`
}

// Creation receipts share the queue transaction and outlive finished items.
func (q *sessionQueue) newCreation(v queueItem) MsgKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	drafts := maps.Clone(q.drafts)
	if drafts == nil {
		drafts = make(map[string]queueCreationDraft)
	}
	now := time.Now()
	for id, draft := range drafts {
		if !now.Before(draft.Expires) {
			delete(drafts, id)
		}
	}
	if len(drafts) >= 256 {
		return qDraftLimit
	}
	drafts[v.ID] = queueCreationDraft{Item: v, Expires: now.Add(30 * time.Minute)}
	if err := q.storeStateLocked(q.items, drafts); err != nil {
		slog.Error("save queue creation draft", "error", err)
		return qWriteError
	}
	return ""
}

func (q *sessionQueue) creation(s queueScope, id, revision string) (queueCreationDraft, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	d, ok := q.drafts[id]
	return d, ok && d.Item.queueScope == s && d.Item.Revision == revision && time.Now().Before(d.Expires)
}

func (q *sessionQueue) cancelCreation(d queueCreationDraft) MsgKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	current, ok := q.drafts[d.Item.ID]
	if !ok || current.Item.queueScope != d.Item.queueScope || current.Item.Revision != d.Item.Revision || current.Admitted {
		return qStale
	}
	drafts := maps.Clone(q.drafts)
	delete(drafts, d.Item.ID)
	if err := q.storeStateLocked(q.items, drafts); err != nil {
		slog.Error("cancel queue creation draft", "error", err)
		return qWriteError
	}
	return ""
}

func (q *sessionQueue) admitCreation(d queueCreationDraft, v queueItem, limit int) MsgKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	current, ok := q.drafts[v.ID]
	if !ok || current.Item.queueScope != v.queueScope || current.Item.Revision != d.Item.Revision || !time.Now().Before(current.Expires) {
		return qStale
	}
	if current.Admitted {
		return qAlreadyAdded
	}
	depth := 0
	for _, item := range q.items {
		if item.Key == v.Key && item.Conversation == v.Conversation {
			depth++
		}
	}
	if depth >= limit {
		return MsgQueueFull
	}
	drafts := maps.Clone(q.drafts)
	current.Admitted = true
	drafts[v.ID] = current
	if err := q.storeStateLocked(append(slices.Clone(q.items), v), drafts); err != nil {
		slog.Error("admit queue creation draft", "error", err)
		return qWriteError
	}
	return ""
}

func (e *Engine) queueCreationAction(p Platform, msg *Message, args []string) (*Card, MsgKey) {
	agent, sm := e.sessionContextForKey(msg.SessionKey)
	key := e.interactiveKeyForSessionKey(msg.SessionKey)
	conversation := sm.ActiveSessionID(msg.SessionKey)
	if args[0] == "add" && conversation == "" {
		conversation = sm.GetOrCreateActive(msg.SessionKey).ID
	}
	scope := queueScope{p.Name(), msg.SessionKey, key, conversation, msg.UserID}
	if args[0] == "add" {
		if len(args) != 1 || msg.MessageID == "" || conversation == "" {
			return nil, qStale
		}
		v := queueItem{queueScope: scope, ID: queueToken(), Revision: queueToken(), ReplyMessage: msg.MessageID,
			UserName: msg.UserName, Channel: msg.ChannelID, ChannelKey: msg.ChannelKey,
			WorkDir: e.commandWorkDir(agent, msg), Agent: agent.Name(), Total: 1}
		v.Message = "queue-" + v.ID
		if reason := e.queue.newCreation(v); reason != "" {
			return nil, reason
		}
		return e.queueCreationCard(v), ""
	}
	if len(args) != 3 || msg.Form == nil {
		return nil, qStale
	}
	d, ok := e.queue.creation(scope, args[1], args[2])
	if !ok || msg.Form.ID != d.Item.Revision {
		return nil, qStale
	}
	if args[0] == "cancel-create" {
		if reason := e.queue.cancelCreation(d); reason != "" {
			return nil, reason
		}
		return e.queueCard(e.queue.view(scope), "", "", ""), ""
	}
	if d.Admitted {
		return e.queueCard(e.queue.view(scope), d.Item.ID, "", qAlreadyAdded), ""
	}
	if d.Item.Agent != agent.Name() || d.Item.WorkDir != e.commandWorkDir(agent, msg) {
		return nil, qStale
	}
	v := d.Item
	text, exists := msg.Form.Values["prompt"]
	if !exists || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 1000 {
		return nil, MsgNativeFormInvalid
	}
	v.Prompt = strings.TrimSpace(text)
	if v.Prompt == "" || hasRelayInvitation(&Message{Content: v.Prompt}) {
		return nil, MsgNativeFormInvalid
	}
	if e.matchBannedWord(v.Prompt) != "" {
		return nil, MsgBannedWordBlocked
	}
	if !applyQueueSettings(&v, "times", msg.Form.Values, time.Now()) {
		return nil, qInvalid
	}
	if !applyQueueSettings(&v, "schedule", msg.Form.Values, time.Now()) {
		return nil, qInvalidTime
	}
	if !applyQueueNotifications(&v, msg.Form.Values, false) {
		return nil, MsgNativeFormInvalid
	}
	if msg.Form.Values["state"] != "ready" && msg.Form.Values["state"] != "paused" {
		return nil, MsgNativeFormInvalid
	}
	v.Paused = msg.Form.Values["state"] == "paused"
	if e.encryptedQueueScopeBlocked(scope) {
		v.Paused, v.EncryptedHold = true, true
	}
	if e.contextQueueScopeBlocked(scope) {
		v.Paused, v.ContextHold = true, true
	}
	v.CreatedMS = time.Now().UnixMilli()
	if _, err := p.(queuePlatform).QueueReplyContext(v.Session, v.Actor, v.ReplyMessage); err != nil {
		return nil, qUnavailable
	}
	if sm.ActiveSessionID(msg.SessionKey) != conversation {
		return nil, qStale
	}
	reason := e.queue.admitCreation(d, v, e.maxQueuedMessages)
	if reason != "" && reason != qAlreadyAdded {
		return nil, reason
	}
	if reason == "" {
		if session := sm.FindByID(conversation); session != nil {
			session.TouchUserActivity()
		}
		rc := msg.ReplyCtx
		if detacher, ok := p.(CardFormReplyDetacher); ok {
			rc = detacher.DetachCardFormReply(rc)
		}
		if v.Notifications.Message.enabled(queueNoticeAdmitted, false) {
			go e.sendQueueLifecycle(p, rc, v, queueNoticeAdmitted, e.i18n.Tf(qNoticeTaskAdmitted, v.Total), false)
		}
		reason = qCreated
	}
	return e.queueCard(e.queue.view(scope), v.ID, "", reason), ""
}

func (e *Engine) queueCreationCard(v queueItem) *Card {
	t := e.i18n.T
	fields := []CardFormField{
		{Name: "prompt", Label: t(qPrompt), Required: true, Multiline: true, MaxLength: 1000},
		{Name: "count", Label: e.i18n.Tf(qCountHint, 0), DefaultValue: "1", Required: true, MaxLength: 3},
		{Name: "interval", Label: t(qIntervalHint), DefaultValue: "0", MaxLength: 24},
		e.queuePauseField(v),
		{Name: "delay", Label: t(qDelay), DefaultValue: "idle", Options: []CardSelectOption{{Text: t(qIdle), Value: "idle"}, {Text: "10 min", Value: "10m"}, {Text: "30 min", Value: "30m"}, {Text: "1 h", Value: "1h"}, {Text: "2 h", Value: "2h"}}},
		{Name: "at", Label: t(qPickTime), DateTime: true},
		{Name: "state", Label: t(qCreateState), DefaultValue: "ready", Required: true, Options: []CardSelectOption{{Text: t(qWaiting), Value: "ready"}, {Text: t(qPaused), Value: "paused"}}},
	}
	fields = append(fields, e.queueNotificationFields(v)...)
	return NewCard().Title(t(qAdd), "blue").Note(t(qCreateHint)).Note(t(qPauseHint)).Note(t(qNotifyHint)).Form(CardForm{
		ID: v.Revision, StackButtons: true, Fields: fields,
		Submit: PrimaryBtn(t(qCreate), queueActionValue("create "+v.ref())),
		Cancel: DefaultBtn(t(qBack), queueActionValue("cancel-create "+v.ref())),
	}).Build()
}
