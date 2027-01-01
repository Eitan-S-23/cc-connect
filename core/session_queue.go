package core

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Native queues need a verifiable route, including after the platform restarts.
// Other adapters keep their in-turn FIFO and never serialize opaque reply handles.
type queuePlatform interface {
	Platform
	CardFormSender
	QueueReplyContext(key, actor, message string) (any, error)
}

func supportsSessionQueue(p Platform, msg *Message) bool {
	a, ok := p.(queuePlatform)
	return ok && a.SupportsCardForms() && msg.UserID != "" && msg.MessageID != "" && !msg.FromHeartbeat && msg.schedule == nil && msg.relayTurn == nil && msg.relaySetup == nil && msg.relayFollowup == nil
}

type queueScope struct {
	Platform, Session, Key, Conversation, Actor string
}

type queueItem struct {
	queueScope
	ID, Revision, Message         string
	ReplyMessage                  string `json:"reply_message,omitempty"`
	UserName, Channel, ChannelKey string
	Prompt, WorkDir, Agent        string
	Images                        []ImageAttachment
	Files                         []FileAttachment
	Voice                         bool
	CreatedMS                     int64
	Total, Done, Failed           int
	Interval                      time.Duration
	Due, EditingUntil             time.Time
	Paused, Continue, Uncertain   bool
	PauseOn                       string                   `json:"pause_on,omitempty"`
	Notifications                 queueNotificationPolicy  `json:"notifications,omitempty"`
	EncryptedHold                 bool                     `json:"encrypted_hold,omitempty"`
	ContextHold                   bool                     `json:"context_hold,omitempty"`
	RetryFailures                 []RetryHistoryCheckpoint `json:"retry_failures,omitempty"`
	Claim                         string                   // run or steer; written before dispatch, never automatically replayed
}

func queueToken() string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (v queueItem) ready(now time.Time) bool {
	return !v.Paused && !v.Uncertain && v.Claim == "" && v.EditingUntil.IsZero() && !v.Due.After(now) && v.Done < v.Total
}

type sessionQueue struct {
	mu     sync.Mutex
	items  []queueItem
	drafts map[string]queueCreationDraft
	path   string
	once   sync.Once
	wake   chan struct{}
}

// Only immutable copies of the slice escape mu. Edits never mutate attachment data.
func (q *sessionQueue) storeLocked(items []queueItem) error {
	return q.storeStateLocked(items, q.drafts)
}

func (q *sessionQueue) storeStateLocked(items []queueItem, drafts map[string]queueCreationDraft) error {
	if q.path != "" {
		raw, err := json.Marshal(queueDiskState{Version: 1, Items: items, Drafts: drafts})
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(q.path), 0700); err != nil {
			return err
		}
		if err = AtomicWriteFile(q.path, raw, 0600); err != nil {
			return err
		}
	}
	q.items = items
	q.drafts = drafts
	if q.wake != nil {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (e *Engine) loadSessionQueue() error {
	if e.dataDir == "" {
		return nil
	}
	q := &e.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	q.path = filepath.Join(e.dataDir, "queues", fmt.Sprintf("%x.json", sha256.Sum256([]byte(e.name))))
	raw, err := os.ReadFile(q.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state queueDiskState
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		err = json.Unmarshal(raw, &state.Items)
	} else {
		err = json.Unmarshal(raw, &state)
		if err == nil && state.Version != 1 {
			err = errors.New("unsupported saved queue version")
		}
	}
	if err != nil {
		return err
	}
	items := state.Items
	if len(state.Drafts) > 256 {
		return errors.New("invalid saved queue draft count")
	}
	for id, draft := range state.Drafts {
		v := draft.Item
		if id == "" || id != v.ID || v.Revision == "" || v.Actor == "" || v.Session == "" || v.Conversation == "" || draft.Expires.IsZero() || !v.validPolicy() {
			return errors.New("invalid saved queue draft")
		}
	}
	seen := make(map[string]bool)
	rewrite := false
	for i := range items {
		v := &items[i]
		if v.ID == "" || seen[v.ID] || v.Actor == "" || v.Session == "" || v.Conversation == "" || v.Total < 1 || v.Total > 999 || v.Done < 0 || v.Done >= v.Total || !v.validPolicy() {
			return errors.New("invalid saved queue record")
		}
		seen[v.ID] = true
		if v.Claim != "" || !v.EditingUntil.IsZero() {
			v.Uncertain = v.Uncertain || v.Claim != ""
			v.Paused, v.Claim, v.EditingUntil, v.Revision = true, "", time.Time{}, queueToken()
			rewrite = true
		}
	}
	if rewrite {
		return q.storeStateLocked(items, state.Drafts)
	}
	q.items = items
	q.drafts = state.Drafts
	return nil
}

func (q *sessionQueue) view(s queueScope) []queueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	return queueView(q.items, s)
}

