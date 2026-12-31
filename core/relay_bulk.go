package core

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayBulkItem struct {
	Incoming  *relaypeer.BindingReview
	ID        string
	Label     string
	Snapshot  string
	Binding   *relayBindingRemoval
	Principal *RelayInstanceAdmin
	Approvals []relayBulkApproval
	Notice    *relayAccessTarget
}

type relayBulkForm struct {
	Decision                                      string
	ID, Kind, Batch, State, Action, Value, Result string
	Owner                                         relaypeer.Owner
	Revision, Page                                int
	Created                                       time.Time
	Items                                         []relayBulkItem
	Selected                                      []string
	Toggles                                       []relayBindingToggle
}

type relayBindingToggle struct {
	Before    relayBindingRemoval
	Operation string
	Denied    bool
	Disabled  bool
	Applied   bool
}

const relayBulkPageSize = 40

func (rm *RelayManager) newBulkForm(owner relaypeer.Owner, kind, batch string, items []relayBulkItem) (relayBulkForm, error) {
	f := relayBulkForm{ID: relaytask.NewID(), Kind: kind, Batch: batch, Owner: owner, Items: items, Revision: 1, State: "draft", Created: time.Now()}
	err := rm.updateManagement(func(s *relayManagementState) error {
		for id, old := range s.Forms {
			if time.Since(old.Created) > 24*time.Hour {
				delete(s.Forms, id)
			}
		}
		if len(items) > 256 || len(s.Forms) >= 256 {
			return errors.New("relay: management form limit reached")
		}
		s.Forms[f.ID] = f
		return nil
	})
	return f, err
}

func (f relayBulkForm) pageItems() []relayBulkItem {
	start := min(max(0, f.Page)*relayBulkPageSize, len(f.Items))
	return f.Items[start:min(start+relayBulkPageSize, len(f.Items))]
}

