package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const queueCmd = "cmd:/queue"

func queueActionValue(action string) string { return strings.TrimSpace(queueCmd + " " + action) }
func (v queueItem) ref() string             { return v.ID + " " + v.Revision }
func queueSummary(v queueItem, limit int) string {
	t := strings.Join(strings.Fields(v.Prompt), " ")
	if t == "" && len(v.Files) > 0 {
		t = v.Files[0].FileName
	}
	if t == "" && len(v.Images) > 0 {
		t = v.Images[0].FileName
	}
	// Bound both UTF-8 and JSON escaping overhead for 100 choices.
	t = strings.NewReplacer("<", "[", ">", "]", "&", "+", "\"", "'", "\\", "/").Replace(t)
	return truncateStr(t, limit)
}

func (e *Engine) queueAdmission(v queueItem, pos int) *Card {
	return e.queueAdmissionForm(v, pos, true)
}

func (e *Engine) queueAdmissionForm(v queueItem, pos int, showForm bool) *Card {
	t := e.i18n.T
	cb := NewCard().Title(e.i18n.Tf(qAdded, pos), "blue").Note(queueSummary(v, 110))
	if v.EncryptedHold {
		cb.Note(t(MsgEncryptedQueuePaused))
	}
	if !showForm {
		cb.Note(t(qSaved))
	}
	media := len(v.Files)+len(v.Images) > 0
	if media {
		cb.Note(t(qAttachQueued))
	}
	cb.ButtonsCompact(DangerBtn(t(qDelete), queueActionValue("delete "+v.ref())), DefaultBtn(t(qEdit), queueActionValue("edit "+v.ref())))
	cb.ButtonsCompact(DefaultBtn(t(qTime), queueActionValue("time "+v.ref())), DefaultBtn(t(qCount), queueActionValue("count "+v.ref())))
	cb.ButtonsEqual(DefaultBtn(t(qNotify), queueActionValue("notify "+v.ref())))
	cb.ButtonsEqual(DefaultBtn(t(qPS), queueActionValue("ps "+v.ref())))
	if media && showForm {
		// 带附件的条目允许在入队卡片内补充文字，保存后原位刷新卡片。
		cb.Form(CardForm{
			ID:     v.Revision,
			Fields: []CardFormField{{Name: "prompt", Label: t(qAttachLabel), Placeholder: t(qAttachHint), DefaultValue: v.Prompt, Multiline: true, MaxLength: 1000}},
			Submit: PrimaryBtn(t(qSave), queueActionValue("prompt "+v.ref())),
			Cancel: DefaultBtn(t(qBack), queueActionValue("show "+v.ID)),
		})
	}
	return cb.ButtonsEqual(PrimaryBtn(t(qTitle), queueActionValue("show "+v.ID))).Build()
}

func (v queueItem) status() MsgKey {
	switch {
	case v.Uncertain:
		return qUnknown
	case v.EncryptedHold:
		return MsgEncryptedQueueHeld
	case v.Claim == "steer":
		return qSending
	case v.Claim == "run" && v.Paused:
		return qStopping
	case v.Claim == "run":
		return qRunning
	case !v.EditingUntil.IsZero():
		return qEditing
	case v.Paused:
		return qPaused
	case v.Due.After(time.Now()):
		return qLater
	}
	return qWaiting
}

