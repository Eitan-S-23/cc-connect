package core

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var queueZone = time.FixedZone("UTC+8", 8*60*60)

func queueStamp(view []queueItem) string {
	h := sha256.New()
	for _, v := range view {
		if _, err := fmt.Fprintf(h, "%s:%s;", v.ID, v.Revision); err != nil {
			panic(err)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:10])
}

// A callback always refers to an immutable job, never a reusable row number.
// A reorder replaces only the owner's slots in a shared conversation.
func (q *sessionQueue) change(s queueScope, before []queueItem, after []queueItem) MsgKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	if queueStamp(queueView(q.items, s)) != queueStamp(before) {
		return qStale
	}
	keep := make(map[string]bool, len(after))
	for _, v := range after {
		keep[v.ID] = true
	}
	next := make([]queueItem, 0, len(q.items))
	n := 0
	for _, v := range q.items {
		if v.queueScope != s {
			next = append(next, v)
			continue
		}
		if keep[v.ID] {
			next = append(next, after[n])
			n++
		}
	}
	if n != len(after) {
		return qStale
	}
	if err := q.storeLocked(next); err != nil {
		slog.Error("save queue action", "error", err)
		return qWriteError
	}
	return ""
}

func (e *Engine) cmdQueue(p Platform, msg *Message, args []string) {
	if isRetryCleanupSettings(args) {
		agent, sm, key, err := e.commandContext(p, msg)
		if err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
			return
		}
		settings := args[1:]
		if args[0] == "settings" && len(settings) > 0 {
			settings = []string{"invalid"}
		}
		if len(settings) > 0 && (settings[0] == "pending" || settings[0] == "retry" || settings[0] == "settle" || settings[0] == "forget" || settings[0] == "forget-confirm") {
			e.replyWithCard(p, msg.ReplyCtx, e.retryCleanupMaintenanceCard(p, msg, settings, agent, sm, key))
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.retryCleanupCommandCard(agent, msg.UserID, settings))
		return
	}
	a, ok := p.(queuePlatform)
	if !ok || !a.SupportsCardForms() || msg.UserID == "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(qUnavailable))
		return
	}
	_, sm := e.sessionContextForKey(msg.SessionKey)
	if len(args) > 0 && (args[0] == "add" || args[0] == "create" || args[0] == "cancel-create") {
		card, reason := e.queueCreationAction(p, msg, args)
		if reason != "" {
			reply := e.i18n.T(reason)
			if reason == MsgQueueFull {
				reply = e.i18n.Tf(reason, e.maxQueuedMessages)
			}
			e.reply(p, msg.ReplyCtx, reply)
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, card)
		return
	}
	s := queueScope{p.Name(), msg.SessionKey, e.interactiveKeyForSessionKey(msg.SessionKey), sm.ActiveSessionID(msg.SessionKey), msg.UserID}
	items := e.queue.view(s)
	card, reason := e.queueAction(s, items, args, msg.Form)
	if reason != "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(reason))
		return
	}
	if e.encryptedQueueScopeBlocked(s) {
		card.Elements = append(card.Elements, CardNote{Text: e.i18n.T(MsgEncryptedQueuePaused)})
	}
	if e.contextQueueScopeBlocked(s) {
		card.Elements = append(card.Elements, CardNote{Text: e.i18n.T(MsgContextPaused)})
	}
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func queueIndex(items []queueItem, id string) int {
	return slices.IndexFunc(items, func(v queueItem) bool { return v.ID == id })
}

