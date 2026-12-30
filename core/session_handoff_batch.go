package core

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

type handoffDeliveryState uint8

const (
	handoffPending handoffDeliveryState = iota
	handoffSent
	handoffFailed
	handoffUnknown
	handoffAccepted
	handoffExpired
)

type handoffOutcome struct {
	target  handoffTarget
	state   handoffDeliveryState
	notice  string
	handoff *sessionHandoff
}

func (e *Engine) submitHandoffBatch(p Platform, msg *Message, d *handoffDraft, agent Agent) {
	if len(d.selected) == 0 || len(d.selected) > handoffSelectionLimit {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffChooseTargets))
		return
	}
	gen, locked := d.source.TryLock()
	if !locked {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgPreviousProcessing))
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, handoffReadTimeout)
	d.snapshot = handoffHistory(ctx, d.source, d.ref, agent)
	cancel()
	d.source.UnlockWithoutUpdate(gen)
	if d.snapshot.Text == "" {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRecoveryEmpty))
		return
	}
	if !d.sourceCurrent(d.store) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return
	}
	for token := range d.selected {
		d.results = append(d.results, handoffOutcome{target: d.targets[token]})
	}
	sort.Slice(d.results, func(i, j int) bool { return d.results[i].target.name < d.results[j].target.name })
	d.submitted = true
	jobs := make([]int, len(d.results))
	for i := range jobs {
		jobs[i] = i
	}
	e.startHandoffBatch(p, msg, d, jobs)
}

func (e *Engine) retryHandoffBatch(p Platform, msg *Message, d *handoffDraft, sm *SessionManager) {
	if d.running {
		card := e.handoffReportCard(d, 0)
		d.mu.Unlock()
		e.replyHandoffCard(p, msg.ReplyCtx, card)
		return
	}
	if !d.sourceCurrent(sm) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return
	}
	var jobs []int
	for i, result := range d.results {
		if result.state == handoffFailed {
			jobs = append(jobs, i)
		}
	}
	if len(jobs) == 0 {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffNoFailed))
		return
	}
	for _, i := range jobs {
		d.results[i].state, d.results[i].notice = handoffPending, ""
	}
	e.startHandoffBatch(p, msg, d, jobs)
}

// The caller holds d.mu. Registration and shutdown share tasksMu, so no
// background sender can race WaitGroup.Wait after the manager starts closing.
func (e *Engine) startHandoffBatch(p Platform, msg *Message, d *handoffDraft, jobs []int) {
	rm := e.relayManager
	rm.tasksMu.Lock()
	if rm.tasksClosed || rm.taskCtx == nil {
		rm.tasksMu.Unlock()
		for _, i := range jobs {
			d.results[i].state, d.results[i].notice = handoffFailed, e.i18n.T(MsgHandoffUnavailable)
		}
		card := e.handoffReportCard(d, 0)
		d.mu.Unlock()
		e.replyHandoffCard(p, msg.ReplyCtx, card)
		return
	}
	rm.handoffWorkers.Add(1)
	rm.tasksMu.Unlock()
	d.running = true
	card := e.handoffReportCard(d, 0)
	d.mu.Unlock()
	replyCtx := msg.ReplyCtx
	if detacher, ok := p.(CardFormReplyDetacher); ok {
		replyCtx = detacher.DetachCardFormReply(replyCtx)
	}
	e.replyHandoffCard(p, msg.ReplyCtx, card)
	go func() {
		defer rm.handoffWorkers.Done()
		ctx, cancel := rm.taskContext(e.ctx, 30*time.Minute)
		defer cancel()
		queue := make(chan int, len(jobs))
		for _, i := range jobs {
			queue <- i
		}
		close(queue)
		var workers sync.WaitGroup
		for range min(4, len(jobs)) {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for i := range queue {
					e.sendHandoffBatchTarget(ctx, d, i)
				}
			}()
		}
		workers.Wait()
		d.mu.Lock()
		d.running = false
		result := e.handoffReportCard(d, 0)
		d.mu.Unlock()
		e.replyHandoffCard(p, replyCtx, result)
	}()
}

