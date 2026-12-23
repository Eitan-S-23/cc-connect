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
	a, ok := p.(queuePlatform)
	if !ok || !a.SupportsCardForms() || msg.UserID == "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(qUnavailable))
		return
	}
	_, sm := e.sessionContextForKey(msg.SessionKey)
	s := queueScope{p.Name(), msg.SessionKey, e.interactiveKeyForSessionKey(msg.SessionKey), sm.ActiveSessionID(msg.SessionKey), msg.UserID}
	items := e.queue.view(s)
	card, reason := e.queueAction(s, items, args, msg.Form)
	if reason != "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(reason))
		return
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
	if v.Claim != "" && op != "pause" && op != "resume" && op != "delete" && op != "remove" && op != "count" && op != "times" {
		return nil, qStale
	}
	if v.Uncertain && op != "delete" && op != "remove" && op != "resolve" && op != "retry" {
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
		v.EditingUntil = time.Time{}
	case "ps", "send":
		return e.queueSteer(v, args)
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
	if reason := e.queue.change(s, before, after); reason != "" {
		return nil, reason
	}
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
		if f["failure"] != "pause" && f["failure"] != "continue" {
			return false
		}
		v.Total, v.Interval, v.Continue = count, interval, f["failure"] == "continue"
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
	if len(v.Images)+len(v.Files) != 0 || strings.TrimSpace(v.Prompt) == "" || !v.EditingUntil.IsZero() {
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
	e.interactiveMu.Lock()
	st := e.interactiveStates[v.Key]
	e.interactiveMu.Unlock()
	if st == nil || session == nil || !session.Busy() || sm.ActiveSessionID(v.Session) != v.Conversation {
		return nil, MsgPsNoSession
	}
	session.mu.Lock()
	gen := session.lockGen
	session.mu.Unlock()
	st.mu.Lock()
	as := st.agentSession
	target := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", st.currentMessageID, gen, e.startedAt.UnixNano()))))[:16]
	allowed := st.currentMessageID != "" && st.currentUserID == v.Actor && !st.stopped && !st.compacting && st.pending == nil && st.pendingUserInput == nil && st.activeRelayTurn == nil && !st.attentionStopRequested
	st.mu.Unlock()
	if !allowed || as == nil || !as.Alive() {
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
	if session.ownsTurn(gen) && sm.ActiveSessionID(v.Session) == v.Conversation && e.ctx.Err() == nil {
		sent, sendErr := steerInput(as, v.Prompt)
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

func steerInput(as AgentSession, text string) (bool, error) {
	if live, ok := as.(UserInputSteerer); ok {
		return live.SteerUserInput(text)
	}
	err := as.Send(text, "", nil, nil)
	return err == nil, err
}
