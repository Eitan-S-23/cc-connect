package core

import (
	"errors"
	"log/slog"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (rm *RelayManager) needsRelayProgressCard(t relaytask.Task, now time.Time) bool {
	if t.SourceNode != rm.tasks.Node || t.SourceRoute.Session == "" || (t.State != "running" && t.State != relayWaitingChildren) || t.StopRequested || !now.Before(t.Expires) || now.Before(t.SourceCardRetry) {
		return false
	}
	if t.SourceCardPhase == relayCardPhase(t) || t.Question == "" && t.ReviewID == "" && t.SourceCardID == "" && now.Sub(t.Created) < 10*time.Second {
		return false
	}
	project := t.SourceRoute.Project
	if project == "" {
		project = t.SourceProject
	}
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil || e.relayCommandDisabled("relay", t.SourceRoute.User) {
		return false
	}
	_, ok := e.platformForName(t.SourceRoute.Platform).(DurableCardSender)
	return ok
}

func relayCardPhase(t relaytask.Task) string {
	if t.Terminal() {
		return t.State
	}
	if t.ReviewID != "" {
		return "review/" + t.ReviewState + "/" + t.ReviewID
	}
	if t.Question != "" {
		return "question/" + t.QuestionID
	}
	return t.State + "/" + t.QuestionID
}

func (e *Engine) relayDeliveryCard(t *relaytask.Task) *Card {
	color := "blue"
	if t.Terminal() {
		color = "orange"
		if t.State == "completed" {
			color = "green"
		}
	}
	b := NewCard().Title(e.i18n.T("relay_tasks")+" · "+relayStateText(e.i18n, t.State), color).Note(e.taskIdentity(t))
	if t.Terminal() {
		if text := relayResultText(t); text != "" {
			b.Markdown(truncateRelay(text, 1600))
		}
		if canReassign(t) {
			b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_mode_reassign"), "cmd:/relay manage task-reassign "+t.ID))
		}
		if t.Continuation != "" {
			b.Note(e.i18n.T(MsgKey("relay_continue_" + t.Continuation)))
		}
	} else {
		if t.Question != "" {
			b.Note(truncateRelay(t.Question, 600))
		}
		e.taskActions(b, t, false)
	}
	return b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_view_result"), "cmd:/relay manage task "+t.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).Build()
}

func (e *Engine) continueRelayResult(p Platform, msg *Message, task *relaytask.Task) error {
	rm := e.relayManager
	routes, ok := p.(ReplyContextReconstructor)
	if !ok {
		return errors.New("relay: platform cannot reconstruct the selected session")
	}
	replyCtx, err := routes.ReconstructReplyCtx(msg.SessionKey)
	if err != nil {
		return err
	}
	claimed := false
	if err := rm.tasks.Update(task.ID, func(saved *relaytask.Task) error {
		if saved.Continuation != "" {
			return nil
		}
		saved.Continuation = "requested"
		claimed = true
		return nil
	}); err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	followup := *msg
	followup.Form = nil
	followup.ReplyCtx = replyCtx
	followup.MessageID = ""
	followup.Content = e.i18n.Tf("relay_continue_prompt", task.ID, truncateRelay(relayResultText(task), 12000))
	followup.OnAccepted = func() {
		if err := rm.tasks.Update(task.ID, func(saved *relaytask.Task) error { saved.Continuation = "accepted"; return nil }); err != nil {
			slog.Warn("relay: continuation receipt persistence failed", "task", task.ID, "error", err)
		}
	}
	// Receipt records admission only. ModelRead remains an explicit task ack.
	go e.ReceiveMessage(p, &followup)
	return nil
}