func (e *Engine) queueCard(items []queueItem, selected, filter string, notice MsgKey) *Card {
	t := e.i18n.T
	cb := NewCard().Title(fmt.Sprintf("%s · %d/%d", t(qTitle), len(items), e.maxQueuedMessages), "blue")
	if notice != "" {
		cb.Note(t(notice))
	}
	opts := make([]CardSelectOption, 0, min(100, len(items)))
	idx := -1
	initial := ""
	keyword := strings.ToLower(filter)
	for i, v := range items {
		if keyword != "" && !strings.Contains(strings.ToLower(v.Prompt), keyword) && strconv.Itoa(i+1) != keyword {
			continue
		}
		val := queueActionValue("show " + v.ID)
		if idx < 0 || selected == v.ID {
			idx = i
			initial = val
		}
		option := CardSelectOption{Text: fmt.Sprintf("%03d · %s", i+1, queueSummary(v, 17)), Value: val}
		if len(opts) < 100 {
			opts = append(opts, option)
		} else if selected == v.ID {
			opts[len(opts)-1] = option
		}
	}
	if len(opts) > 0 {
		cb.Select(t(qPick), opts, initial)
	} else {
		cb.Note(t(qEmpty))
	}
	cb.ButtonsCompact(DefaultBtn(t(qSearch), queueActionValue("search")), DefaultBtn(t(qRefresh), queueCmd))
	cb.ButtonsEqual(PrimaryBtn(t(qAdd), queueActionValue("add")))
	cb.ButtonsEqual(DefaultBtn(t(MsgRetryCleanupTitle), queueActionValue("settings")))
	if idx < 0 {
		return cb.Build()
	}
	v := items[idx]
	stamp := queueStamp(items)
	cb.Divider().Markdownf("**#%d · %s**", idx+1, t(v.status())).Note(queueSummary(v, 220))
	if len(v.Images)+len(v.Files) > 0 {
		cb.Note(e.i18n.Tf(qMedia, len(v.Images)+len(v.Files)))
	}
	cb.Note(e.i18n.Tf(qProgress, v.Done, v.Total, v.Failed))
	cb.Note(t(qPauseCondition) + ": " + t(queuePauseLabel(v.pauseCondition())))
	if !v.Due.IsZero() {
		cb.Note(v.Due.In(queueZone).Format("2006-01-02 15:04 MST"))
	}
	if v.Interval > 0 {
		cb.Note(t(qInterval) + ": " + v.Interval.String())
	}
	action := func(key MsgKey, op string) CardButton { return DefaultBtn(t(key), queueActionValue(op+" "+v.ref())) }
	if v.Claim != "steer" {
		switch {
		case v.Uncertain:
			cb.ButtonsEqual(action(qResolve, "resolve"))
		case v.Claim == "run":
			cb.ButtonsEqual(action(qCount, "count"))
		default:
			cb.ButtonsEqual(action(qEdit, "edit"))
			cb.ButtonsCompact(action(qTime, "time"), action(qCount, "count"))
			if len(items) > 1 {
				move := func(key MsgKey, op string) CardButton {
					return DefaultBtn(t(key), queueActionValue(op+" "+v.ref()+" "+stamp))
				}
				if idx > 0 {
					cb.ButtonsCompact(move(qFirst, "first"), move(qUp, "up"))
				}
				if idx < len(items)-1 {
					cb.ButtonsCompact(move(qDown, "down"), move(qLast, "last"))
				}
			}
			row := []CardButton{action(qMove, "move"), action(qPS, "ps")}
			cb.ButtonsCompact(row...)
		}
		cb.ButtonsEqual(action(qNotify, "notify"))
		remove := DangerBtn(t(qDelete), queueActionValue("delete "+v.ref()))
		if v.Claim == "run" {
			remove.Text = t(qCancelRest)
		}
		switch {
		case v.Uncertain:
			cb.ButtonsEqual(remove)
		case v.Paused || !v.EditingUntil.IsZero():
			cb.ButtonsCompact(action(qResume, "resume"), remove)
		default:
			cb.ButtonsCompact(action(qPause, "pause"), remove)
		}
	}
	cb.Divider().ButtonsCompact(DefaultBtn(t(qHoldAll), queueActionValue("holdall "+stamp)), DefaultBtn(t(qResumeAll), queueActionValue("resumeall "+stamp)))
	cb.ButtonsEqual(DangerBtn(t(qClear), queueActionValue("clear "+stamp)))
	return cb.Build()
}

func (e *Engine) queueConfirm(label MsgKey, action, id string) *Card {
	back := queueCmd
	if id != "" {
		back = queueActionValue("show " + id)
	}
	return NewCard().Title(e.i18n.T(qTitle), "orange").Markdown(e.i18n.T(label)).ButtonsCompact(DangerBtn(e.i18n.T(qConfirm), queueActionValue(action)), DefaultBtn(e.i18n.T(qBack), back)).Build()
}

func (e *Engine) queueForm(title MsgKey, id, action, cancel string, fields []CardFormField) *Card {
	t := e.i18n.T
	return NewCard().Title(t(title), "blue").Form(CardForm{ID: id, Fields: fields, Submit: PrimaryBtn(t(qConfirm), queueActionValue(action)), Cancel: DefaultBtn(t(qBack), queueActionValue(cancel))}).Build()
}

func queueChunks(text string) []string {
	// Leave room for additions and never cut a UTF-8 code point.
	r := []rune(text)
	var chunks []string
	for len(r) > 900 {
		chunks = append(chunks, string(r[:900]))
		r = r[900:]
	}
	return append(chunks, string(r))
}

