package core

import (
	"errors"
	"log/slog"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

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