func (e *Engine) bulkCard(f relayBulkForm) *Card {
	cb := NewCard().Title(e.i18n.T(MsgKey("relay_bulk_"+f.Kind)), "blue")
	if f.State == "applied" {
		if f.Kind == "access-notify" {
			return cb.Note(e.i18n.T("relay_access_submitted")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_access"), "cmd:/relay manage access")).Build()
		}
		return cb.Note(e.i18n.T("relay_bulk_applied")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
	}
	if f.State == "preview" {
		cb.Note(e.i18n.T(MsgKey("relay_action_" + f.Action)))
		if f.Value != "" && (f.Kind != "incoming" || f.Action != "revoke") {
			label := "relay_" + f.Value
			if slices.Contains(relayBindingOperations, f.Value) {
				label = "relay_operation_" + f.Value
			}
			cb.Note(e.i18n.T(MsgKey(label)))
		}
		if f.Kind == "bindings" && f.Action == "permission" && f.Decision != "" {
			cb.Note(e.i18n.T(MsgKey("relay_decision_" + f.Decision)))
		}
		for _, item := range f.Items {
			if slices.Contains(f.Selected, item.ID) {
				cb.Markdown(item.Label)
			}
		}
		return cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage bulk-confirm "+f.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage home")).Build()
	}
	if len(f.Items) == 0 {
		return cb.Note(e.i18n.T("relay_empty")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build()
	}
	var options []CardSelectOption
	var defaults []string
	for _, item := range f.pageItems() {
		options = append(options, CardSelectOption{Text: item.Label, Value: item.ID})
		if slices.Contains(f.Selected, item.ID) {
			defaults = append(defaults, item.ID)
		}
	}
	form := CardForm{ID: f.ID + ":" + strconv.Itoa(f.Revision), StackButtons: true,
		Fields: []CardFormField{{Name: "items", Label: e.i18n.T("relay_projects"), Multi: true, Options: options, DefaultValue: strings.Join(defaults, ",")}},
		Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage bulk-preview"), Cancel: DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")}
	form.ExtraSubmits = append(form.ExtraSubmits,
		DefaultBtn(e.i18n.Tf("relay_select_scope", len(f.Items)), "cmd:/relay manage bulk-select-all"),
		DefaultBtn(e.i18n.T("relay_clear_scope"), "cmd:/relay manage bulk-clear"))
	var actions, values []string
	switch f.Kind {
	case "execution":
		actions, values = []string{"permission"}, []string{RelayFullAccess, RelayWorkspace, RelayReadOnly}
		cb.Note(e.i18n.T("relay_execution_help"))
	case "incoming":
		actions = []string{"merge", "revoke"}
		values = relayExecutionPresets(e.agent)
		cb.Note(e.i18n.T("relay_merge_help"))
	case "bindings":
		actions, values = []string{"permission", "unbind"}, relayBindingOperations
		cb.Note(e.i18n.T("relay_bulk_bindings_help"))
	case "approvals", "requests":
		actions = []string{"approve", "reject"}
		if f.Kind == "approvals" {
			form.ExtraSubmits = append(form.ExtraSubmits, PrimaryBtn(e.i18n.T("relay_approve_batch"), "cmd:/relay manage bulk-all"))
		}
	case "access":
		actions, values = []string{"grant", "revoke"}, []string{"directory", "administrator"}
		cb.Note(e.i18n.T("relay_access_help"))
	case "access-notify":
		actions = []string{"notify"}
		cb.Note(e.i18n.T("relay_access_notify_help"))
		cb.Note(e.i18n.T(MsgKey("relay_" + f.Batch)))
	}
	actionField := CardFormField{Name: "action", Label: e.i18n.T("relay_bulk_action"), Required: true, DefaultValue: f.Action}
	for _, action := range actions {
		label := MsgKey("relay_action_" + action)
		if f.Kind == "execution" {
			label = "relay_bulk_execution"
		}
		actionField.Options = append(actionField.Options, CardSelectOption{Text: e.i18n.T(label), Value: action})
	}
	if actionField.DefaultValue == "" && len(actions) > 0 {
		actionField.DefaultValue = actions[0]
	}
	if f.Kind != "access-notify" {
		form.Fields = append(form.Fields, actionField)
	}
	if len(values) > 0 {
		field := CardFormField{Name: "value", Label: e.i18n.T("relay_field_preset"), DefaultValue: f.Value, Required: true}
		switch f.Kind {
		case "bindings":
			field.Label = e.i18n.T("relay_single_operation")
		case "access":
			field.Label = e.i18n.T("relay_access_role")
		}
		for _, value := range values {
			label := "relay_" + value
			if f.Kind == "bindings" {
				label = "relay_operation_" + value
			}
			field.Options = append(field.Options, CardSelectOption{Text: e.i18n.T(MsgKey(label)), Value: value})
		}
		if field.DefaultValue == "" {
			field.DefaultValue = values[0]
		}
		form.Fields = append(form.Fields, field)
	}
	if f.Kind == "bindings" {
		decision := f.Decision
		if decision == "" {
			decision = "allow"
		}
		form.Fields = append(form.Fields, CardFormField{Name: "decision", Label: e.i18n.T("relay_permission_decision"), DefaultValue: decision, Options: []CardSelectOption{{Text: e.i18n.T("relay_decision_allow"), Value: "allow"}, {Text: e.i18n.T("relay_decision_deny"), Value: "deny"}}})
	}
	if f.Page > 0 {
		form.ExtraSubmits = append(form.ExtraSubmits, DefaultBtn(e.i18n.T("relay_save_previous"), "cmd:/relay manage bulk-previous"))
	}
	if (f.Page+1)*relayBulkPageSize < len(f.Items) {
		form.ExtraSubmits = append(form.ExtraSubmits, DefaultBtn(e.i18n.T("relay_save_next"), "cmd:/relay manage bulk-next"))
	}
	cb.Note(e.i18n.Tf("relay_selection_summary", len(f.Selected), f.Page+1, max(1, (len(f.Items)+relayBulkPageSize-1)/relayBulkPageSize)))
	return cb.Form(form).Build()
}

