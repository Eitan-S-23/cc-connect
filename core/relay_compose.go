package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayComposeDraft struct {
	ID      string
	Owner   relaypeer.Owner
	Targets []string
	State   string
	Task    string
	Created time.Time
	Remote  map[string]relayComposedRemote
}

type relayComposedRemote struct {
	Destination string
	Snapshot    string
}

func (e *Engine) relayComposeCard(owner relaypeer.Owner) (*Card, error) {
	rm := e.relayManager
	if !rm.LiveEnabled() {
		return e.relayHomeCard(owner), nil
	}
	targets := rm.liveTargets(owner.Project, owner.Session)
	if len(targets) == 0 {
		return NewCard().Title(e.i18n.T("relay_collaborate"), "blue").Note(e.i18n.T("relay_bind_first")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).Build(), nil
	}
	draft := relayComposeDraft{ID: relaytask.NewID(), Owner: owner, Targets: targets, State: "draft", Created: time.Now()}
	draft.Remote = map[string]relayComposedRemote{}
	for _, target := range targets {
		if _, binding, ok := rm.findRemoteBinding(owner.Project, owner.Session, target); ok {
			draft.Remote[target] = relayComposedRemote{Destination: binding.Project + "@" + binding.Node, Snapshot: bindingValueSnapshot(binding)}
		}
	}
	if err := rm.updateManagement(func(s *relayManagementState) error {
		for id, old := range s.Compose {
			if time.Since(old.Created) > 7*24*time.Hour {
				delete(s.Compose, id)
			}
		}
		if len(s.Compose) >= 256 {
			return errors.New("relay: too many task drafts")
		}
		s.Compose[draft.ID] = draft
		return nil
	}); err != nil {
		return nil, err
	}
	var options []CardSelectOption
	for _, target := range targets {
		options = append(options, CardSelectOption{Text: target, Value: target})
	}
	form := CardForm{ID: draft.ID, Fields: []CardFormField{{Name: "target", Label: e.i18n.T("relay_projects"), Options: options, Required: true}, {Name: "message", Label: e.i18n.T("relay_task_message"), Required: true, MaxLength: 1000}}, Submit: PrimaryBtn(e.i18n.T("relay_dispatch"), "cmd:/relay manage compose-submit"), Cancel: DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")}
	limit := CardFormField{Name: "limit", Label: e.i18n.T("relay_limit"), DefaultValue: RelayFullAccess}
	limit.Options = []CardSelectOption{{Text: e.i18n.T("relay_inherit"), Value: RelayFullAccess}, {Text: e.i18n.T("relay_readonly"), Value: RelayReadOnly}, {Text: e.i18n.T("relay_workspace"), Value: RelayWorkspace}}
	form.Fields = append(form.Fields, limit)
	form.StackButtons = true
	return NewCard().Title(e.i18n.T("relay_collaborate"), "blue").Note(e.i18n.T("relay_resume_policy")).Form(form).ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select")).Build(), nil
}

func (rm *RelayManager) submitComposedTask(ctx context.Context, owner relaypeer.Owner, form *CardFormSubmission) (string, error) {
	if form == nil {
		return "", errors.New("relay: task form required")
	}
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return "", err
	}
	if !rm.LiveEnabled() {
		return "", errors.New("relay: live collaboration is disabled")
	}
	message := strings.TrimSpace(form.Values["message"])
	if _, err := narrowRelay(form.Values["limit"]); err != nil {
		return "", err
	}
	target := form.Values["target"]
	if message == "" || len([]rune(message)) > 1000 {
		return "", errors.New("relay: task message must contain 1-1000 characters")
	}
	claimed := false
	destination := target
	err := rm.updateManagement(func(s *relayManagementState) error {
		d, ok := s.Compose[form.ID]
		if !ok || d.Owner != owner {
			return errors.New("relay: task form owner mismatch")
		}
		if d.State != "draft" {
			return nil
		}
		if time.Since(d.Created) > 30*time.Minute || !slices.Contains(d.Targets, target) {
			return errors.New("relay: binding changed; reopen task form")
		}
		if remote, ok := d.Remote[target]; ok {
			_, binding, exists := rm.findRemoteBinding(owner.Project, owner.Session, remote.Destination)
			if !exists || bindingValueSnapshot(binding) != remote.Snapshot {
				return errors.New("relay: binding changed; reopen task form")
			}
			destination = remote.Destination
		} else if !rm.HasEngine(target) && strings.Contains(target, "@") || !slices.Contains(rm.liveTargets(owner.Project, owner.Session), target) {
			return errors.New("relay: binding changed; reopen task form")
		}
		for _, binding := range rm.selectionBindings(owner) {
			preset := ""
			matches := binding.Key == target
			if binding.Local != nil {
				preset = binding.Local.Preset
			}
			if binding.Remote != nil {
				preset = binding.Remote.Preset
				matches = destination == binding.Remote.Project+"@"+binding.Remote.Node
			}
			if matches && preset != "" && preset != RelayFullAccess && preset != RelayReadOnly && preset != RelayWorkspace {
				return errors.New("relay: unsupported execution preset")
			}
		}
		d.State = "submitted"
		s.Compose[d.ID] = d
		claimed = true
		return nil
	})
	if err != nil {
		return "", err
	}
	if claimed {
		response, sendErr := rm.Send(ctx, RelayRequest{From: owner.Project, To: destination, SessionKey: owner.Session, Message: message, composeID: form.ID, Limit: form.Values["limit"]})
		if response != nil && response.TaskID != "" {
			_ = rm.updateManagement(func(s *relayManagementState) error {
				d := s.Compose[form.ID]
				d.Task = response.TaskID
				s.Compose[form.ID] = d
				return nil
			})
			return response.TaskID, sendErr
		}
		err = sendErr
	}
	// A task allocation contains the form ID in its local-only route. Recover
	// its identity after a lost reply; never submit the same form twice.
	tasks, listErr := rm.tasks.List()
	if listErr != nil {
		return "", listErr
	}
	for _, task := range tasks {
		if task.SourceRoute.ComposeID == form.ID {
			if _, err := rm.ownedTask(owner.Project, owner.Session, task.ID); err == nil {
				return task.ID, nil
			}
		}
	}
	return "", err
}
