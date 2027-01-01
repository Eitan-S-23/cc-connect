package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type deliveryDirection string

const (
	deliverySource      deliveryDirection = "source"
	deliveryTarget      deliveryDirection = "target"
	deliveryArtifacts   deliveryDirection = "artifacts"
	maxDeliveryAttempts                   = 4 // one initial attempt and at most three retries
)

type deliveryState struct {
	*relaytask.Delivery
	status   *string
	attempts *int
	next     *time.Time
	route    relaytask.Route
	project  string
	node     string
}

func (dir deliveryDirection) state(t *relaytask.Task) deliveryState {
	switch dir {
	case deliverySource:
		return deliveryState{&t.SourceDelivery, &t.SourceChat, &t.SourceAttempts, &t.SourceRetryAt, t.SourceRoute, t.SourceProject, t.SourceNode}
	case deliveryArtifacts:
		return deliveryState{&t.ArtifactDelivery, &t.AttachmentChat, &t.AttachmentAttempts, &t.AttachmentRetryAt, t.SourceRoute, t.SourceProject, t.SourceNode}
	default:
		return deliveryState{&t.TargetDelivery, &t.TargetChat, &t.TargetAttempts, &t.TargetRetryAt, t.TargetRoute, t.TargetProject, t.TargetNode}
	}
}

func (s deliveryState) engineName() string {
	if s.route.Project != "" {
		return s.route.Project
	}
	return s.project
}

func (rm *RelayManager) deliveryRoute(t *relaytask.Task, dir deliveryDirection) (*Engine, Platform, any, error) {
	d := dir.state(t)
	if d.node != rm.tasks.Node || d.route.User == "" || d.route.Session == "" || time.Now().After(t.Expires) {
		return nil, nil, nil, errors.New("relay: delivery route unavailable")
	}
	if dir != deliveryTarget {
		op := "query"
		if dir == deliveryArtifacts {
			op = "artifact"
		}
		if err := rm.taskOperationAllowed(t, op); err != nil {
			return nil, nil, nil, err
		}
	}
	rm.mu.RLock()
	e := rm.engines[d.engineName()]
	rm.mu.RUnlock()
	if e == nil || e.ctx.Err() != nil || !e.isAdmin(d.route.User) || e.relayCommandDisabled("bind", d.route.User) {
		return nil, nil, nil, errors.New("relay: project or administrator unavailable")
	}
	p := e.platformForName(d.route.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return nil, nil, nil, errors.New("relay: platform unavailable")
	}
	e.platformLifecycleMu.Lock()
	ready := e.platformReady[p] && !e.stopping
	e.platformLifecycleMu.Unlock()
	if !ready {
		return nil, nil, nil, errors.New("relay: platform not ready")
	}
	reply, err := rc.ReconstructReplyCtx(d.route.Session)
	return e, p, reply, err
}

func (rm *RelayManager) deliverProgressCard(t relaytask.Task) error {
	e, p, reply, err := rm.deliveryRoute(&t, deliverySource)
	if err != nil {
		return err
	}
	cards, ok := p.(DurableCardSender)
	if !ok || e.relayCommandDisabled("relay", t.SourceRoute.User) {
		return ErrNotSupported
	}
	ctx, cancel := rm.taskContext(e.ctx, resultTextTimeout)
	defer cancel()
	phase := relayCardPhase(t)
	card := e.renderCardForPlatform(p, e.relayDeliveryCard(&t))
	id, err := cards.SendOrUpdateCard(ctx, reply, t.SourceCardID, "relay-task/"+t.ID+"/"+phase, card)
	if err != nil {
		return err
	}
	if id == "" {
		return ErrDeliveryUnknown
	}
	return rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
		saved.SourceCardID = id
		saved.SourceCardPhase = phase
		return nil
	})
}

func (rm *RelayManager) pollDelivery(t relaytask.Task, dir deliveryDirection) bool {
	d := dir.state(&t)
	switch *d.status {
	case "paused":
		if d.Notified {
			return false
		}
		return rm.notifyDelivery(t, dir)
	case "pending", "":
		if dir == deliveryTarget {
			return false
		} // owned by the completing foreground turn
	case "failed":
	default:
		return false
	}
	if time.Now().Before(*d.next) {
		return false
	}
	rm.runDelivery(t, dir, nil)
	return true
}

// The first target write can finalize a live preview. Only durable content,
// never a handle or a session pointer, is retained by the retry worker.
type liveResult struct {
	plan   relaytask.Delivery
	update func(context.Context) error
}

