package core

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func deliveryViewCommand(id string, dir deliveryDirection) string {
	return "/relay manage delivery " + id + " " + string(dir) + " view "
}

func (e *Engine) deliveryButtons(b *CardBuilder, t *relaytask.Task, dir deliveryDirection, confirm bool) {
	d := dir.state(t)
	base := fmt.Sprintf("cmd:/relay manage delivery %s %s ", t.ID, dir)
	revision := strconv.FormatUint(d.Revision, 10)
	label := MsgKey("delivery_pending")
	switch *d.status {
	case "delivered":
		label = "delivery_sent"
	case "suppressed":
		label = "delivery_suppressed"
	case "paused":
		label = "delivery_paused"
		if d.Unknown {
			label = "delivery_unknown"
		}
	}
	b.Note(e.i18n.Tf("delivery_progress", e.i18n.T(label), len(d.Receipts), d.Count()))
	var buttons []CardButton
	if *d.status == "paused" || *d.status == "suppressed" && !t.StopRequested {
		if confirm && d.Unknown {
			buttons = append(buttons, PrimaryBtn(e.i18n.T("delivery_confirm"), base+"confirm "+revision))
		} else {
			buttons = append(buttons, PrimaryBtn(e.i18n.T("delivery_retry"), base+"retry "+revision))
		}
	}
	buttons = append(buttons, DefaultBtn(e.i18n.T("relay_view_result"), base+"view 1"))
	if *d.status != "delivered" && *d.status != "suppressed" {
		buttons = append(buttons, DefaultBtn(e.i18n.T("delivery_stop"), base+"stop "+revision))
	}
	b.ButtonsEqual(buttons...)
}

func (e *Engine) deliveryCard(t *relaytask.Task, dir deliveryDirection, page int, confirm bool) *Card {
	b := NewCard().Title(e.i18n.T("relay_tasks"), "orange")
	if page > 0 {
		b = e.resultPage(relayResultText(t), deliveryViewCommand(t.ID, dir), page)
	}
	b.Note(e.taskIdentity(t))
	e.deliveryButtons(b, t, dir, confirm)
	return b.Build()
}

// The actor, project, platform and chat come from authenticated routing, never
// a button payload. A receiver may view its own result without gaining source
// authority, including any ability to resume or stop the model.
func (e *Engine) manageDelivery(p Platform, msg *Message, args []string) (*Card, error) {
	rm := e.relayManager
	if len(args) != 5 || rm == nil || rm.tasks == nil || e.peerAuthority(p, msg) != nil {
		return nil, errSteerStale
	}
	dir := deliveryDirection(args[2])
	if dir != deliveryTarget && dir != deliverySource && dir != deliveryArtifacts {
		return nil, errSteerStale
	}
	t, err := rm.tasks.Get(args[1])
	if err != nil || !t.Terminal() {
		return nil, errSteerStale
	}
	d := dir.state(t)
	if d.node != rm.tasks.Node || d.engineName() != e.name || d.route.Platform != p.Name() || d.route.Platform != msg.Platform || d.route.Session != msg.SessionKey || d.route.User != msg.UserID || time.Now().After(t.Expires) {
		return nil, errSteerStale
	}
	if dir != deliveryTarget {
		if _, err := rm.QueryTask(e.name, msg.SessionKey, t.ID); err != nil {
			return nil, errSteerStale
		}
		if dir == deliveryArtifacts && (len(t.Artifacts) == 0 || rm.taskOperationAllowed(t, "artifact") != nil) {
			return nil, errSteerStale
		}
	}
	action := args[3]
	if action == "view" {
		page, err := strconv.Atoi(args[4])
		if err != nil || page < 1 {
			return nil, errSteerStale
		}
		return e.deliveryCard(t, dir, page, false), nil
	}
	revision, err := strconv.ParseUint(args[4], 10, 64)
	if err != nil || revision != d.Revision {
		return nil, errSteerStale
	}
	if action == "retry" && d.Unknown {
		return e.deliveryCard(t, dir, 0, true), nil
	}
	if err := rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
		current := dir.state(saved)
		if current.Revision != revision || *current.status == "delivered" || !saved.Terminal() || time.Now().After(saved.Expires) {
			return errSteerStale
		}
		switch action {
		case "stop":
			if *current.status == "suppressed" {
				return errSteerStale
			}
			current.Unknown = current.Unknown || current.InFlight
			*current.status = "suppressed"
		case "retry", "confirm":
			if *current.status != "paused" && *current.status != "suppressed" || *current.status == "suppressed" && saved.StopRequested || current.Unknown != (action == "confirm") {
				return errSteerStale
			}
			*current.status = "failed"
			*current.attempts = 0
			current.Unknown = false
			current.Notified = false
		default:
			return errSteerStale
		}
		current.InFlight = false
		current.Revision++
		*current.next = time.Time{}
		return nil
	}); err != nil {
		return nil, err
	}
	t, err = rm.tasks.Get(t.ID)
	if err != nil {
		return nil, err
	}
	rm.wakeTasks()
	return e.deliveryCard(t, dir, 0, false), nil
}

// Claim before notifying. A notification with a lost receipt must never
// recursively enqueue a fresh delivery incident.
func (rm *RelayManager) notifyDelivery(t relaytask.Task, dir deliveryDirection) bool {
	e, p, reply, err := rm.deliveryRoute(&t, dir)
	if err != nil || e.relayCommandDisabled("relay", dir.state(&t).route.User) {
		return false
	}
	if err := rm.tasks.Update(t.ID, func(saved *relaytask.Task) error {
		d := dir.state(saved)
		if *d.status != "paused" || d.Notified || d.Revision != dir.state(&t).Revision {
			return errDeliveryChanged
		}
		d.Notified = true
		return nil
	}); err != nil {
		return false
	}
	ctx, cancel := rm.taskContext(e.ctx, resultTextTimeout)
	defer cancel()
	card := e.renderCardForPlatform(p, e.deliveryCard(&t, dir, 0, false))
	if sender, ok := p.(DurableCardSender); ok {
		id := fmt.Sprintf("relay-pause/%s/%s/%d", t.ID, dir, dir.state(&t).Revision)
		_, err = sender.SendOrUpdateCard(ctx, reply, "", id, card)
	} else if sender, ok := p.(CardSender); ok {
		err = sender.SendCard(ctx, reply, card)
	} else {
		err = p.Send(ctx, reply, deliveryText(card))
	}
	if err != nil {
		slog.Warn("relay: pause notice not confirmed", "task", t.ID, "direction", dir)
	}
	return true
}

// Plain platforms display the same scoped commands that cards invoke.
func deliveryText(c *Card) string {
	var lines []string
	for _, row := range c.CollectButtons() {
		for _, b := range row {
			if strings.HasPrefix(b.Data, "cmd:/relay manage delivery ") {
				lines = append(lines, strings.TrimPrefix(b.Data, "cmd:"))
			}
		}
	}
	return strings.TrimSpace(c.RenderText() + "\n" + strings.Join(lines, "\n"))
}
