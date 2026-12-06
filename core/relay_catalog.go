package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func projectChoiceID(ref relayProjectRef) string {
	h := sha256.Sum256([]byte(ref.key()))
	return hex.EncodeToString(h[:16])
}

func (rm *RelayManager) projectChoices(ctx context.Context, owner relaypeer.Owner, node string) ([]relayProjectRef, error) {
	var names []string
	if node == rm.tasks.Node {
		names = rm.peerProjectList(owner)
	} else {
		peer, ok := rm.peers.Peer(node)
		if !ok || peer.Paused {
			return nil, errors.New("relay: instance unavailable")
		}
		source, err := rm.externalProject(owner.Project)
		if err != nil {
			return nil, err
		}
		if err := rm.peers.Call(ctx, node, "projects", relayWireRequest{Source: source}, &names); err != nil {
			return nil, err
		}
	}
	sort.Strings(names)
	self, _ := rm.externalProject(owner.Project)
	var refs []relayProjectRef
	for _, name := range names {
		if node == rm.tasks.Node && name == self {
			continue
		}
		if relaypeer.ValidAlias(name) {
			refs = append(refs, relayProjectRef{Node: node, Project: name})
		}
	}
	return refs, nil
}

func (rm *RelayManager) selectionDraft(owner relaypeer.Owner) (relaySelectionDraft, error) {
	state, err := rm.managementSnapshot()
	if err != nil {
		return relaySelectionDraft{}, err
	}
	var draft relaySelectionDraft
	for _, d := range state.Drafts {
		if d.Owner == owner && time.Since(d.Updated) < 24*time.Hour && (draft.ID == "" || d.Updated.After(draft.Updated)) {
			draft = d
		}
	}
	if draft.ID != "" {
		return draft, nil
	}
	draft = relaySelectionDraft{ID: relaytask.NewID(), Owner: owner, Revision: 1, Node: rm.tasks.Node, Mode: "forward", Preset: RelayReadOnly, Updated: time.Now()}
	draft.Initial = rm.selectionBindings(owner)
	for _, item := range draft.Initial {
		draft.Selected = append(draft.Selected, item.Target)
	}
	return draft, rm.updateManagement(func(s *relayManagementState) error {
		for id, old := range s.Drafts {
			if time.Since(old.Updated) >= 24*time.Hour {
				delete(s.Drafts, id)
			}
		}
		if len(s.Drafts) >= 128 {
			return errors.New("relay: draft limit reached")
		}
		s.Drafts[draft.ID] = draft
		return nil
	})
}

func (e *Engine) selectionCard(ctx context.Context, d relaySelectionDraft) (*Card, error) {
	rm := e.relayManager
	refs, err := rm.projectChoices(ctx, d.Owner, d.Node)
	if err != nil {
		return nil, err
	}
	if d.Search != "" {
		var found []relayProjectRef
		for _, r := range refs {
			if strings.Contains(strings.ToLower(r.Project), strings.ToLower(d.Search)) {
				found = append(found, r)
			}
		}
		refs = found
	}
	pageCount := max(1, (len(refs)+19)/20)
	d.Page = min(max(0, d.Page), pageCount-1)
	start := min(len(refs), d.Page*20)
	d.Offered = append([]relayProjectRef(nil), refs[start:min(len(refs), start+20)]...)
	if err := rm.updateManagement(func(s *relayManagementState) error {
		current, ok := s.Drafts[d.ID]
		if !ok || current.Owner != d.Owner || current.Revision != d.Revision {
			return errors.New("relay: stale selection form")
		}
		s.Drafts[d.ID] = d
		return nil
	}); err != nil {
		return nil, err
	}
	form := CardForm{ID: d.ID + ":" + strconv.Itoa(d.Revision), Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage select-preview"), Cancel: DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")}
	var options []CardSelectOption
	var selected []string
	for _, r := range d.Offered {
		key := projectChoiceID(r)
		options = append(options, CardSelectOption{Text: r.Project, Value: key})
		if slices.Contains(d.Selected, r) {
			selected = append(selected, key)
		}
	}
	if len(options) > 0 {
		form.Fields = append(form.Fields, CardFormField{Name: "projects", Label: e.i18n.T("relay_projects"), Options: options, Multi: true, DefaultValue: strings.Join(selected, ",")})
	}
	instances := []CardSelectOption{{Text: e.i18n.T("relay_local"), Value: rm.tasks.Node}}
	for _, peer := range rm.peers.Peers() {
		instances = append(instances, CardSelectOption{Text: peer.Alias, Value: peer.Node})
	}
	form.Fields = append(form.Fields, CardFormField{Name: "instance", Label: e.i18n.T("relay_instances"), Options: instances, DefaultValue: d.Node, Required: true}, CardFormField{Name: "search", Label: e.i18n.T("relay_search"), DefaultValue: d.Search, MaxLength: 128})
	form.Fields = append(form.Fields, CardFormField{Name: "direction", Label: e.i18n.T("relay_direction"), Options: []CardSelectOption{{Text: e.i18n.T("relay_forward"), Value: "forward"}, {Text: e.i18n.T("relay_reverse"), Value: "reverse"}, {Text: e.i18n.T("relay_both"), Value: "both"}, {Text: e.i18n.T("relay_all"), Value: "all"}}, DefaultValue: d.Mode, Required: true})
	presetOptions := []CardSelectOption{{Text: e.i18n.T("relay_blocked"), Value: "blocked"}}
	for _, preset := range rm.selectionPresets(d) {
		presetOptions = append(presetOptions, CardSelectOption{Text: e.i18n.T(MsgKey("relay_" + preset)), Value: preset})
	}
	initialPreset := ""
	for _, option := range presetOptions {
		if option.Value == d.Preset {
			initialPreset = d.Preset
		}
	}
	form.Fields = append(form.Fields, CardFormField{Name: "preset", Label: e.i18n.T("relay_execution"), Options: presetOptions, DefaultValue: initialPreset, Required: true})
	form.ExtraSubmits = []CardButton{DefaultBtn(e.i18n.T("relay_save_refresh"), "cmd:/relay manage select-refresh"), DefaultBtn(e.i18n.T("relay_save_previous"), "cmd:/relay manage select-previous"), DefaultBtn(e.i18n.T("relay_save_next"), "cmd:/relay manage select-next")}
	return NewCard().Title(e.i18n.T("relay_projects"), "blue").Markdown(e.i18n.Tf("relay_selection_summary", len(d.Selected), d.Page+1, pageCount)).Note(e.i18n.T("relay_selection_scope")).Form(form).Build(), nil
}