func queueView(items []queueItem, s queueScope) []queueItem {
	var result []queueItem
	for _, v := range items {
		if v.queueScope == s {
			result = append(result, v)
		}
	}
	return result
}

func (q *sessionQueue) hasReady(key, conversation string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	for _, v := range q.items {
		if (v.Key == key || v.Session == key) && v.Conversation == conversation && v.ready(now) {
			return true
		}
	}
	return false
}

func (q *sessionQueue) add(v queueItem, limit int) (int, MsgKey) {
	q.mu.Lock()
	defer q.mu.Unlock()
	depth, position := 0, 1
	for _, other := range q.items {
		if other.Key != v.Key || other.Conversation != v.Conversation {
			continue
		}
		if v.Message == other.Message && v.Platform == other.Platform {
			return 0, qStale
		}
		if v.CreatedMS > 0 && v.CreatedMS < other.CreatedMS {
			return 0, qStale
		}
		depth++
		if other.Actor == v.Actor {
			position++
		}
	}
	if depth >= limit {
		return 0, MsgQueueFull
	}
	if err := q.storeLocked(append(slices.Clone(q.items), v)); err != nil {
		slog.Error("persist queue admission", "error", err)
		return 0, qWriteError
	}
	return position, ""
}

func (e *Engine) enqueueSessionMessage(p Platform, msg *Message, session *Session, agent Agent, key string) {
	v := queueItem{
		queueScope: queueScope{p.Name(), msg.SessionKey, key, session.ID, msg.UserID},
		ID:         queueToken(), Revision: queueToken(), Message: msg.MessageID,
		UserName: msg.UserName, Channel: msg.ChannelID, ChannelKey: msg.ChannelKey,
		Prompt: msg.Content, WorkDir: e.commandWorkDir(agent, msg), Agent: agent.Name(),
		Images: msg.Images, Files: msg.Files, Voice: msg.FromVoice, CreatedMS: msg.UserMessageTimeMs, Total: 1,
	}
	if session.encryptedHistoryBlocked() {
		v.Paused, v.EncryptedHold = true, true
	}
	if session.contextHistoryBlocked() {
		v.Paused, v.ContextHold = true, true
	}
	pos, reason := e.queue.add(v, e.maxQueuedMessages)
	if reason != "" {
		reply := e.i18n.T(reason)
		if reason == MsgQueueFull {
			reply = e.i18n.Tf(reason, e.maxQueuedMessages)
		}
		e.reply(p, msg.ReplyCtx, reply)
		return
	}
	session.TouchUserActivity()
	runMessageAccepted(msg)
	e.replyWithCard(p, msg.ReplyCtx, e.queueAdmission(v, pos))
	if v.ContextHold {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgContextPaused))
	}
}

func (e *Engine) recallQueueItem(platform, message string) {
	q := &e.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, v := range q.items {
		if v.Message == message && v.Platform == platform {
			if err := q.storeLocked(slices.Delete(slices.Clone(q.items), i, i+1)); err != nil {
				q.items[i].Paused = true
				slog.Error("save queue recall", "error", err)
			}
			return
		}
	}
}

func (e *Engine) pauseQueueForStop(session, actor string) {
	_, sm := e.sessionContextForKey(session)
	conversation := sm.ActiveSessionID(session)
	key := e.interactiveKeyForSessionKey(session)
	q := &e.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	var next []queueItem
	for i, v := range q.items {
		if v.Session != session || v.Actor != actor || v.Key != key || v.Conversation != conversation {
			continue
		}
		if next == nil {
			next = slices.Clone(q.items)
		}
		next[i].Paused = true
		next[i].EncryptedHold = false
		next[i].ContextHold = false
		next[i].Revision = queueToken()
		next[i].EditingUntil = time.Time{}
	}
	if next != nil {
		before := q.items
		if err := q.storeLocked(next); err != nil {
			q.items = next
			slog.Error("save queue pause", "error", err)
		} else {
			e.notifyQueueTransitions(before, next)
		}
	}
}