func (rm *RelayManager) deliveryPlan(e *Engine, p Platform, t *relaytask.Task, dir deliveryDirection) relaytask.Delivery {
	plan := relaytask.Delivery{}
	if dir == deliveryArtifacts {
		for _, a := range t.Artifacts {
			if !t.DeliveredArtifacts[a.ID] {
				plan.Parts = append(plan.Parts, a.ID)
			}
		}
		return plan
	}
	if dir == deliveryTarget && t.Silent {
		return plan
	}
	body := relayResultText(t)
	prefix := ""
	if dir == deliverySource {
		target := t.TargetProject
		if t.TargetNode != rm.tasks.Node {
			target += "@" + rm.peerDisplayName(t.TargetNode)
		}
		prefix = e.i18n.Tf(MsgRelayTaskNotice, t.ID, t.SourceProject+" → "+target, relayStateText(e.i18n, t.State)) + "\n"
		_, plan.Card = p.(DurableCardSender)
		plan.Card = plan.Card && !e.relayCommandDisabled("relay", t.SourceRoute.User)
	}
	if needsResultFile(p, prefix+body, "", "") {
		plan.File = e.canSendResultFile(p, int64(len(body)))
		body = e.resultSummary(body, deliveryViewCommand(t.ID, dir)+"1", plan.File)
	}
	if plan.Card {
		plan.Parts = []string{truncateRelay(body, 1600)}
	} else {
		plan.Parts = SplitMessageCodeFenceAware(prefix+body, maxPlatformMessageLen)
	}
	return plan
}

var errDeliveryChanged = errors.New("relay: delivery state changed")

// A write starts with a journal claim and ends with a per-part receipt. Stop
// and manual resume advance the revision so a late callback cannot undo them.
func (rm *RelayManager) runDelivery(t relaytask.Task, dir deliveryDirection, live *liveResult) bool {
	d := dir.state(&t)
	e, p, reply, routeErr := rm.deliveryRoute(&t, dir)
	plan := *d.Delivery
	if plan.Count() == 0 && routeErr == nil {
		if live != nil {
			plan = live.plan
		} else {
			plan = rm.deliveryPlan(e, p, &t, dir)
		}
		plan.Revision = d.Revision
	}
	expected := *d.status
	if expected != "pending" && expected != "failed" && expected != "" {
		return false
	}
	if err := rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
		current := dir.state(saved)
		if *current.status != expected || current.Revision != d.Revision || *current.attempts != *d.attempts || time.Now().Before(*current.next) || time.Now().After(saved.Expires) {
			return errDeliveryChanged
		}
		if *current.attempts >= maxDeliveryAttempts {
			*current.status = "paused"
			return nil
		}
		*current.Delivery = plan
		*current.status = "sending"
		*current.attempts++
		return nil
	}); err != nil {
		if !errors.Is(err, errDeliveryChanged) {
			slog.Error("relay: claim delivery", "error", err)
		}
		return false
	}
	if *d.attempts >= maxDeliveryAttempts {
		return false
	}
	if routeErr != nil {
		return rm.finishDelivery(t.ID, dir, plan, routeErr, false)
	}
	budget := 3 * time.Minute
	if dir == deliveryArtifacts {
		budget = 5 * time.Minute
	}
	ctx, cancel := rm.taskContext(e.ctx, budget)
	defer cancel()
	var paths map[string]string
	if dir == deliveryArtifacts && plan.Count() > 0 {
		if e.attachmentSendDisabled.Load() {
			return rm.finishDelivery(t.ID, dir, plan, ErrNotSupported, false)
		}
		var err error
		paths, err = rm.cacheArtifacts(ctx, t)
		if err != nil {
			return rm.finishDelivery(t.ID, dir, plan, err, false)
		}
	}
	for len(plan.Receipts) < plan.Count() {
		index := len(plan.Receipts)
		if ctx.Err() != nil {
			return rm.finishDelivery(t.ID, dir, plan, ctx.Err(), false)
		}
		if err := rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
			current := dir.state(saved)
			if *current.status != "sending" || current.Revision != plan.Revision || current.InFlight || len(current.Receipts) != index {
				return errDeliveryChanged
			}
			current.InFlight = true
			return nil
		}); err != nil {
			return false
		}
		limit := resultTextTimeout
		if dir == deliveryArtifacts || index == len(plan.Parts) {
			limit = resultFileTimeout
		}
		partCtx, stop := context.WithTimeout(ctx, limit)
		receipt, err := rm.deliverPart(partCtx, e, p, reply, &t, dir, plan, paths, live)
		stop()
		if err == nil && receipt == "" {
			err = ErrDeliveryUnknown
		}
		if err != nil {
			return rm.finishDelivery(t.ID, dir, plan, err, true)
		}
		if err := rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
			current := dir.state(saved)
			if *current.status != "sending" || current.Revision != plan.Revision || !current.InFlight || len(current.Receipts) != index {
				return errDeliveryChanged
			}
			current.InFlight = false
			current.Receipts = append(current.Receipts, receipt)
			if plan.Card && index == 0 {
				saved.SourceCardID = receipt
				saved.SourceCardPhase = relayCardPhase(*saved)
			}
			if dir == deliveryArtifacts {
				if saved.DeliveredArtifacts == nil {
					saved.DeliveredArtifacts = map[string]bool{}
				}
				saved.DeliveredArtifacts[plan.Parts[index]] = true
			}
			return nil
		}); err != nil {
			if !errors.Is(err, errDeliveryChanged) {
				slog.Error("relay: cannot save receipt", "task", t.ID, "error", err)
			}
			return false
		}
		plan.Receipts = append(plan.Receipts, receipt)
	}
	return rm.finishDelivery(t.ID, dir, plan, nil, false)
}

