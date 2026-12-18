package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type steerDraft struct {
	replacements                         map[string]steerTarget
	replacement                          steerTarget
	batch                                bool
	owner                                relaypeer.Owner
	conversation, mode, text, ref, state string
	targets                              []steerTarget
	results                              []string
	expires                              time.Time
}

func (e *Engine) steerLabel(target steerTarget) string {
	return e.projectRefLabel(target.Ref) + " · " + target.Task[:min(8, len(target.Task))]
}

func (e *Engine) ownedRelayTasks(owner relaypeer.Owner) ([]relaytask.Task, error) {
	rm := e.relayManager
	tasks, err := rm.tasks.List()
	if err != nil {
		return nil, err
	}
	var active, done []relaytask.Task
	for i := len(tasks) - 1; i >= 0; i-- {
		t := tasks[i]
		r := t.SourceRoute
		if r.Session != owner.Session || r.User != owner.User || r.Platform != owner.Platform || t.SourceNode != rm.tasks.Node {
			continue
		}
		if _, err := rm.QueryTask(owner.Project, owner.Session, t.ID); err != nil {
			continue
		}
		if t.Terminal() {
			done = append(done, t)
		} else {
			active = append(active, t)
		}
	}
	return append(active, done...), nil
}

func (e *Engine) steerForm(owner relaypeer.Owner, args []string) (*Card, error) {
	rm := e.relayManager
	tasks, err := e.ownedRelayTasks(owner)
	if err != nil {
		return nil, err
	}
	d := steerDraft{owner: owner, conversation: rm.followupConversation(owner), state: "draft", expires: time.Now().Add(15 * time.Minute)}
	if d.conversation == "" {
		return nil, errSteerStale
	}
	b := NewCard().Title(e.i18n.T("relay_steer"), "blue")
	f := CardForm{ID: relaytask.NewID(), StackButtons: true, Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage steer-preview"), Cancel: DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")}
	var options []CardSelectOption
	for i := range tasks {
		t := &tasks[i]
		if len(args) > 1 && t.ID != args[1] {
			continue
		}
		if args[0] == "task-reassign" {
			if len(args) != 2 || !canReassign(t) {
				return nil, errSteerStale
			}
			d.mode = "reassign"
		} else if t.State != "running" {
			continue
		}
		dest, ok := rm.followupTarget(owner, t)
		if !ok {
			continue
		}
		if args[0] == "task-answer" {
			if len(args) != 2 || t.Question == "" || t.QuestionID == "" {
				return nil, errSteerStale
			}
			d.mode, d.ref = "answer", t.QuestionID
			b.Title(e.i18n.T("relay_mode_answer"), "blue").Note(t.Question)
		}
		d.targets = append(d.targets, dest)
		options = append(options, CardSelectOption{Text: e.steerLabel(dest), Value: t.ID})
	}
	if len(options) == 0 {
		return b.Note(e.i18n.T("relay_no_workers")).ButtonsEqual(f.Cancel).Build(), nil
	}
	if d.mode == "reassign" {
		b.Title(e.i18n.T("relay_mode_reassign"), "orange")
		d.replacements = rm.replacementWorkers(owner, d.targets[0].Ref)
		choices := CardFormField{Name: "replacement", Label: e.i18n.T("relay_projects"), Required: true}
		for value, target := range d.replacements {
			choices.Options = append(choices.Options, CardSelectOption{Text: e.projectRefLabel(target.Ref), Value: value})
		}
		slices.SortFunc(choices.Options, func(a, b CardSelectOption) int { return strings.Compare(a.Text, b.Text) })
		if len(choices.Options) == 0 {
			return b.Note(e.i18n.T("relay_bind_first")).ButtonsEqual(f.Cancel).Build(), nil
		}
		f.Fields = append(f.Fields, choices)
	}
	if len(args) > 1 {
		b.Note(options[0].Text)
	} else {
		d.batch = true
		f.Fields = append(f.Fields, CardFormField{Name: "targets", Label: e.i18n.T("relay_workers"), Multi: true, Options: options, Required: true})
	}
	if d.mode == "" {
		b.Note(e.i18n.T("relay_mode_help"))
		mode := CardFormField{Name: "mode", Label: e.i18n.T("relay_method"), Required: true, DefaultValue: "auto"}
		for _, v := range []string{"auto", "live", "queue"} {
			mode.Options = append(mode.Options, CardSelectOption{Text: e.i18n.T(MsgKey("relay_mode_" + v)), Value: v})
		}
		f.Fields = append(f.Fields, mode)
	}
	f.Fields = append(f.Fields, CardFormField{Name: "message", Label: e.i18n.T("relay_task_message"), Required: true, MaxLength: 1000})
	if err := rm.saveSteerDraft(f.ID, d); err != nil {
		return nil, err
	}
	return b.Form(f).Build(), nil
}