// A process exit, shutdown, synthetic terminal or ambiguous send is not success.
type sessionQueueReceipt struct {
	id            string
	scope         queueScope
	result        atomic.Int32
	retryFailures []RetryHistoryCheckpoint
	original      bool
}

const (
	queueSucceeded int32 = 1
	queueFailed    int32 = 2
	queueNotSent   int32 = 3
)

// A stop, recall or conversation switch may win while the agent is starting.
func (e *Engine) queueDispatchAllowed(msg *Message, session *Session, sm *SessionManager, gen uint64) bool {
	receipt := msg.queueReceipt
	if receipt == nil {
		return true
	}
	if !session.historyBlocked() && session.ownsTurn(gen) && sm.ActiveSessionID(msg.SessionKey) == session.ID && e.ctx.Err() == nil {
		q := &e.queue
		q.mu.Lock()
		defer q.mu.Unlock()
		if i := queueIndex(q.items, receipt.id); i >= 0 {
			v := q.items[i]
			if v.Claim == "run" && !v.Paused && v.Conversation == session.ID && v.Session == msg.SessionKey {
				return true
			}
		}
	}
	receipt.result.Store(queueNotSent)
	return false
}

func (st *interactiveState) recordQueueResult(success bool, failures ...error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stopped || st.attentionStopRequested {
		return
	}
	st.finishRetryHistoryLocked(success, failures...)
	if st.queueReceipt == nil {
		return
	}
	result := queueFailed
	if success {
		result = queueSucceeded
	}
	st.queueReceipt.result.Store(result)
}

func (e *Engine) startQueueWorker() {
	q := &e.queue
	q.once.Do(func() {
		wake := make(chan struct{}, 1)
		q.mu.Lock()
		q.wake = wake
		q.mu.Unlock()
		go func() {
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-e.ctx.Done():
					return
				case <-timer.C:
				case <-wake:
				}
				pending := q.candidates(time.Now())
				for _, v := range pending {
					if e.ctx.Err() != nil {
						return
					}
					e.tryQueueTurn(v)
				}
				// No polling while the queue is empty. External locks and platform
				// availability can change without an enqueue notification.
				q.mu.Lock()
				n := len(q.items)
				q.mu.Unlock()
				if n > 0 {
					timer.Reset(time.Second)
				} else {
					timer.Stop()
				}
			}
		}()
	})
}

func (q *sessionQueue) candidates(now time.Time) []queueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	seen := make(map[string]bool)
	var out []queueItem
	for _, v := range q.items {
		slot := v.Key + "\x00" + v.Conversation
		if v.ready(now) && !seen[slot] {
			seen[slot] = true
			out = append(out, v)
		}
	}
	return out
}

func (q *sessionQueue) claim(v queueItem, kind string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, t := range q.items {
		if t.Key != v.Key || t.Conversation != v.Conversation {
			continue
		}
		if kind == "run" && t.Claim == "run" {
			return false, nil
		}
		if t.ID != v.ID {
			if kind == "run" && t.ready(time.Now()) {
				return false, nil
			}
			continue
		}
		if t.Revision != v.Revision || t.Claim != "" || t.Uncertain || !t.EditingUntil.IsZero() || kind == "run" && !t.ready(time.Now()) {
			return false, nil
		}
		next := slices.Clone(q.items)
		next[i].Claim = kind
		next[i].Revision = queueToken()
		return true, q.storeLocked(next)
	}
	return false, nil
}

func (v queueItem) message(rc any) *Message {
	return &Message{
		SessionKey: v.Session, Platform: v.Platform, MessageID: v.Message,
		UserID: v.Actor, UserName: v.UserName, ChannelID: v.Channel, ChannelKey: v.ChannelKey,
		Content: v.Prompt, Images: v.Images, Files: v.Files, FromVoice: v.Voice,
		ReplyCtx: rc, UserMessageTimeMs: v.CreatedMS, queueReceipt: &sessionQueueReceipt{id: v.ID, scope: v.queueScope, retryFailures: slices.Clone(v.RetryFailures), original: v.Done == 0},
	}
}