func (e *Engine) editQueueCard(v queueItem, part int) *Card {
	chunks := queueChunks(v.Prompt)
	t := e.i18n.T
	cb := NewCard().Title(t(qEdit), "blue").Note(t(qEditHint))
	if len(chunks) > 1 {
		var opts []CardSelectOption
		for i := range chunks {
			if len(opts) == 100 {
				break
			}
			opts = append(opts, CardSelectOption{Text: fmt.Sprintf("%d/%d", i+1, len(chunks)), Value: queueActionValue(fmt.Sprintf("piece %s %d", v.ref(), i))})
		}
		cb.Select(t(qSegment), opts, opts[part].Value)
	}
	form := CardForm{
		ID:     v.Revision,
		Fields: []CardFormField{{Name: "prompt", Label: t(qEdit), DefaultValue: chunks[part], Multiline: true, MaxLength: 1000}},
		Submit: PrimaryBtn(t(qSave), queueActionValue(fmt.Sprintf("save %s %d", v.ref(), part))),
		Cancel: DefaultBtn(t(qBack), queueActionValue("discard "+v.ref())),
	}
	if len(chunks) > 1 {
		form.StackButtons = true
		form.ExtraSubmits = []CardButton{DefaultBtn(t(qSaveHeld), queueActionValue(fmt.Sprintf("saveheld %s %d", v.ref(), part)))}
	}
	return cb.Form(form).Build()
}

func (e *Engine) queueCountCard(v queueItem) *Card {
	t := e.i18n.T
	interval := "0"
	if v.Interval > 0 {
		interval = v.Interval.String()
	}
	card := e.queueForm(qCount, v.Revision, "times "+v.ref(), "show "+v.ID, []CardFormField{
		{Name: "count", Label: e.i18n.Tf(qCountHint, v.Done), DefaultValue: strconv.Itoa(v.Total), Required: true, MaxLength: 3},
		{Name: "interval", Label: t(qIntervalHint), DefaultValue: interval, MaxLength: 24},
		e.queuePauseField(v),
	})
	card.Elements = append([]CardElement{CardNote{Text: t(qPauseHint)}}, card.Elements...)
	return card
}

func queuePauseLabel(condition string) MsgKey {
	switch condition {
	case queuePauseSuccess:
		return qPauseOnSuccess
	case queuePauseNever:
		return qPauseNever
	default:
		return qPauseOnError
	}
}

func (e *Engine) queuePauseField(v queueItem) CardFormField {
	return CardFormField{Name: "pause_on", Label: e.i18n.T(qPauseCondition), Required: true, DefaultValue: v.pauseCondition(), Options: []CardSelectOption{
		{Text: e.i18n.T(qPauseOnError), Value: queuePauseError},
		{Text: e.i18n.T(qPauseOnSuccess), Value: queuePauseSuccess},
		{Text: e.i18n.T(qPauseNever), Value: queuePauseNever},
	}}
}

func (e *Engine) queueTimeCard(v queueItem) *Card {
	t := e.i18n.T
	return e.queueForm(qTime, v.Revision, "schedule "+v.ref(), "show "+v.ID, []CardFormField{
		{Name: "delay", Label: t(qDelay), DefaultValue: "idle", Options: []CardSelectOption{{Text: t(qIdle), Value: "idle"}, {Text: "10 min", Value: "10m"}, {Text: "30 min", Value: "30m"}, {Text: "1 h", Value: "1h"}, {Text: "2 h", Value: "2h"}}},
		{Name: "at", Label: t(qPickTime), DateTime: true},
	})
}

func (e *Engine) queueMoveCard(items []queueItem, i int) *Card {
	t := e.i18n.T
	v := items[i]
	var opts []CardSelectOption
	for at, target := range items {
		if i != at && len(opts) < 100 {
			opts = append(opts, CardSelectOption{Text: fmt.Sprintf("%03d · %s", at+1, queueSummary(target, 20)), Value: target.ID})
		}
	}
	fields := []CardFormField{{Name: "pos", Label: e.i18n.Tf(qPosition, len(items)), MaxLength: 8}}
	if len(opts) > 0 {
		fields = append(fields, CardFormField{Name: "target", Label: t(qTarget), Options: opts}, CardFormField{Name: "side", Label: t(qSide), DefaultValue: "before", Options: []CardSelectOption{{Text: t(qBefore), Value: "before"}, {Text: t(qAfter), Value: "after"}}})
	}
	return e.queueForm(qMove, v.Revision, "place "+v.ref()+" "+queueStamp(items), "show "+v.ID, fields)
}