func (rm *RelayManager) saveSteerDraft(id string, d steerDraft) error {
	q := &rm.followups
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.drafts == nil {
		q.drafts = make(map[string]steerDraft)
	}
	for k, v := range q.drafts {
		if time.Now().After(v.expires) {
			delete(q.drafts, k)
		}
	}
	if len(q.drafts) >= 256 {
		return errSteerStale
	}
	q.drafts[id] = d
	return nil
}

func (e *Engine) previewSteer(owner relaypeer.Owner, form *CardFormSubmission) (*Card, error) {
	if form == nil {
		return nil, errSteerStale
	}
	q := &e.relayManager.followups
	q.mu.Lock()
	d, ok := q.drafts[form.ID]
	q.mu.Unlock()
	if !ok || d.owner != owner || time.Now().After(d.expires) {
		return nil, errSteerStale
	}
	switch d.state {
	case "draft":
		d.text = strings.TrimSpace(form.Values["message"])
		if d.text == "" || utf8.RuneCountInString(d.text) > 1000 || len(d.text) > 4096 {
			return nil, errors.New(e.i18n.T(MsgNativeFormInvalid))
		}
		if d.mode == "" {
			d.mode = form.Values["mode"]
			if !slices.Contains([]string{"live", "auto", "queue"}, d.mode) {
				return nil, errSteerStale
			}
		}
		selected := form.Values["targets"]
		if d.mode == "reassign" {
			var exists bool
			d.replacement, exists = d.replacements[form.Values["replacement"]]
			if !exists {
				return nil, errSteerStale
			}
		}
		if d.batch || selected != "" {
			var subset []steerTarget
			for _, id := range strings.Split(selected, ",") {
				i := slices.IndexFunc(d.targets, func(t steerTarget) bool { return t.Task == id })
				if i < 0 || slices.Contains(subset, d.targets[i]) {
					return nil, errSteerStale
				}
				subset = append(subset, d.targets[i])
			}
			d.targets = subset
		}
		d.state = "preview"
		q.mu.Lock()
		if q.drafts[form.ID].state != "draft" {
			q.mu.Unlock()
			return nil, errSteerStale
		}
		q.drafts[form.ID] = d
		q.mu.Unlock()
	case "preview":
	default:
		return e.steerReceipt(d), nil
	}
	b := NewCard().Title(e.i18n.T("relay_preview"), "blue").Markdown(e.i18n.T(MsgKey("relay_mode_" + d.mode)))
	for _, t := range d.targets {
		b.Note(e.steerLabel(t))
	}
	if d.mode == "reassign" {
		b.Note(e.projectRefLabel(d.replacement.Ref))
	}
	return b.Note(d.text).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage steer-confirm "+form.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_cancel"), "cmd:/relay manage steer-cancel "+form.ID)).Build(), nil
}

func (e *Engine) confirmSteer(ctx context.Context, owner relaypeer.Owner, action, id string) (*Card, error) {
	rm := e.relayManager
	q := &rm.followups
	q.mu.Lock()
	d, ok := q.drafts[id]
	if !ok || d.owner != owner || d.state == "draft" || time.Now().After(d.expires) {
		q.mu.Unlock()
		return nil, errSteerStale
	}
	if d.state != "preview" {
		q.mu.Unlock()
		return e.steerReceipt(d), nil
	}
	if action == "steer-cancel" {
		delete(q.drafts, id)
		q.mu.Unlock()
		return e.taskListCard(owner, 0)
	}
	d.state = "sending"
	q.drafts[id] = d
	q.mu.Unlock()
	results := make([]string, len(d.targets))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, target := range d.targets {
		slots <- struct{}{}
		wg.Add(1)
		go func() { defer wg.Done(); defer func() { <-slots }(); results[i] = rm.deliverSteer(ctx, d, target) }()
	}
	wg.Wait()
	d.results = results
	d.state = "done"
	d.text = ""
	q.mu.Lock()
	q.drafts[id] = d
	q.mu.Unlock()
	return e.steerReceipt(d), nil
}