func (e *Engine) queueAction(s queueScope, items []queueItem, args []string, form *CardFormSubmission) (*Card, MsgKey) {
	if len(args) == 0 {
		return e.queueCard(items, "", "", ""), ""
	}
	if form == nil {
		return nil, qStale
	}
	op := args[0]
	if e.contextQueueScopeBlocked(s) && (op == "resume" || op == "resumeall" || op == "retry" || op == "ps" || op == "send") {
		return nil, MsgContextPaused
	}
	if e.encryptedQueueScopeBlocked(s) && (op == "resume" || op == "resumeall" || op == "retry" || op == "ps" || op == "send") {
		return nil, MsgEncryptedQueuePaused
	}
	if op == "search" {
		return e.queueForm(qSearch, queueToken(), "filter", "", []CardFormField{{Name: "keyword", Label: e.i18n.T(qSearch), MaxLength: 120}}), ""
	}
	if op == "filter" {
		return e.queueCard(items, "", strings.TrimSpace(form.Values["keyword"]), ""), ""
	}
	if len(args) < 2 {
		return nil, qStale
	}
	switch op {
	case "clear", "clearok", "holdall", "resumeall":
		if len(items) == 0 || queueStamp(items) != args[1] {
			return nil, qStale
		}
		if op == "clear" {
			return e.queueConfirm(qClearWarn, "clearok "+args[1], ""), ""
		}
		after := slices.Clone(items)[:0]
		for _, v := range items {
			if v.Claim == "steer" {
				return nil, qStale
			}
			if op == "clearok" && v.Claim == "" {
				continue
			}
			if op == "resumeall" && (v.Uncertain || !v.EditingUntil.IsZero()) {
				after = append(after, v)
				continue
			}
			if op == "clearok" {
				v.Total = v.Done + 1
			}
			v.Paused = op != "resumeall"
			v.EncryptedHold = false
			v.ContextHold = false
			v.Revision = queueToken()
			v.EditingUntil = time.Time{}
			after = append(after, v)
		}
		return e.saveQueueView(s, items, after, "", qSaved)
	}
	i := queueIndex(items, args[1])
	if i < 0 {
		return nil, qStale
	}
	v := items[i]
	if op == "show" {
		return e.queueCard(items, v.ID, "", ""), ""
	}
	if len(args) < 3 || v.Revision != args[2] || v.Claim == "steer" {
		return nil, qStale
	}
	if v.Claim != "" && op != "pause" && op != "resume" && op != "delete" && op != "remove" && op != "count" && op != "times" && op != "notify" && op != "notify-save" {
		return nil, qStale
	}
	if v.Uncertain && op != "delete" && op != "remove" && op != "resolve" && op != "retry" && op != "notify" && op != "notify-save" {
		return nil, qUnknown
	}
	tail := strings.Join(args[1:], " ")
	after := slices.Clone(items)
	switch op {
	case "delete":
		return e.queueConfirm(qDeleteWarn, "remove "+tail, v.ID), ""
	case "remove":
		if v.Claim == "run" {
			v.Total = v.Done + 1
			v.Paused = true
			break
		}
		return e.saveQueueView(s, items, slices.Delete(after, i, i+1), "", qRemoved)
	case "resolve":
		return e.queueConfirm(qRetryWarn, "retry "+tail, v.ID), ""
	case "retry":
		v.Uncertain = false
		v.Paused = false
	case "pause", "resume":
		v.Paused = op == "pause"
		v.EncryptedHold = false
		v.ContextHold = false
		v.EditingUntil = time.Time{}
	case "ps", "send":
		return e.queueSteer(v, args)
	case "prompt":
		// 带附件条目可在入队卡片里补充或修改随附文字；留空表示只发送附件。
		if len(v.Images)+len(v.Files) == 0 || !v.EditingUntil.IsZero() {
			return nil, qStale
		}
		text, ok := form.Values["prompt"]
		if !ok || form.ID != v.Revision || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 1000 {
			return nil, MsgNativeFormInvalid
		}
		text = strings.TrimSpace(text)
		if hasRelayInvitation(&Message{Content: text}) {
			return nil, MsgNativeFormInvalid
		}
		if e.matchBannedWord(text) != "" {
			return nil, MsgBannedWordBlocked
		}
		v.Prompt = text
		v.Revision = queueToken()
		after[i] = v
		if reason := e.queue.change(s, items, after); reason != "" {
			return nil, reason
		}
		return e.queueAdmissionForm(v, i+1, false), ""
	case "edit":
		v.EditingUntil = time.Now().Add(15 * time.Minute)
		v.Revision = queueToken()
		after[i] = v
		if reason := e.queue.change(s, items, after); reason != "" {
			return nil, reason
		}
		return e.editQueueCard(v, 0), ""
	case "piece", "save", "saveheld", "discard":
		if !time.Now().Before(v.EditingUntil) {
			return nil, qStale
		}
		if op != "discard" {
			if len(args) != 4 {
				return nil, qStale
			}
			part, err := strconv.Atoi(args[3])
			chunks := queueChunks(v.Prompt)
			if err != nil || part < 0 || part >= len(chunks) || part >= 100 {
				return nil, qStale
			}
			if op == "piece" {
				return e.editQueueCard(v, part), ""
			}
			text, ok := form.Values["prompt"]
			if !ok || form.ID != v.Revision || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 1000 {
				return nil, MsgNativeFormInvalid
			}
			chunks[part] = text
			v.Prompt = strings.Join(chunks, "")
			if strings.TrimSpace(v.Prompt) == "" || hasRelayInvitation(&Message{Content: v.Prompt}) {
				return nil, MsgNativeFormInvalid
			}
			if e.matchBannedWord(v.Prompt) != "" {
				return nil, MsgBannedWordBlocked
			}
			if op == "saveheld" {
				v.Revision = queueToken()
				v.EditingUntil = time.Now().Add(15 * time.Minute)
				after[i] = v
				if reason := e.queue.change(s, items, after); reason != "" {
					return nil, reason
				}
				return e.editQueueCard(v, min(part+1, min(len(queueChunks(v.Prompt))-1, 99))), ""
			}
		}
		v.EditingUntil = time.Time{}
	case "count":
		return e.queueCountCard(v), ""
	case "notify":
		return e.queueNotificationCard(v), ""
	case "notify-save":
		if form.ID != v.Revision {
			return nil, qStale
		}
		if !applyQueueNotifications(&v, form.Values, true) {
			return nil, MsgNativeFormInvalid
		}
	case "time":
		return e.queueTimeCard(v), ""
	case "times", "schedule":
		if form.ID != v.Revision {
			return nil, qStale
		}
		if !applyQueueSettings(&v, op, form.Values, time.Now()) {
			if op == "schedule" && strings.TrimSpace(form.Values["at"]) != "" {
				return nil, qInvalidTime
			}
			return nil, qInvalid
		}
	case "move":
		return e.queueMoveCard(items, i), ""
	case "first", "up", "down", "last", "place":
		if len(args) != 4 || args[3] != queueStamp(items) {
			return nil, qStale
		}
		to := map[string]int{"first": 0, "up": i - 1, "down": i + 1, "last": len(items) - 1}[op]
		if op == "place" {
			if form.ID != v.Revision {
				return nil, qStale
			}
			var ok bool
			to, ok = queuePosition(items, i, form.Values)
			if !ok {
				return nil, qInvalid
			}
		}
		if to < 0 || to >= len(items) {
			return nil, qInvalid
		}
		after = slices.Delete(after, i, i+1)
		after = slices.Insert(after, to, v)
		i = to
	default:
		return nil, qStale
	}
	v.Revision = queueToken()
	after[i] = v
	return e.saveQueueView(s, items, after, v.ID, qSaved)
}