func (e *Engine) sendHandoffBatchTarget(ctx context.Context, d *handoffDraft, i int) {
	d.mu.Lock()
	target, snapshot := d.results[i].target, d.snapshot
	d.mu.Unlock()
	h := &sessionHandoff{from: e, to: target.to, link: target.link, store: d.store,
		source: d.source, ref: d.ref, history: snapshot, outbound: target.remote}
	state, notice := handoffFailed, e.i18n.T(MsgHandoffUnavailable)
	rm := e.relayManager
	if ctx.Err() == nil && d.sourceCurrent(d.store) {
		allowed := false
		if target.remote != nil {
			allowed = rm.remoteHandoffAllowed(e, d.owner, *target.remote)
			h.link.Source = d.owner
		} else {
			rm.mu.RLock()
			allowed = target.link.Source == d.owner && h.allowedLocked(rm)
			rm.mu.RUnlock()
		}
		if allowed {
			attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
			if target.remote != nil {
				notice, state = h.deliverRemoteResult(rm, attempt, true)
			} else {
				notice, state = h.deliverLocal(rm, attempt, true)
			}
			cancel()
		}
	}
	if state == handoffUnknown {
		notice = e.i18n.T(MsgHandoffUnknownHelp)
	}
	d.mu.Lock()
	d.results[i].state, d.results[i].notice, d.results[i].handoff = state, notice, h
	d.mu.Unlock()
}

func (e *Engine) handoffReportCard(d *handoffDraft, page int) *Card {
	rm := e.relayManager
	rm.mu.RLock()
	for i, result := range d.results {
		if result.handoff != nil {
			h := result.handoff
			out := rm.outgoingHandoffs[h.sendID]
			if h.accepted || out != nil && out.accepted {
				d.results[i].state, d.results[i].notice = handoffAccepted, e.i18n.Tf(MsgHandoffAccepted, result.target.name)
			} else if result.state == handoffUnknown && out != nil && out.ready {
				d.results[i].state, d.results[i].notice = handoffSent, e.i18n.Tf(MsgHandoffSent, result.target.name)
			} else if !h.expires.IsZero() && time.Now().After(h.expires) && (result.state == handoffSent || result.state == handoffUnknown) {
				d.results[i].state, d.results[i].notice = handoffExpired, e.i18n.T(MsgHandoffExpiredState)
			}
		}
	}
	rm.mu.RUnlock()
	counts := [6]int{}
	for _, result := range d.results {
		counts[result.state]++
	}
	cb := NewCard().Title(e.i18n.T(MsgHandoffReport), "blue").
		Markdown(e.i18n.Tf(MsgHandoffBatchSummary, counts[handoffSent]+counts[handoffAccepted], counts[handoffFailed], counts[handoffUnknown], counts[handoffPending])).
		Markdown(e.i18n.Tf(MsgHandoffReceiptCounts, counts[handoffAccepted], counts[handoffSent], counts[handoffExpired])).
		Note(e.i18n.T(MsgHandoffPickerHelp))
	if d.running {
		cb.Note(e.i18n.T(MsgNativeFormPending))
	}
	if page > 0 {
		pages := max(1, (len(d.results)+9)/10)
		page = min(page, pages)
		for _, result := range d.results[(page-1)*10 : min(page*10, len(d.results))] {
			key := MsgHandoffPendingState
			switch result.state {
			case handoffSent:
				key = MsgHandoffWaitingState
			case handoffAccepted:
				key = MsgHandoffAcceptedState
			case handoffExpired:
				key = MsgHandoffExpiredState
			case handoffFailed:
				key = MsgHandoffFailedState
			case handoffUnknown:
				key = MsgHandoffUnknownState
			}
			cb.Markdown(result.target.name + ": " + e.i18n.T(key))
			if result.notice != "" {
				cb.Note(result.notice)
			}
		}
		if page > 1 {
			cb.ButtonsCompact(DefaultBtn(e.i18n.T(MsgHandoffPrevious), fmt.Sprintf("cmd:/handoff select report %s %d", d.id, page-1)))
		}
		if page < pages {
			cb.ButtonsCompact(DefaultBtn(e.i18n.T(MsgHandoffNext), fmt.Sprintf("cmd:/handoff select report %s %d", d.id, page+1)))
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgHandoffSummary), "cmd:/handoff select report "+d.id+" 0"))
	} else {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgHandoffDetails), "cmd:/handoff select report "+d.id+" 1"))
	}
	if counts[handoffFailed] > 0 {
		cb.ButtonsEqual(CardButton{Text: e.i18n.T(MsgHandoffRetry), Type: "primary", Value: "cmd:/handoff select retry " + d.id, Disabled: d.running})
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgHandoffRefresh), fmt.Sprintf("cmd:/handoff select report %s %d", d.id, page))).Build()
}