func (rm *RelayManager) saveSelection(owner relaypeer.Owner, submission *CardFormSubmission, action string) (relaySelectionDraft, error) {
	if submission == nil {
		return relaySelectionDraft{}, errors.New("relay: selection form required")
	}
	parts := strings.Split(submission.ID, ":")
	if len(parts) != 2 {
		return relaySelectionDraft{}, errors.New("relay: invalid selection form")
	}
	revision, err := strconv.Atoi(parts[1])
	if err != nil {
		return relaySelectionDraft{}, err
	}
	var saved relaySelectionDraft
	err = rm.updateManagement(func(s *relayManagementState) error {
		d, ok := s.Drafts[parts[0]]
		if !ok || d.Owner != owner || d.Revision != revision {
			return errors.New("relay: old form; reopen the current selection")
		}
		for key, value := range submission.Values {
			if !slices.Contains([]string{"projects", "instance", "search", "direction", "preset"}, key) || len(value) > 2048 {
				return errors.New("relay: invalid selection value")
			}
		}
		var selected []relayProjectRef
		for _, ref := range d.Selected {
			if !slices.Contains(d.Offered, ref) {
				selected = append(selected, ref)
			}
		}
		for _, key := range strings.Split(submission.Values["projects"], ",") {
			if key == "" {
				continue
			}
			found := false
			for _, ref := range d.Offered {
				if projectChoiceID(ref) == key {
					found = true
					if !slices.Contains(selected, ref) {
						selected = append(selected, ref)
					}
				}
			}
			if !found {
				return errors.New("relay: project was not offered on this page")
			}
		}
		if len(selected) >= relayBatchProjectLimit {
			return errors.New("relay: select at most eleven other projects")
		}
		d.Selected = selected
		if node := submission.Values["instance"]; node != "" && node != d.Node {
			if node != rm.tasks.Node {
				if _, ok := rm.peers.Peer(node); !ok {
					return errors.New("relay: unknown instance selection")
				}
			}
			d.Node = node
			d.Page = 0
		}
		if search := strings.TrimSpace(submission.Values["search"]); search != d.Search {
			d.Search = search
			d.Page = 0
		}
		if value := submission.Values["direction"]; value != "" {
			if !slices.Contains([]string{"forward", "reverse", "both", "all"}, value) {
				return errors.New("relay: invalid direction")
			}
			d.Mode = value
		}
		if value := submission.Values["preset"]; value != "" {
			if !slices.Contains([]string{"blocked", RelayReadOnly, RelayWorkspace, RelayFullAccess}, value) {
				return errors.New("relay: invalid preset")
			}
			d.Preset = value
		}
		if action == "select-next" {
			d.Page++
		}
		if action == "select-previous" {
			d.Page = max(0, d.Page-1)
		}
		d.Revision++
		d.Updated = time.Now()
		s.Drafts[d.ID] = d
		saved = d
		return nil
	})
	return saved, err
}