func (e *Engine) saveQueueView(s queueScope, before, after []queueItem, selected string, notice MsgKey) (*Card, MsgKey) {
	if e.contextQueueScopeBlocked(s) {
		for i := range after {
			if !after[i].Paused {
				after[i].Paused, after[i].ContextHold = true, true
			}
		}
	}
	if e.encryptedQueueScopeBlocked(s) {
		for i := range after {
			if !after[i].Paused {
				after[i].Paused, after[i].EncryptedHold = true, true
			}
		}
	}
	if reason := e.queue.change(s, before, after); reason != "" {
		return nil, reason
	}
	e.notifyQueueTransitions(before, after)
	return e.queueCard(after, selected, "", notice), ""
}

func queuePosition(items []queueItem, i int, f map[string]string) (int, bool) {
	if pos := strings.TrimSpace(f["pos"]); pos != "" {
		n, err := strconv.Atoi(pos)
		return n - 1, err == nil && n > 0 && n <= len(items) && f["target"] == ""
	}
	target := queueIndex(items, f["target"])
	if target < 0 || target == i {
		return 0, false
	}
	if target > i {
		target--
	}
	if f["side"] == "after" {
		target++
	} else if f["side"] != "before" {
		return 0, false
	}
	return target, true
}

func applyQueueSettings(v *queueItem, op string, f map[string]string, now time.Time) bool {
	if op == "times" {
		count, err := strconv.Atoi(strings.TrimSpace(f["count"]))
		if err != nil || count < 1 || count > 999 || count <= v.Done {
			return false
		}
		interval := time.Duration(0)
		if raw := strings.TrimSpace(f["interval"]); raw != "" && raw != "0" {
			interval, err = time.ParseDuration(raw)
			if err != nil || interval < time.Second {
				return false
			}
		}
		condition, hasCondition := f["pause_on"]
		if !hasCondition {
			switch f["failure"] {
			case "pause":
				condition = queuePauseError
			case "continue":
				condition = queuePauseNever
			default:
				return false
			}
		}
		if condition != queuePauseError && condition != queuePauseSuccess && condition != queuePauseNever {
			return false
		}
		v.Total, v.Interval, v.PauseOn, v.Continue = count, interval, condition, condition != queuePauseError
		return true
	}
	at := strings.TrimSpace(f["at"])
	if at != "" {
		// Honor the picker's numeric offset. Older cards supply a bare UTC+8 time.
		for _, layout := range []string{
			"2006-01-02 15:04 -0700", "2006-01-02 15:04:05 -0700",
			"2006-01-02 15:04 -07:00", "2006-01-02 15:04:05 -07:00",
			"2006-01-02 15:04", time.DateTime,
		} {
			t, err := time.ParseInLocation(layout, at, queueZone)
			if err != nil {
				continue
			}
			if !t.After(now) {
				return false
			}
			v.Due = t.In(queueZone)
			return true
		}
		return false
	}
	switch f["delay"] {
	case "idle":
		v.Due = time.Time{}
		return true
	case "10m", "30m", "1h", "2h":
		d, _ := time.ParseDuration(f["delay"])
		v.Due = now.Add(d)
		return true
	}
	return false
}

