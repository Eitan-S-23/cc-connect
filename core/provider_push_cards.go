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

const pushPageSize = 16

type pushRow struct {
	dest  pushDestination
	label string
}

type providerPushForm struct {
	batch    providerSyncBatch
	rows     []pushRow
	selected map[pushDestination]bool
	page     int
	newForm  *CardFormSubmission
}

func (e *Engine) pushBundle(mode string, form *CardFormSubmission) ([]byte, int, MsgKey) {
	var data []byte
	var err error
	count := 1
	if mode == providersync.Create {
		if form == nil || e.providerSync == nil || e.providerSync.Pack == nil {
			return nil, 0, MsgProviderFormExpired
		}
		v, invalid := validateProviderForm(form.Values)
		if invalid != "" {
			return nil, 0, invalid
		}
		data, err = e.providerSync.Pack(v)
	} else if e.providerExportFunc != nil {
		data, count, err = e.providerExportFunc()
	} else {
		return nil, 0, MsgProviderManageUnavailable
	}
	if err != nil {
		return nil, 0, MsgProviderManageLoadFailed
	}
	if count == 0 {
		return nil, 0, MsgProviderManageEmpty
	}
	data, err = compactProviderBundle(data)
	if err != nil {
		return nil, 0, "provider_push_large"
	}
	return data, count, ""
}

func (e *Engine) pushAuthorized(p Platform, msg *Message) bool {
	rm := e.relayManager
	return rm != nil && !e.isProviderCommandDisabledFor(msg.UserID) && e.peerAuthority(p, msg) == nil && rm.ensurePeers() == nil && rm.instanceAuthority(e.peerOwner(msg))
}

func (e *Engine) openPush(p Platform, msg *Message, scope providerImportScope, action, choice string) {
	if !e.pushAuthorized(p, msg) {
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_authority"))
		return
	}
	mode := providersync.Merge
	var form *CardFormSubmission
	if action == "push-force" {
		mode = providersync.Replace
	}
	if action == "create" {
		mode = providersync.Create
		form = msg.Form
	}
	e.providerTransferMu.Lock()
	if mode == providersync.Create {
		cur := e.providerForms[scope]
		if form == nil || form.ID != cur.id || time.Now().After(cur.expires) {
			e.providerTransferMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderFormExpired))
			return
		}
	}
	data, count, invalid := e.pushBundle(mode, form)
	cb := e.providerManage
	e.providerTransferMu.Unlock()
	if invalid != "" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(invalid))
		return
	}
	if cb == nil || cb.inspect == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageUnavailable))
		return
	}
	snap, err := cb.inspect()
	if err != nil || snap == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageLoadFailed))
		return
	}
	q := providersync.Query{Salt: relaytask.NewID(), AgentType: snap.AgentType, Mode: mode, Count: count}
	q.Digest = pushDigest(q, data)
	ctx, cancel := context.WithTimeout(e.ctx, 8*time.Second)
	defer cancel()
	batch, err := e.relayManager.prepareProviderSync(ctx, e.peerOwner(msg), q)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_prepare_failed"))
		return
	}
	f := buildPushForm(batch, form, choice)
	state := providerManageFormState{id: rand.Text(), step: "push-select", syncID: batch.ID, expires: batch.Expires, push: f}
	if len(f.selected) > 0 {
		state.step = "push-confirm"
	}
	card := e.renderPush(state)
	e.storeProviderManageState(scope, state)
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func buildPushForm(batch providerSyncBatch, form *CardFormSubmission, choice string) *providerPushForm {
	f := &providerPushForm{batch: batch, newForm: form, selected: make(map[pushDestination]bool)}
	for i, t := range batch.Targets {
		if t.State != "ready" {
			continue
		}
		for _, r := range t.Results {
			if r.State != "ready" {
				continue
			}
			dest := pushDestination{t.Node, r.Project}
			label := fmt.Sprintf("%s / %s (%d)", t.Alias, r.Project, r.Existing)
			if batch.Query.Mode == providersync.Edit {
				label = t.Alias + " / " + r.Project + " · " + strings.Join(r.Names, ", ")
			}
			f.rows = append(f.rows, pushRow{dest, label})
			if choice != "pick" && (choice != "instance" || i == 0) {
				f.selected[dest] = true
			}
		}
	}
	return f
}

func (f *providerPushForm) shown(confirm bool) []pushRow {
	if !confirm {
		return f.rows
	}
	var rows []pushRow
	for _, row := range f.rows {
		if f.selected[row.dest] {
			rows = append(rows, row)
		}
	}
	return rows
}