func (rm *RelayManager) finishDelivery(id string, dir deliveryDirection, plan relaytask.Delivery, sendErr error, writing bool) bool {
	err := rm.tasks.Update(id, func(t *relaytask.Task) error {
		d := dir.state(t)
		if *d.status != "sending" || d.Revision != plan.Revision || len(d.Receipts) != len(plan.Receipts) {
			return errDeliveryChanged
		}
		d.InFlight = false
		*d.next = time.Time{}
		d.Unknown = writing && IsDeliveryUnknown(sendErr)
		if sendErr == nil {
			*d.status = "delivered"
			if dir == deliveryArtifacts {
				t.AttachmentError = ""
			} else if t.SourceChat != "failed" && t.TargetChat != "failed" && t.SourceChat != "paused" && t.TargetChat != "paused" {
				t.DeliveryError = ""
			}
			return nil
		}
		if dir == deliveryArtifacts {
			t.AttachmentError = "attachment delivery failed"
		} else {
			t.DeliveryError = "chat delivery failed"
		}
		if d.Unknown || *d.attempts >= maxDeliveryAttempts || errors.Is(sendErr, ErrNotSupported) {
			*d.status = "paused"
			return nil
		}
		if d.Rich && len(d.Receipts) == 0 {
			// A definite card rejection may use a bounded plain fallback.
			d.Parts = nil
			d.Rich = false
			d.File = false
		}
		*d.status = "failed"
		*d.next = time.Now().Add(time.Second * time.Duration(1<<(*d.attempts-1)))
		return nil
	})
	if err != nil && !errors.Is(err, errDeliveryChanged) {
		slog.Error("relay: record delivery", "task", id, "error", err)
	}
	return err == nil && sendErr == nil
}

func (rm *RelayManager) deliverPart(ctx context.Context, e *Engine, p Platform, reply any, t *relaytask.Task, dir deliveryDirection, plan relaytask.Delivery, paths map[string]string, live *liveResult) (string, error) {
	i := len(plan.Receipts)
	id := fmt.Sprintf("relay-task/%s/%s/%d", t.ID, dir, i)
	if _, _, _, err := rm.deliveryRoute(t, dir); err != nil {
		return "", err
	}
	if i == 0 && live != nil && live.update != nil {
		if err := live.update(ctx); err == nil {
			return id, nil
		} else if IsDeliveryUnknown(err) {
			return "", err
		}
	}
	var text, card string
	var file *FileAttachment
	switch {
	case dir == deliveryArtifacts:
		for _, a := range t.Artifacts {
			if a.ID != plan.Parts[i] {
				continue
			}
			if !e.canSendResultFile(p, a.Size) {
				return "", ErrNotSupported
			}
			data, err := os.ReadFile(paths[a.ID])
			if err != nil {
				return "", err
			}
			file = &FileAttachment{FileName: a.Name, Data: data}
			id += "/" + a.ID
			break
		}
		if file == nil {
			return "", ErrNotSupported
		}
	case i == len(plan.Parts):
		body := relayResultText(t)
		if !e.canSendResultFile(p, int64(len(body))) {
			return "", ErrNotSupported
		}
		f := resultMarkdown(body)
		file = &f
		id += "/result"
	case plan.Card:
		sender, ok := p.(DurableCardSender)
		if !ok || e.relayCommandDisabled("relay", t.SourceRoute.User) {
			return "", ErrNotSupported
		}
		v := *t
		v.Text = plan.Parts[i]
		v.Error = ""
		return sender.SendOrUpdateCard(ctx, reply, t.SourceCardID, id, e.renderCardForPlatform(p, e.relayDeliveryCard(&v)))
	case plan.Rich:
		card = plan.Parts[i]
		id += "/rich"
	default:
		text = plan.Parts[i]
	}
	if sender, ok := p.(DurableResultSender); ok {
		return sender.SendResult(ctx, reply, id, text, card, file)
	}
	if file != nil {
		return id, p.(FileSender).SendFile(ctx, reply, *file)
	}
	if card != "" {
		text = card
	}
	return id, p.Send(ctx, reply, text)
}

func (t *relayTurn) deliverResult(body, card, footer string, file bool, update func(context.Context) error) bool {
	saved, err := t.rm.tasks.Get(t.id)
	if err != nil || saved.TargetChat != "pending" {
		return false
	}
	live := &liveResult{update: update}
	if card != "" {
		live.plan.Parts = []string{card}
		live.plan.Rich = true
	} else if body != "" {
		live.plan.Parts = SplitMessageCodeFenceAware(body, maxPlatformMessageLen)
		last := len(live.plan.Parts) - 1
		live.plan.Parts[last] = appendReplyFooter(live.plan.Parts[last], footer)
	}
	live.plan.File = file
	return t.rm.runDelivery(*saved, deliveryTarget, live)
}