func (e *Engine) queueSteer(v queueItem, args []string) (*Card, MsgKey) {
	if strings.TrimSpace(v.Prompt) == "" && len(v.Images)+len(v.Files) == 0 || !v.EditingUntil.IsZero() {
		return nil, qTextOnly
	}
	if e.relayCommandDisabled("ps", v.Actor) {
		return nil, qUnavailable
	}
	agent, sm := e.sessionContextForKey(v.Session)
	if e.matchBannedWord(v.Prompt) != "" || v.WorkDir != "" && e.commandWorkDir(agent, v.message(nil)) != v.WorkDir {
		return nil, qStale
	}
	session := sm.FindByID(v.Conversation)
	if session != nil && session.contextHistoryBlocked() {
		return nil, MsgContextPaused
	}
	if session == nil || !session.Busy() || sm.ActiveSessionID(v.Session) != v.Conversation {
		return nil, MsgPsNoSession
	}
	session.mu.Lock()
	gen := session.lockGen
	session.mu.Unlock()
	as, messageID, allowed := e.queueSteerRuntime(v, session)
	// Legacy automatic wakes have no message ID; the lock generation still pins the turn.
	target := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", messageID, gen, e.startedAt.UnixNano()))))[:16]
	if !allowed || as == nil || !as.Alive() || !session.ownsTurn(gen) {
		return nil, MsgPsNoSession
	}
	if args[0] == "ps" {
		return e.queueConfirm(qSteerWarn, "send "+v.ID+" "+v.Revision+" "+target, v.ID), ""
	}
	if len(args) != 4 || args[3] != target {
		return nil, qStale
	}
	claimed, err := e.queue.claim(v, "steer")
	if err != nil {
		return nil, qWriteError
	}
	if !claimed {
		return nil, qStale
	}
	result, notice := queueFailed, MsgPsNoSession
	current, currentID, ready := e.queueSteerRuntime(v, session)
	if ready && current == as && currentID == messageID && as.Alive() && session.ownsTurn(gen) && sm.ActiveSessionID(v.Session) == v.Conversation && e.ctx.Err() == nil {
		workDir := v.WorkDir
		if workDir == "" {
			workDir = e.commandWorkDir(agent, v.message(nil))
		}
		sent, sendErr := steerQueuedInput(as, v.Prompt, v.Message, workDir, v.Images, v.Files)
		switch {
		case sendErr != nil:
			result, notice = 0, qUnknown
		case sent:
			result, notice = queueSucceeded, MsgPsSent
		}
	}
	if err = e.queue.finish(v.ID, result); err != nil {
		return nil, qWriteError
	}
	return e.queueCard(e.queue.view(v.queueScope), v.ID, "", notice), ""
}

func (e *Engine) queueSteerRuntime(v queueItem, session *Session) (AgentSession, string, bool) {
	e.interactiveMu.Lock()
	state := e.interactiveStates[v.Key]
	e.interactiveMu.Unlock()
	if state == nil {
		return nil, "", false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	allowed := state.busySession == session && v.Actor != "" && state.currentUserID == v.Actor &&
		!state.stopped && !state.compacting && state.pending == nil && state.pendingUserInput == nil &&
		state.activeRelayTurn == nil && !state.attentionStopRequested && !state.contextQueueHeld && !session.contextHistoryBlocked()
	return state.agentSession, state.currentMessageID, allowed
}

func steerInput(as AgentSession, text string) (bool, error) {
	if live, ok := as.(UserInputSteerer); ok {
		return live.SteerUserInput(text)
	}
	err := as.Send(text, "", nil, nil)
	return err == nil, err
}

// steerQueuedInput 把队列补充（可带图片/文件附件）送入正在运行的一轮。
// 支持原生附件的适配器直接接收附件；其余适配器先把附件保存到工作目录，
// 再把绝对路径引用拼进提示词后走普通补充通道。
func steerQueuedInput(as AgentSession, prompt, messageID, workDir string, images []ImageAttachment, files []FileAttachment) (bool, error) {
	if len(images) == 0 && len(files) == 0 {
		return steerInput(as, prompt)
	}
	if live, ok := as.(AttachmentUserInputSteerer); ok {
		return live.SteerUserInputWithAttachments(prompt, messageID, images, files)
	}
	filePaths := SaveFilesToDisk(workDir, messageID, files)
	imagePaths := SaveImagesToDisk(workDir, messageID, images)
	text := AppendImageRefs(prompt, imagePaths)
	text = AppendFileRefs(text, filePaths)
	return steerInput(as, text)
}
