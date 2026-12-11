package core

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (e *Engine) creationRestartChoices(card *CardBuilder, batch projectCreationBatch) {
	switch batch.RestartDecision {
	case "deferred":
		card.Note(e.i18n.T("project_create_restart_deferred"))
	case "requested":
		card.Note(e.i18n.T("project_create_restart_requested"))
	default:
		card.Note(e.i18n.T("project_create_restart_confirm"))
		card.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/project restart-confirm "+batch.ID))
		card.ButtonsEqual(DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/project restart-cancel "+batch.ID))
	}
}

func (p *ProjectCreator) restartChoice(id string, owner relaypeer.Owner, confirm bool) (projectCreationBatch, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	batch, err := p.batch(id, owner)
	if err != nil {
		return batch, false, err
	}
	if batch.State != "complete" && batch.State != "cancelled" {
		return batch, false, errors.New("project creation has not finished")
	}
	if batch.RestartDecision == "deferred" || batch.RestartDecision == "requested" {
		return batch, false, nil
	}
	hasSaved := false
	for _, item := range batch.Items {
		hasSaved = hasSaved || item.State == "saved" && !p.runtimeReady(item.Spec.Name, item.Platform)
	}
	if !hasSaved {
		return batch, false, errors.New("no saved project is waiting for restart")
	}
	batch.RestartDecision = "deferred"
	if confirm {
		batch.RestartDecision = "requested"
	}
	return batch, confirm, p.save(batch)
}

func (p *ProjectCreator) restartNotAccepted(id string, owner relaypeer.Owner) {
	p.mu.Lock()
	defer p.mu.Unlock()
	batch, err := p.batch(id, owner)
	if err == nil && batch.RestartDecision == "requested" {
		batch.RestartDecision = ""
		_ = p.save(batch)
	}
}

func (p *ProjectCreator) deliverRestartPrompt(previous projectCreationBatch) {
	if !p.noticeMu.TryLock() {
		return
	}
	defer p.noticeMu.Unlock()
	p.mu.Lock()
	batch, err := p.batch(previous.ID, previous.Owner)
	if err != nil || !batch.RestartPromptEligible || batch.RestartDecision != "" || batch.RestartNotice.Sent || batch.RestartNotice.Attempts >= 5 || time.Now().Before(batch.RestartNotice.Next) {
		p.mu.Unlock()
		return
	}
	hasSaved := false
	for _, item := range batch.Items {
		hasSaved = hasSaved || item.State == "saved" && !p.runtimeReady(item.Spec.Name, item.Platform)
	}
	if !hasSaved {
		p.mu.Unlock()
		return
	}
	receipt := batch.RestartNotice
	if receipt.MessageID == "" && !receipt.FirstAttempt.IsZero() && time.Since(receipt.FirstAttempt) > 30*time.Minute {
		p.mu.Unlock()
		return
	}
	p.rm.mu.RLock()
	engine := p.rm.engines[batch.Owner.Project]
	p.rm.mu.RUnlock()
	if engine == nil {
		p.mu.Unlock()
		return
	}
	platform := engine.platformForName(batch.Owner.Platform)
	route, ok := platform.(ReplyContextReconstructor)
	if !ok {
		p.mu.Unlock()
		return
	}
	reply, err := route.ReconstructReplyCtx(batch.Owner.Session)
	if err != nil {
		p.mu.Unlock()
		return
	}
	if receipt.DeliveryID == "" {
		receipt.DeliveryID = relaytask.NewID()
	}
	if receipt.FirstAttempt.IsZero() {
		receipt.FirstAttempt = time.Now()
	}
	receipt.Attempts++
	receipt.Next = time.Now().Add(time.Duration(receipt.Attempts) * 10 * time.Second)
	batch.RestartNotice = receipt
	if p.save(batch) != nil {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	card := NewCard().Title(engine.i18n.T("project_create_title"), "blue")
	engine.creationRestartChoices(card, batch)
	ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
	defer cancel()
	if sender, ok := platform.(DurableCardSender); ok {
		receipt.MessageID, err = sender.SendOrUpdateCard(ctx, reply, receipt.MessageID, receipt.DeliveryID, card.Build())
	} else if sender, ok := platform.(CardSender); ok {
		err = sender.SendCard(ctx, reply, card.Build())
	} else {
		err = platform.Send(ctx, reply, card.Build().RenderText())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	current, loadErr := p.batch(batch.ID, batch.Owner)
	if loadErr != nil || current.RestartNotice.DeliveryID != receipt.DeliveryID {
		return
	}
	if err == nil {
		receipt.Sent = true
		receipt.Updated = time.Now()
	}
	current.RestartNotice = receipt
	if err != nil {
		slog.Warn("project creation: restart prompt delivery pending", "batch", batch.ID)
	}
	if err := p.save(current); err != nil {
		slog.Warn("project creation: cannot save restart prompt receipt", "batch", batch.ID)
	}
}