func (f *providerPushForm) update(action, raw string) bool {
	start := f.page * pushPageSize
	end := min(start+pushPageSize, len(f.rows))
	if start < 0 || start > end {
		return false
	}
	pick := map[int]bool{}
	if raw != "" {
		for _, s := range strings.Split(raw, ",") {
			i, err := strconv.Atoi(s)
			if err != nil || i < start || i >= end || pick[i] {
				return false
			}
			pick[i] = true
		}
	}
	if action == "push-preview" && len(pick) == 0 && len(f.selected) == 0 {
		return false
	}
	for i := start; i < end; i++ {
		dest := f.rows[i].dest
		delete(f.selected, dest)
		if pick[i] {
			f.selected[dest] = true
		}
	}
	switch action {
	case "push-next":
		f.page++
	case "push-prev":
		f.page--
	case "push-all":
		for _, r := range f.rows {
			f.selected[r.dest] = true
		}
	case "push-clear":
		clear(f.selected)
	case "push-node":
		for i := range pick {
			for _, r := range f.rows {
				if r.dest.node == f.rows[i].dest.node {
					f.selected[r.dest] = true
				}
			}
		}
	}
	f.page = max(0, min(f.page, (len(f.rows)-1)/pushPageSize))
	return action != "push-preview" || len(f.selected) > 0
}