func (rm *RelayManager) saveBulkForm(owner relaypeer.Owner, sub *CardFormSubmission, action string) (relayBulkForm, error) {
	var saved relayBulkForm
	if sub == nil {
		return saved, errors.New("relay: management form required")
	}
	parts := strings.Split(sub.ID, ":")
	if len(parts) != 2 {
		return saved, errors.New("relay: invalid management form")
	}
	revision, err := strconv.Atoi(parts[1])
	if err != nil {
		return saved, err
	}
	err = rm.updateManagement(func(s *relayManagementState) error {
		f, ok := s.Forms[parts[0]]
		if !ok || f.Owner != owner || f.Revision != revision || f.State != "draft" || time.Since(f.Created) > 30*time.Minute {
			return errors.New("relay: stale management form")
		}
		offered := f.pageItems()
		f.Selected = slices.DeleteFunc(f.Selected, func(id string) bool {
			return slices.ContainsFunc(offered, func(i relayBulkItem) bool { return i.ID == id })
		})
		for _, id := range strings.Split(sub.Values["items"], ",") {
			if id == "" {
				continue
			}
			if !slices.ContainsFunc(offered, func(i relayBulkItem) bool { return i.ID == id }) {
				return errors.New("relay: selected item was not offered")
			}
			if !slices.Contains(f.Selected, id) {
				f.Selected = append(f.Selected, id)
			}
		}
		f.Action, f.Value = sub.Values["action"], sub.Values["value"]
		if f.Kind == "access-notify" {
			f.Action, f.Value = "notify", f.Batch
		}
		if f.Kind == "bindings" {
			f.Decision = sub.Values["decision"]
			if f.Decision == "" {
				f.Decision = "allow"
			}
		}
		if f.Kind == "incoming" && f.Action == "revoke" {
			f.Value = ""
		}
		valid := f.Kind == "bindings" && slices.Contains([]string{"permission", "unbind"}, f.Action) && (slices.Contains([]string{RelayFullAccess, "blocked"}, f.Value) || slices.Contains(relayBindingOperations, f.Value)) && slices.Contains([]string{"allow", "deny"}, f.Decision) ||
			f.Kind == "incoming" && f.Action == "revoke" ||
			(f.Kind == "execution" && f.Action == "permission" || f.Kind == "incoming" && f.Action == "merge") && slices.Contains([]string{RelayReadOnly, RelayWorkspace, RelayFullAccess}, f.Value) ||
			(f.Kind == "approvals" || f.Kind == "requests") && slices.Contains([]string{"approve", "reject"}, f.Action) ||
			f.Kind == "access" && slices.Contains([]string{"grant", "revoke"}, f.Action) && slices.Contains([]string{"directory", "administrator"}, f.Value) ||
			f.Kind == "access-notify" && f.Action == "notify" && slices.Contains([]string{"directory", "administrator"}, f.Value)
		if !valid {
			return errors.New("relay: invalid management action")
		}
		switch action {
		case "bulk-select-all":
			f.Selected = nil
			for _, item := range f.Items {
				f.Selected = append(f.Selected, item.ID)
			}
		case "bulk-clear":
			f.Selected = nil
		case "bulk-next":
			f.Page = min(f.Page+1, max(0, (len(f.Items)-1)/relayBulkPageSize))
		case "bulk-previous":
			f.Page = max(0, f.Page-1)
		case "bulk-all":
			if f.Kind != "approvals" {
				return errors.New("relay: batch approval form required")
			}
			f.Selected, f.Action = nil, "approve"
			for _, item := range f.Items {
				f.Selected = append(f.Selected, item.ID)
			}
			f.State = "preview"
		case "bulk-preview":
			f.State = "preview"
		default:
			return errors.New("relay: unknown management form action")
		}
		if f.State == "preview" && len(f.Selected) == 0 {
			if f.Kind == "access-notify" {
				return errors.New("relay: select an approval notification project")
			}
			return errors.New("relay: select at least one project")
		}
		f.Revision++
		s.Forms[f.ID], saved = f, f
		return nil
	})
	return saved, err
}

func (rm *RelayManager) bulkBindingBatch(f relayBulkForm) (relayBindingBatch, error) {
	current := rm.selectionBindings(f.Owner)
	var selected []relayProjectRef
	var removals []relayBindingRemoval
	for _, item := range f.Items {
		if !slices.Contains(f.Selected, item.ID) {
			continue
		}
		if item.Binding == nil || !slices.ContainsFunc(current, func(b relayBindingRemoval) bool { return bindingValueSnapshot(b) == item.Snapshot }) {
			return relayBindingBatch{}, errors.New("relay: binding changed; reopen project bindings")
		}
		b := *item.Binding
		if f.Kind == "execution" {
			selected = append(selected, b.Target)
			continue
		}
		if f.Action == "unbind" {
			removals = append(removals, b)
			continue
		}
		if slices.Contains(relayBindingOperations, f.Value) {
			f.Toggles = append(f.Toggles, relayBindingToggle{Before: b, Operation: f.Value, Denied: f.Decision == "deny"})
			continue
		}
		preset := ""
		if b.Local != nil {
			preset = b.Local.Preset
		} else {
			preset = b.Remote.Preset
		}
		if f.Value == "blocked" || preset == RelayFullAccess || preset == "" {
			f.Toggles = append(f.Toggles, relayBindingToggle{Before: b, Disabled: f.Value == "blocked"})
		} else {
			selected = append(selected, b.Target)
		}
	}
	if len(selected) == 0 && len(removals) == 0 && len(f.Toggles) == 0 {
		return relayBindingBatch{}, errors.New("relay: no selected bindings")
	}
	preset := RelayFullAccess
	if f.Kind == "execution" {
		preset = f.Value
	}
	return rm.createBindingBatchRetaining(f.Owner, selected, "forward", preset, nil, removals, nil, f)
}

