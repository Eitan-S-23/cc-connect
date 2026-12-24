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

func (rm *RelayManager) selectionDraft(owner relaypeer.Owner, newDraft ...bool) (relaySelectionDraft, error) {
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
	createNew := len(newDraft) > 0 && newDraft[0]
	if draft.ID != "" && !createNew {
		return draft, nil
	}
	draft = relaySelectionDraft{ID: relaytask.NewID(), Owner: owner, Revision: 1, Node: rm.tasks.Node, Mode: "forward", Preset: RelayFullAccess, Updated: time.Now()}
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
	catalog, catalogErr := rm.projectCatalog(ctx, d.Owner, d.Node)
	self, _ := rm.externalProject(d.Owner.Project)
	var refs []relayProjectRef
	if d.Capabilities == nil {
		d.Capabilities = map[string][]string{}
	}
	for _, ref := range d.Selected {
		if ref.Node == d.Node {
			d.Capabilities[ref.key()] = nil
		}
	}
	for _, project := range catalog {
		if !relaypeer.ValidAlias(project.Project) || d.Node == rm.tasks.Node && project.Project == self {
			continue
		}
		ref := relayProjectRef{Node: d.Node, Project: project.Project}
		refs = append(refs, ref)
		d.Capabilities[ref.key()] = project.Presets
	}
	unavailable := map[string]bool{}
	for _, ref := range d.Selected {
		if ref.Node == d.Node && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
			unavailable[ref.key()] = true
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Project < refs[j].Project })
	if d.Search != "" {
		var found []relayProjectRef
		for _, r := range refs {
			if strings.Contains(strings.ToLower(r.Project), strings.ToLower(d.Search)) {
				found = append(found, r)
			}
		}
		refs = found
	}
	const pageSize = 100
	pageCount := max(1, (len(refs)+pageSize-1)/pageSize)
	d.Page = min(max(0, d.Page), pageCount-1)
	start := min(len(refs), d.Page*pageSize)
	d.Offered = append([]relayProjectRef(nil), refs[start:min(len(refs), start+pageSize)]...)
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
	form := CardForm{ID: d.ID + ":" + strconv.Itoa(d.Revision), StackButtons: true, Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage select-preview"), Cancel: DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage bindings")}
	var options []CardSelectOption
	var selected []string
	for _, r := range d.Offered {
		key := projectChoiceID(r)
		label := r.Project
		if unavailable[r.key()] {
			label += " · " + e.i18n.T("relay_project_unavailable")
		}
		options = append(options, CardSelectOption{Text: label, Value: key})
		if slices.Contains(d.Selected, r) {
			selected = append(selected, key)
		}
	}
	placeholder := e.i18n.T("relay_projects")
	if len(options) == 0 {
		placeholder = e.i18n.T("relay_catalog_empty")
	}
	form.Fields = append(form.Fields, CardFormField{Name: "projects", Label: e.i18n.T("relay_projects"), Placeholder: placeholder, Options: options, Multi: true, Disabled: len(options) == 0, DefaultValue: strings.Join(selected, ",")})
	if d.ShowSearch || d.Search != "" {
		form.Fields = append(form.Fields, CardFormField{Name: "search", Label: e.i18n.T("relay_search"), Placeholder: e.i18n.T("relay_filter_hint"), DefaultValue: d.Search, MaxLength: 128})
	}
	form.Fields = append(form.Fields, CardFormField{Name: "direction", Label: e.i18n.T("relay_requested_direction"), Options: []CardSelectOption{{Text: e.i18n.T("relay_forward"), Value: "forward"}, {Text: e.i18n.T("relay_reverse"), Value: "reverse"}, {Text: e.i18n.T("relay_both"), Value: "both"}, {Text: e.i18n.T("relay_all"), Value: "all"}}, DefaultValue: d.Mode, Required: true})
	if len(d.Initial) > 0 {
		existing := d.Existing
		if existing == "" {
			existing = "preserve"
		}
		form.Fields = append(form.Fields, CardFormField{Name: "existing", Label: e.i18n.T("relay_existing_scope"), DefaultValue: existing, Options: []CardSelectOption{{Text: e.i18n.T("relay_existing_preserve"), Value: "preserve"}, {Text: e.i18n.T("relay_existing_complete"), Value: "complete"}}})
	}
	availablePresets := e.relayManager.selectionPresets(d)
	presetOptions := []CardSelectOption{{Text: e.i18n.T("relay_blocked"), Value: "blocked"}}
	for _, preset := range availablePresets {
		presetOptions = append(presetOptions, CardSelectOption{Text: e.i18n.T(MsgKey("relay_" + preset)), Value: preset})
	}
	initialPreset := ""
	for _, option := range presetOptions {
		if option.Value == d.Preset {
			initialPreset = d.Preset
		}
	}
	// Navigation must work even when no selected receiver supports the old preset.
	form.Fields = append(form.Fields, CardFormField{Name: "preset", Label: e.i18n.T("relay_execution"), Options: presetOptions, DefaultValue: initialPreset})
	reverse := []CardSelectOption{{Text: e.i18n.T("relay_same_preset"), Value: "same"}}
	for _, preset := range relayExecutionPresets(e.agent) {
		reverse = append(reverse, CardSelectOption{Text: e.i18n.T(MsgKey("relay_" + preset)), Value: preset})
	}
	def := d.ReversePreset
	if def == "" {
		def = "same"
	}
	form.Fields = append(form.Fields, CardFormField{Name: "reverse_preset", Label: e.i18n.T("relay_reverse_preset"), Options: reverse, DefaultValue: def})
	form.ExtraSubmits = []CardButton{DefaultBtn(e.i18n.T("relay_save_refresh"), "cmd:/relay manage select-refresh")}
	if pageCount > 1 {
		previous := DefaultBtn(e.i18n.T("relay_save_previous"), "cmd:/relay manage select-previous")
		previous.Disabled = d.Page == 0
		next := DefaultBtn(e.i18n.T("relay_save_next"), "cmd:/relay manage select-next")
		next.Disabled = d.Page+1 == pageCount
		form.ExtraSubmits = append(form.ExtraSubmits, previous, next)
	}
	instanceAction := func(node string) string {
		return "cmd:/relay manage select-instance " + node + " " + d.ID + " " + strconv.Itoa(d.Revision)
	}
	instances := []CardSelectOption{{Text: e.i18n.T("relay_local"), Value: instanceAction(rm.tasks.Node)}}
	peers := rm.peers.Peers()
	sort.Slice(peers, func(i, j int) bool { return peers[i].Alias < peers[j].Alias })
	for _, peer := range peers {
		instances = append(instances, CardSelectOption{Text: peer.Alias, Value: instanceAction(peer.Node)})
	}
	cb := NewCard().Title(e.i18n.T("relay_projects"), "blue").
		Select(e.i18n.T("relay_instances"), instances, instanceAction(d.Node)).
		Markdown(e.i18n.Tf("relay_selection_summary", len(d.Selected), d.Page+1, pageCount))
	if catalogErr != nil {
		cb.Markdown(e.i18n.T("relay_catalog_failed") + "\n" + e.relayPairError(catalogErr))
	} else if len(refs) == 0 {
		cb.Markdown(e.i18n.T("relay_catalog_empty_help"))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_access"), "cmd:/relay manage access"))
	}
	return cb.Form(form).Note(e.i18n.T("relay_resume_policy")).Note(e.i18n.T("relay_selection_retain")).Note(e.i18n.T("relay_selection_scope")).Build(), nil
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
			if !slices.Contains([]string{"projects", "instance", "search", "direction", "preset", "existing", "reverse_preset"}, key) || len(value) > 2048 {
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
		// 已勾选的旧绑定会原样保留，只有本次新勾选的项目占用每批的新增名额。
		added := 0
		for _, ref := range selected {
			if !slices.ContainsFunc(d.Initial, func(old relayBindingRemoval) bool { return old.Target == ref }) {
				added++
			}
		}
		if added >= relayBatchProjectLimit {
			return errors.New("relay: add at most eleven projects at a time")
		}
		if len(selected) >= relayBindingMemberLimit {
			return errors.New("relay: select 1-100 other projects")
		}
		d.Selected = selected
		if value := submission.Values["existing"]; value != "" {
			if value != "preserve" && value != "complete" {
				return errors.New("relay: invalid existing relationship scope")
			}
			d.Existing = value
		}
		if node := submission.Values["instance"]; node != "" && node != d.Node {
			if node != rm.tasks.Node {
				if _, ok := rm.peers.Peer(node); !ok {
					return errors.New("relay: unknown instance selection")
				}
			}
			d.Node = node
			d.Page = 0
		}
		if search, present := submission.Values["search"]; present && strings.TrimSpace(search) != d.Search {
			d.Search = strings.TrimSpace(search)
			d.Page = 0
		}
		if action == "select-filter" {
			d.ShowSearch = true
		}
		if value := submission.Values["direction"]; value != "" {
			if !slices.Contains([]string{"forward", "reverse", "both", "all"}, value) {
				return errors.New("relay: invalid direction")
			}
			d.Mode = value
		}
		if value := submission.Values["reverse_preset"]; value != "" {
			if value == "same" {
				value = ""
			} else if !slices.Contains([]string{RelayReadOnly, RelayWorkspace, RelayFullAccess}, value) {
				return errors.New("relay: invalid reverse preset")
			}
			d.ReversePreset = value
		}
		if value := submission.Values["preset"]; value != "" {
			if !slices.Contains([]string{"auto", "blocked", RelayReadOnly, RelayWorkspace, RelayFullAccess}, value) {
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