func (q *sessionQueue) pauseBlocked(v queueItem) {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := queueIndex(q.items, v.ID)
	if i < 0 || q.items[i].Revision != v.Revision {
		return
	}
	next := slices.Clone(q.items)
	next[i].Paused, next[i].Revision = true, queueToken()
	if err := q.storeLocked(next); err != nil {
		q.items = next
		slog.Error("save unavailable queue item", "error", err)
	}
}

func (e *Engine) tryQueueTurn(v queueItem) {
	p, ok := e.lookupReadyPlatform(v.Platform).(queuePlatform)
	if !ok || e.interactiveKeyForSessionKey(v.Session) != v.Key {
		return
	}
	agent, sm := e.sessionContextForKey(v.Session)
	if sm.ActiveSessionID(v.Session) != v.Conversation {
		return
	}
	session := sm.FindByID(v.Conversation)
	if session == nil || session.Busy() || session.historyBlocked() {
		return
	}
	replyMessage := v.Message
	if v.ReplyMessage != "" {
		replyMessage = v.ReplyMessage
	}
	rc, err := p.QueueReplyContext(v.Session, v.Actor, replyMessage)
	msg := v.message(rc)
	if err != nil || agent.Name() != v.Agent || e.matchBannedWord(v.Prompt) != "" || e.commandWorkDir(agent, msg) != v.WorkDir {
		e.queue.pauseBlocked(v)
		return
	}
	gen, ok := session.TryLock()
	if !ok {
		return
	}
	if sm.ActiveSessionID(v.Session) != v.Conversation || e.ctx.Err() != nil {
		session.Unlock(gen)
		return
	}
	claimed, err := e.queue.claim(v, "run")
	if !claimed || err != nil {
		session.Unlock(gen)
		if err != nil {
			slog.Error("claim queue turn", "error", err)
		}
		return
	}
	workspace := workspaceFromInteractiveKey(v.Key, v.Session)
	e.ensureInteractiveStateForQueueing(v.Key, p, rc)
	go func() {
		e.processInteractiveMessageWith(p, msg, session, agent, sm, v.Key, workspace, v.Session, gen)
		result := msg.queueReceipt.result.Load()
		finished, err := e.queue.finishTurn(v.ID, result, msg.queueReceipt)
		if err != nil {
			slog.Error("save queue result", "error", err)
			e.send(p, rc, e.i18n.T(qWriteError))
		} else {
			e.notifyQueueFinished(p, rc, finished, result)
		}
	}()
}

func (q *sessionQueue) finish(id string, result int32, receipts ...*sessionQueueReceipt) error {
	_, err := q.finishTurn(id, result, receipts...)
	return err
}

type queueTurnFinished struct {
	Item      queueItem
	Found     bool
	Paused    bool
	Completed bool
}

func (q *sessionQueue) finishTurn(id string, result int32, receipts ...*sessionQueueReceipt) (queueTurnFinished, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, v := range q.items {
		if v.ID != id || v.Claim == "" {
			continue
		}
		next := slices.Clone(q.items)
		finished := queueTurnFinished{Found: true}
		wasPaused := v.Paused
		switch {
		case result == queueNotSent:
			v.Paused = true
		case result == 0:
			v.Uncertain, v.Paused = true, true
		case v.Claim == "steer":
			if result == queueSucceeded {
				finished.Item, finished.Completed = v, true
				return finished, q.storeLocked(slices.Delete(next, i, i+1))
			}
		default:
			v.Done++
			if result == queueFailed {
				v.Failed++
			}
			if v.Done >= v.Total {
				finished.Item, finished.Completed = v, true
				return finished, q.storeLocked(slices.Delete(next, i, i+1))
			}
			if result == queueFailed && v.pauseCondition() == queuePauseError || result == queueSucceeded && v.pauseCondition() == queuePauseSuccess {
				v.Paused = true
			}
			v.Due = time.Time{}
			if v.Interval > 0 {
				v.Due = time.Now().Add(v.Interval)
			}
		}
		v.Claim = ""
		if len(receipts) > 0 && receipts[0] != nil {
			v.RetryFailures = slices.Clone(receipts[0].retryFailures)
		}
		v.Revision = queueToken()
		next[i] = v
		finished.Item, finished.Paused = v, v.Paused && !wasPaused
		return finished, q.storeLocked(next)
	}
	return queueTurnFinished{}, nil
}
