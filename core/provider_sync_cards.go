package core

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/providersync"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const providerSyncPreviewStep providerManageStep = "sync-preview"

func (e *Engine) previewProviderSync(p Platform, msg *Message, scope providerImportScope) {
	rm := e.relayManager
	if rm == nil || rm.ensurePeers() != nil || e.peerAuthority(p, msg) != nil || !rm.instanceAuthority(e.peerOwner(msg)) {
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_authority"))
		return
	}
	e.providerTransferMu.Lock()
	state, ok := e.validateProviderManageStateLocked(scope, msg.Form, providerManageStepEditForm)
	if !ok || state.snapshot == nil || e.providerSync == nil || e.providerSync.Prepare == nil {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	baseURL, key, invalid := validateProviderManageEdit(msg.Form.Values)
	if invalid != "" {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(invalid))
		return
	}
	request := ProviderEditRequest{Name: state.target, BaseURL: baseURL, APIKey: key, ExpectedRevision: state.snapshot.Revision}
	query, err := e.providerSync.Prepare(request, relaytask.NewID())
	if err != nil {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_prepare_failed"))
		return
	}
	if msg.Form.Values["sync"] == "pick" {
		query.Mode, query.AgentType, query.Count = providersync.Edit, state.snapshot.AgentType, 1
	}
	state.step = "sync-building"
	e.providerManageForms[scope] = state
	e.providerTransferMu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 8*time.Second)
	batch, err := rm.prepareProviderSync(ctx, e.peerOwner(msg), query)
	cancel()
	e.providerTransferMu.Lock()
	current := e.providerManageForms[scope]
	if current.id != state.id || current.step != "sync-building" {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	if err != nil {
		state.step = providerManageStepEditForm
		e.providerManageForms[scope] = state
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_prepare_failed"))
		return
	}
	state.id, state.step, state.syncID, state.syncKey = rand.Text(), providerSyncPreviewStep, batch.ID, key
	state.expires = batch.Expires
	if query.Mode == providersync.Edit {
		state.step = "push-select"
		state.push = buildPushForm(batch, nil, "pick")
		e.providerManageForms[scope] = state
		card := e.renderPush(state)
		e.providerTransferMu.Unlock()
		e.replyWithCard(p, msg.ReplyCtx, card)
		return
	}
	e.providerManageForms[scope] = state
	e.providerTransferMu.Unlock()
	e.replyWithCard(p, msg.ReplyCtx, e.providerSyncCard(batch, state.id, 0))
}

func (e *Engine) confirmProviderSync(p Platform, msg *Message, scope providerImportScope) {
	rm := e.relayManager
	if rm == nil || e.peerAuthority(p, msg) != nil || !rm.instanceAuthority(e.peerOwner(msg)) {
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_authority"))
		return
	}
	e.providerTransferMu.Lock()
	state, ok := e.validateProviderManageStateLocked(scope, msg.Form, providerSyncPreviewStep)
	if !ok {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	delete(e.providerManageForms, scope)
	e.providerTransferMu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 90*time.Second)
	defer cancel()
	batch, err := rm.commitProviderSync(ctx, state.syncID, e.peerOwner(msg), state.syncKey)
	state.syncKey = ""
	if err != nil {
		// A storage/transport error can follow an applied change. Keep the exact
		// receipt link; never report a rollback or repeat this batch implicitly.
		card := NewCard().Title(e.i18n.T("provider_sync_title"), "orange").Markdown(e.i18n.T("provider_sync_unknown")).
			ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/provider manage sync-status "+state.syncID)).Build()
		e.replyWithCard(p, msg.ReplyCtx, card)
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, e.providerSyncCard(batch, "", 0))
}

func (e *Engine) showProviderSync(p Platform, msg *Message, scope providerImportScope, args []string) {
	if len(args) < 2 || len(args) > 3 || e.relayManager == nil || e.peerAuthority(p, msg) != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	page := 0
	if len(args) == 3 {
		page, _ = strconv.Atoi(args[2])
	}
	formID := ""
	if args[0] == "sync-preview" {
		e.providerTransferMu.Lock()
		state := e.providerManageForms[scope]
		if state.syncID == args[1] && state.step == providerSyncPreviewStep && time.Now().Before(state.expires) {
			formID = state.id
		}
		e.providerTransferMu.Unlock()
		if formID == "" {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
			return
		}
	}
	ctx, cancel := context.WithTimeout(e.ctx, 8*time.Second)
	defer cancel()
	batch, err := e.relayManager.refreshProviderSync(ctx, args[1], e.peerOwner(msg))
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, e.providerSyncCard(batch, formID, page))
}

func (e *Engine) providerSyncCard(batch providerSyncBatch, formID string, page int) *Card {
	if batch.Query.Mode != "" {
		return e.pushReport(batch, page)
	}
	cb := NewCard().Title(e.i18n.T("provider_sync_title"), "blue").Markdown(e.i18n.T("provider_sync_help"))
	cb.Markdown(batch.Query.URL + " → " + batch.Query.NewURL)
	keyStatus := MsgProviderManageEditKeyKept
	if batch.Query.ChangeKey {
		keyStatus = MsgProviderManageEditKeyUpdated
	}
	cb.Note(e.i18n.T(keyStatus))
	var rows []string
	var count, applied int
	for _, target := range batch.Targets {
		if len(target.Results) == 0 || target.State != "ready" && target.State != "complete" {
			rows = append(rows, target.Alias+" · "+e.i18n.T(MsgKey("provider_sync_"+target.State)))
		}
		for _, result := range target.Results {
			count += len(result.Names)
			if result.State == "applied" {
				applied += len(result.Names)
			}
			rows = append(rows, target.Alias+" / "+result.Project+" · "+strings.Join(result.Names, ", ")+" · "+e.i18n.T(MsgKey("provider_sync_"+result.State)))
		}
	}
	cb.Markdown(e.i18n.Tf("provider_sync_summary", len(batch.Targets), count, applied))
	const pageSize = 12
	pages := max(1, (len(rows)+pageSize-1)/pageSize)
	page = max(0, min(page, pages-1))
	for _, row := range rows[page*pageSize : min((page+1)*pageSize, len(rows))] {
		cb.Markdown(row)
	}
	for _, target := range batch.Targets {
		if target.State == "permission_required" {
			cb.Note(e.i18n.Tf("provider_sync_permission_help", target.Alias, e.relayManager.peers.Alias()))
		}
	}
	command := "sync-status"
	if formID != "" && batch.State == "preview" {
		command = "sync-preview"
		cb.Note(e.i18n.T("provider_sync_confirm_help")).Form(CardForm{ID: formID, StackButtons: true,
			Submit: PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/provider manage sync-confirm"),
			Cancel: DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/provider manage cancel")})
	}
	for _, next := range []int{page - 1, page + 1} {
		if next < 0 || next >= pages {
			continue
		}
		label := "relay_next"
		if next < page {
			label = "relay_previous"
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgKey(label)), fmt.Sprintf("cmd:/provider manage %s %s %d", command, batch.ID, next)))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), fmt.Sprintf("cmd:/provider manage %s %s %d", command, batch.ID, page))).Build()
}