func (rm *RelayManager) applyBindingToggles(batch *relayBindingBatch) error {
	key := relaySourceKey(batch.Owner.Project, batch.Owner.Session)
	for i, toggle := range batch.Toggles {
		if toggle.Applied {
			continue
		}
		b := toggle.Before
		var err error
		if b.Local != nil {
			err = rm.updateLive(func(s *relayLiveState) error {
				current, ok := s.Links[key][b.Key]
				if !ok || current != *b.Local && current.ChangeID != batch.ID {
					return errors.New("relay: binding changed after preview")
				}
				if toggle.Operation != "" {
					current.DeniedOperations = setOperationDenied(current.DeniedOperations, toggle.Operation, toggle.Denied)
					if toggle.Operation == "submit" && !toggle.Denied {
						current.Disabled = false
					}
				} else {
					current.Disabled = toggle.Disabled
				}
				current.ChangeID = batch.ID
				s.Links[key][b.Key] = current
				return nil
			})
		} else {
			rm.peersMu.Lock()
			next := rm.copyRemoteLocked()
			current, ok := next.Bindings[key][b.Key]
			if !ok || current != *b.Remote && current.ChangeID != batch.ID {
				err = errors.New("relay: binding changed after preview")
			} else {
				if toggle.Operation != "" {
					current.DeniedOperations = setOperationDenied(current.DeniedOperations, toggle.Operation, toggle.Denied)
					if toggle.Operation == "submit" && !toggle.Denied {
						current.Disabled = false
					}
				} else {
					current.Disabled = toggle.Disabled
				}
				current.ChangeID = batch.ID
				next.Bindings[key][b.Key] = current
				err = rm.saveRemoteLocked(next)
			}
			rm.peersMu.Unlock()
		}
		if err != nil {
			return err
		}
		batch.Toggles[i].Applied = true
	}
	return nil
}

func (e *Engine) approvalBatchForm(owner relaypeer.Owner, batch string) (*Card, error) {
	state, err := e.relayManager.managementSnapshot()
	if err != nil {
		return nil, err
	}
	items := e.approvalItems(owner, state, batch)
	f, err := e.relayManager.newBulkForm(owner, "approvals", batch, items)
	return e.bulkCard(f), err
}

func (e *Engine) confirmBulk(owner relaypeer.Owner, id string) (*Card, error) {
	rm := e.relayManager
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return nil, err
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	f, ok := state.Forms[id]
	if !ok || f.Owner != owner || time.Since(f.Created) > 30*time.Minute {
		return nil, errors.New("relay: stale management form")
	}
	if f.State == "applied" {
		return e.bulkCard(f), nil
	}
	if f.State != "preview" {
		return nil, errors.New("relay: preview before confirming")
	}
	if f.Kind == "incoming" {
		err = e.applyIncomingBindings(f)
	} else if f.Kind == "access" || f.Kind == "requests" {
		err = rm.applyAccessForm(f)
	} else if f.Kind == "access-notify" {
		var targets []relayAccessTarget
		for _, item := range f.Items {
			if !slices.Contains(f.Selected, item.ID) {
				continue
			}
			if item.Notice == nil || item.Snapshot != bindingValueSnapshot(*item.Notice) {
				return nil, errors.New("relay: invalid approval notification project")
			}
			targets = append(targets, *item.Notice)
		}
		err = rm.createAccessRequest(owner, f.Batch, f.ID, targets)
	} else if f.Kind == "approvals" {
		for _, item := range f.Items {
			if !slices.Contains(f.Selected, item.ID) {
				continue
			}
			approvals := item.Approvals
			if len(approvals) == 0 {
				approvals = []relayBulkApproval{{ID: item.ID, Snapshot: item.Snapshot}}
			}
			for _, approval := range approvals {
				current, loadErr := rm.managementSnapshot()
				if loadErr != nil {
					return nil, loadErr
				}
				edge, exists := current.Edges[approval.ID]
				if !exists || f.Batch != "" && edge.Intent.Batch != f.Batch || bindingValueSnapshot(edge.Intent) != approval.Snapshot {
					return nil, errors.New("relay: approval changed; reopen the approval list")
				}
				if managedEdgeTerminal(edge.State) {
					continue
				}
				if err = rm.approveBindingEdge(approval.ID, owner, f.Action == "approve"); err != nil {
					return nil, fmt.Errorf("relay: partially processed; remaining approvals are preserved: %w", err)
				}
			}
		}
	} else {
		return nil, errors.New("relay: invalid confirmation kind")
	}
	if err != nil {
		return nil, err
	}
	f.State = "applied"
	err = rm.updateManagement(func(s *relayManagementState) error { s.Forms[id] = f; return nil })
	return e.bulkCard(f), err
}