func (rm *RelayManager) deliverSteer(ctx context.Context, d steerDraft, target steerTarget) string {
	t, err := rm.checkFollowup(d.owner, d.conversation, target)
	if err != nil || ctx.Err() != nil {
		return "stale"
	}
	if d.mode == "reassign" {
		return rm.deliverReassignment(ctx, d, target, t)
	}
	if t.State != "running" {
		return "stale"
	}
	if d.mode == "answer" {
		if t.QuestionID != d.ref || t.Question == "" {
			return "stale"
		}
		if _, err := rm.exchange(ctx, "answer", d.owner.Project, d.owner.Session, t.ID, d.ref, d.text); err != nil {
			return "uncertain"
		}
		return "answered"
	}
	if d.mode != "queue" {
		result, err := rm.exchange(ctx, "steer", d.owner.Project, d.owner.Session, t.ID, "card-v1", d.text)
		if err != nil {
			return "uncertain"
		}
		switch result {
		case "sent":
			return "sent"
		case "waiting":
			if d.mode != "auto" || t.ReviewID == "" {
				return "waiting"
			}
		case "unsupported":
			if d.mode != "auto" {
				return "unsupported"
			}
		default:
			return "uncertain"
		}
	}
	if err := rm.enqueueFollowup(d.owner, d.conversation, target, d.text); err != nil {
		return "queue_failed"
	}
	return "queued"
}

func (e *Engine) steerReceipt(d steerDraft) *Card {
	b := NewCard().Title(e.i18n.T("relay_receipt"), "blue")
	if d.state != "done" {
		b.Note(e.i18n.T(MsgNativeFormPending))
	}
	for i, state := range d.results {
		target := d.targets[i]
		if d.mode == "reassign" {
			b.Note(e.projectRefLabel(d.replacement.Ref))
		}
		b.Note(e.steerLabel(target) + " · " + e.i18n.T(MsgKey("relay_"+state)))
		if state == "unsupported" {
			b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_steer"), "cmd:/relay manage task-steer "+target.Task))
		}
	}
	return b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_queue"), "cmd:/relay manage queue")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_tasks"), "cmd:/relay manage tasks")).Build()
}

func (rm *RelayManager) replacementWorkers(owner relaypeer.Owner, old relayProjectRef) map[string]steerTarget {
	workers := map[string]steerTarget{}
	for _, b := range rm.selectionBindings(owner) {
		ref := b.Target
		var snapshot string
		if b.Local != nil {
			if b.Local.Disabled || operationDenied(b.Local.DeniedOperations, "submit") || b.Local.Source.UserID != owner.User {
				continue
			}
			ref.Project = b.Key
			snapshot = bindingValueSnapshot(*b.Local)
		} else {
			if b.Remote == nil || b.Remote.Disabled || operationDenied(b.Remote.DeniedOperations, "submit") || b.Remote.Source.UserID != owner.User {
				continue
			}
			snapshot = bindingValueSnapshot(*b.Remote)
		}
		if ref != old {
			workers[bindingValueSnapshot(ref)] = steerTarget{Ref: ref, Binding: snapshot}
		}
	}
	return workers
}

func (rm *RelayManager) deliverReassignment(ctx context.Context, d steerDraft, target steerTarget, t *relaytask.Task) string {
	if !canReassign(t) {
		return "stale"
	}
	worker := d.replacement
	if current := rm.replacementWorkers(d.owner, target.Ref)[bindingValueSnapshot(worker.Ref)]; current != worker || worker.Binding == "" {
		return "stale"
	}
	to := worker.Ref.Project
	if worker.Ref.Node != rm.tasks.Node {
		to += "@" + worker.Ref.Node
		if rm.HasEngine(to) {
			return "stale"
		}
	}
	result, err := rm.reassignTask(ctx, t, RelayRequest{From: d.owner.Project, SessionKey: d.owner.Session, To: to, Message: d.text, Async: true, composeID: relaytask.NewID(), parentTask: t.ID, expectedBinding: worker.Binding})
	if err != nil || result == nil || result.State == "submitting" {
		return "uncertain"
	}
	if result.State == "rejected" || result.State == "failed_before_exec" {
		return "queue_blocked"
	}
	return "submitted"
}