func (e *Engine) advancePush(p Platform, msg *Message, scope providerImportScope, action string) {
	if !e.pushAuthorized(p, msg) {
		e.reply(p, msg.ReplyCtx, e.i18n.T("provider_sync_authority"))
		return
	}
	e.providerTransferMu.Lock()
	state, ok := e.validateProviderManageStateLocked(scope, msg.Form, "")
	f := state.push
	confirm := state.step == "push-confirm"
	if !ok || f == nil || confirm != (action == "push-back" || action == "push-confirm" || action == "push-page") {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageExpired))
		return
	}
	if action == "push-confirm" {
		delete(e.providerManageForms, scope)
		var data []byte
		var count int
		var invalid MsgKey
		if f.batch.Query.IsBundle() {
			data, count, invalid = e.pushBundle(f.batch.Query.Mode, f.newForm)
		}
		e.providerTransferMu.Unlock()
		if invalid != "" || f.batch.Query.IsBundle() && (count != f.batch.Query.Count || pushDigest(f.batch.Query, data) != f.batch.Query.Digest) {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageStaleSnapshot))
			return
		}
		if f.newForm != nil {
			if feedback := e.submitProviderForm(scope, f.newForm, "submit"); feedback != "" {
				e.reply(p, msg.ReplyCtx, e.i18n.T(feedback))
				return
			}
		}
		ctx, cancel := context.WithTimeout(e.ctx, 90*time.Second)
		defer cancel()
		batch, err := e.relayManager.commitProviderBatch(ctx, state.syncID, e.peerOwner(msg), state.syncKey, &providerPushCommit{data: data, selected: f.selected})
		if err != nil {
			e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T("provider_sync_title"), "orange").Markdown(e.i18n.T("provider_sync_unknown")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/provider manage sync-status "+state.syncID)).Build())
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.pushReport(batch, 0))
		return
	}
	switch action {
	case "push-back":
		state.step = "push-select"
		f.page = 0
	case "push-page":
		f.page = (f.page + 1) % max(1, (len(f.selected)+pushPageSize-1)/pushPageSize)
	default:
		if !f.update(action, msg.Form.Values["projects"]) {
			e.providerTransferMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNativeFormInvalid))
			return
		}
		if action == "push-preview" {
			state.step = "push-confirm"
			f.page = 0
		}
	}
	state.id = rand.Text()
	e.providerManageForms[scope] = state
	card := e.renderPush(state)
	e.providerTransferMu.Unlock()
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func (e *Engine) renderPush(state providerManageFormState) *Card {
	f := state.push
	confirm := state.step == "push-confirm"
	rows := f.shown(confirm)
	start := f.page * pushPageSize
	end := min(len(rows), start+pushPageSize)
	q := f.batch.Query
	title := e.i18n.T(MsgKey("provider_push_" + q.Mode))
	color := "blue"
	if q.Mode == providersync.Replace {
		color = "red"
	}
	cb := NewCard().Title(title, color).Markdown(e.i18n.Tf("provider_push_summary", e.name, q.AgentType, q.Count, len(f.selected), len(f.rows)))
	switch q.Mode {
	case providersync.Replace:
		cb.Markdown(e.i18n.T("provider_push_warn"))
	case providersync.Edit:
		cb.Markdown(e.i18n.T("provider_sync_help"))
	default:
		cb.Note(e.i18n.T("provider_push_skip"))
	}
	if f.newForm != nil {
		cb.Markdown(e.i18n.Tf("provider_push_new", f.newForm.Values["name"]))
	}
	if q.Mode == providersync.Edit {
		key := MsgProviderManageEditKeyKept
		if q.ChangeKey {
			key = MsgProviderManageEditKeyUpdated
		}
		cb.Markdown(q.URL + " → " + q.NewURL).Note(e.i18n.T(key))
	}
	var notes []string
	for _, t := range f.batch.Targets {
		if t.State != "ready" && t.State != "none" {
			notes = append(notes, t.Alias+" · "+e.i18n.T(MsgKey("provider_sync_"+t.State)))
			if t.State == "permission_required" {
				notes = append(notes, e.providerGrantHelp(t, q.IsBundle()))
			}
		}
		for _, r := range t.Results {
			if r.State != "ready" {
				notes = append(notes, t.Alias+" / "+r.Project+" · "+e.i18n.T("provider_sync_unsupported"))
			}
		}
	}
	if len(notes) > 0 && q.Mode == providersync.Edit {
		cb.Markdown(strings.Join(notes, "\n"))
	} else if len(notes) > 0 {
		cb.Markdown(strings.Join(notes, "\n")).Note(e.i18n.T("provider_push_permissions"))
	}
	if len(rows) > pushPageSize {
		cb.Note(fmt.Sprintf("%d / %d", f.page+1, (len(rows)+pushPageSize-1)/pushPageSize))
	}
	form := CardForm{ID: state.id, StackButtons: true, Cancel: DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/provider manage cancel")}
	btn := func(key MsgKey, action string) CardButton {
		return DefaultBtn(e.i18n.T(key), "cmd:/provider manage push-"+action)
	}
	if confirm {
		var labels []string
		for _, r := range rows[start:end] {
			labels = append(labels, r.label)
		}
		cb.Markdown(strings.Join(labels, "\n"))
		form.Submit = PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/provider manage push-confirm")
		if q.Mode == providersync.Replace {
			form.Submit = DangerBtn(title, "cmd:/provider manage push-confirm")
		}
		if len(rows) > pushPageSize {
			form.ExtraSubmits = append(form.ExtraSubmits, btn("relay_next", "page"))
		}
		form.ExtraSubmits = append(form.ExtraSubmits, btn("provider_push_pick", "back"))
	} else {
		field := CardFormField{Name: "projects", Multi: true, Label: e.i18n.T("provider_push_pick")}
		var defaults []string
		for i := start; i < end; i++ {
			field.Options = append(field.Options, CardSelectOption{Text: rows[i].label, Value: strconv.Itoa(i)})
			if f.selected[rows[i].dest] {
				defaults = append(defaults, strconv.Itoa(i))
			}
		}
		field.DefaultValue = strings.Join(defaults, ",")
		if len(rows) > 0 {
			form.Fields = []CardFormField{field}
		}
		form.Submit = PrimaryBtn(e.i18n.T(MsgProviderManagePreviewButton), "cmd:/provider manage push-preview")
		form.Submit.Disabled = len(rows) == 0
		if start > 0 {
			form.ExtraSubmits = append(form.ExtraSubmits, btn("relay_previous", "prev"))
		}
		if end < len(rows) {
			form.ExtraSubmits = append(form.ExtraSubmits, btn("relay_next", "next"))
		}
		if len(rows) > 0 {
			form.ExtraSubmits = append(form.ExtraSubmits, btn("provider_push_node", "node"), btn("provider_push_all", "all"), btn("provider_push_clear", "clear"))
		}
	}
	return cb.Form(form).Build()
}

func (e *Engine) pushReport(b providerSyncBatch, page int) *Card {
	var rows []string
	applied := 0
	for _, t := range b.Targets {
		for _, r := range t.Results {
			status := r.State
			if status == "ready" {
				status = "unknown"
			}
			label := e.i18n.T(MsgKey("provider_sync_" + status))
			if status == "applied" {
				applied++
				label = e.i18n.Tf("provider_push_result", r.Added, r.Skipped)
			}
			rows = append(rows, t.Alias+" / "+r.Project+" · "+label)
		}
	}
	page = max(0, min(page, (len(rows)-1)/pushPageSize))
	color := "green"
	if applied != len(rows) || len(rows) == 0 {
		color = "orange"
	}
	cb := NewCard().Title(e.i18n.T(MsgKey("provider_push_"+b.Query.Mode)), color).Markdown(e.i18n.Tf("provider_push_done", applied, len(rows)))
	if b.Query.Mode == providersync.Create && b.State != "preview" {
		cb.Note(e.i18n.T(MsgProviderFormSaved))
	}
	if len(rows) > 0 {
		cb.Markdown(strings.Join(rows[page*pushPageSize:min(len(rows), (page+1)*pushPageSize)], "\n"))
	}
	for _, offset := range []int{-1, 1, 0} {
		next := page + offset
		if next < 0 || offset != 0 && next*pushPageSize >= len(rows) {
			continue
		}
		key := map[int]MsgKey{-1: "relay_previous", 1: "relay_next", 0: "relay_refresh"}[offset]
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(key), fmt.Sprintf("cmd:/provider manage sync-status %s %d", b.ID, next)))
	}
	return cb.Build()
}
