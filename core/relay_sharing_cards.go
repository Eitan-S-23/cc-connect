package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (e *Engine) sharingHome(owner relaypeer.Owner) (*Card, error) {
	rm := e.relayManager
	cb := NewCard().Title(e.i18n.T("sharing_title"), "blue").Note(e.i18n.T("sharing_help"))
	peers := rm.peers.Peers()
	sort.Slice(peers, func(i, j int) bool { return peers[i].Alias < peers[j].Alias })
	for _, peer := range peers {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("sharing_new")+" · "+peer.Alias, "cmd:/relay manage share-new "+peer.Node))
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	var ids []string
	for id, r := range state.ShareRequests {
		if r.Canonical != "" {
			continue
		}
		for project, status := range r.States {
			if status == "pending" && rm.sharingAuthority(owner, project, r.Intent.Scope) == nil {
				ids = append(ids, id)
				break
			}
		}
	}
	sort.Strings(ids)
	for _, id := range ids[:min(len(ids), 20)] {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("sharing_review")+" · "+id[:8], "cmd:/relay manage share-request "+id))
	}
	for id, d := range state.Sharing {
		if d.Owner == owner && d.State != "draft" && d.Edit == nil {
			cb.ButtonsEqual(DefaultBtn(e.i18n.T("sharing_progress")+" · "+id[:8], "cmd:/relay manage share-status "+id))
		}
	}
	rm.peersMu.Lock()
	roots := append([]relaySharedRoot(nil), rm.remote.Shares...)
	rm.peersMu.Unlock()
	for _, root := range roots {
		if root.Revoked {
			continue
		}
		if rm.sharingAuthority(owner, root.Project, root.Scope) != nil {
			continue
		}
		cb.Markdown(root.Project + "@" + e.i18n.T("relay_local") + " → " + root.Source + "@" + rm.peerDisplayName(root.Node) + "\n" + root.Name + " · " + root.Path)
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("sharing_edit_directory"), "cmd:/relay manage share-directory "+bindingValueSnapshot(root)))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage share-home")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
}

func (e *Engine) sharingDraftCard(d relaySharingDraft) *Card {
	cb := NewCard().Title(e.i18n.T("sharing_title"), "blue").Note(e.i18n.T("sharing_help"))
	if d.State == "draft" {
		local, remote := []CardSelectOption{}, []CardSelectOption{}
		for _, name := range d.LocalOffered {
			local = append(local, CardSelectOption{Text: name + "@" + e.i18n.T("relay_local"), Value: name})
		}
		for _, name := range d.RemoteOffered {
			remote = append(remote, CardSelectOption{Text: name + "@" + e.relayManager.peerDisplayName(d.Node), Value: name})
		}
		return cb.Form(CardForm{ID: d.ID + ":" + strconv.Itoa(d.Revision), StackButtons: true, Fields: []CardFormField{
			{Name: "local", Label: e.i18n.T("sharing_local_projects"), Multi: true, Options: local, DefaultValue: strings.Join(d.Local, ",")},
			{Name: "remote", Label: e.i18n.T("sharing_remote_projects"), Multi: true, Options: remote, DefaultValue: strings.Join(d.Remote, ",")},
			{Name: "direction", Label: e.i18n.T("relay_direction"), DefaultValue: d.Mode, Options: []CardSelectOption{{Text: e.i18n.T("sharing_forward"), Value: "forward"}, {Text: e.i18n.T("sharing_reverse"), Value: "reverse"}, {Text: e.i18n.T("sharing_both"), Value: "both"}}},
			{Name: "scope", Label: e.i18n.T("sharing_scope"), DefaultValue: d.Scope, Options: []CardSelectOption{{Text: e.i18n.T("sharing_project"), Value: "project"}, {Text: e.i18n.T("sharing_instance"), Value: "instance"}}},
		}, Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage share-preview"), Cancel: DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage share-home"), ExtraSubmits: []CardButton{DefaultBtn(e.i18n.T("sharing_all_readers"), "cmd:/relay manage share-all")}}).Build()
	}
	if d.Edit != nil {
		cb.Markdown(d.Edit.Project + " → " + d.Edit.Source + "@" + e.relayManager.peerDisplayName(d.Edit.Node))
		if d.Revoke {
			cb.Note(e.i18n.T("sharing_revoke"))
		} else {
			cb.Markdown(d.Edit.Path + " → " + d.Candidate).Note(e.i18n.T("sharing_directory_confirm"))
		}
	} else {
		cb.Markdown(e.i18n.T(MsgKey("sharing_" + d.Mode))).Markdown(e.i18n.Tf("sharing_count", len(d.Local)*len(d.Remote)))
		for _, project := range d.Local {
			cb.Markdown(project + "@" + e.i18n.T("relay_local") + " · " + d.Roots[project])
		}
		cb.Markdown(strings.Join(d.Remote, ", ") + "@" + e.relayManager.peerDisplayName(d.Node))
		if d.Applied {
			cb.Note(e.i18n.T("sharing_local_applied"))
		}
		if d.RemoteState != "" {
			cb.Note(e.i18n.T(MsgKey("sharing_" + d.RemoteState)))
		}
	}
	if d.State == "preview" {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_confirm"), "cmd:/relay manage share-confirm "+d.ID))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage share-status "+d.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("sharing_title"), "cmd:/relay manage share-home")).Build()
}

func (e *Engine) sharingRequestCard(owner relaypeer.Owner, id string) (*Card, error) {
	rm := e.relayManager
	rm.sharingMu.Lock()
	defer rm.sharingMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	r, ok := state.ShareRequests[id]
	if !ok || time.Now().After(r.Intent.Expires) {
		return nil, errors.New("relay: sharing request expired")
	}
	if r.Canonical != "" {
		id = r.Canonical
		r = state.ShareRequests[id]
		if time.Now().After(r.Intent.Expires) {
			return nil, errors.New("relay: original sharing request expired")
		}
	}
	cb := NewCard().Title(e.i18n.T("sharing_review"), "blue").Note(e.i18n.T("sharing_help"))
	count := 0
	for _, project := range r.Intent.Providers {
		if r.States[project] != "pending" || rm.sharingAuthority(owner, project, r.Intent.Scope) != nil {
			continue
		}
		root, generation, err := rm.sharingProjectRoot(project)
		if err != nil {
			return nil, err
		}
		r.Paths[project], r.Snapshots[project] = root, generation
		cb.Markdown(project + "@" + e.i18n.T("relay_local") + " · " + root)
		count++
	}
	if count == 0 {
		return nil, errors.New("relay: no sharing approvals for this administrator")
	}
	for _, reader := range r.Intent.Readers {
		cb.Markdown("→ " + reader.Project + "@" + rm.peerDisplayName(r.Origin))
	}
	r.Revision++
	r.ReviewedBy = owner
	if err := rm.updateManagement(func(s *relayManagementState) error { s.ShareRequests[id] = r; return nil }); err != nil {
		return nil, err
	}
	action := id + " " + strconv.Itoa(r.Revision)
	return cb.Note(e.i18n.T("sharing_directory_confirm")).ButtonsEqual(PrimaryBtn(e.i18n.T("relay_approve"), "cmd:/relay manage share-approve "+action)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_reject"), "cmd:/relay manage share-reject "+action)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage share-home")).Build(), nil
}

func (e *Engine) sharingAction(ctx context.Context, owner relaypeer.Owner, action string, args []string, sub *CardFormSubmission) (*Card, error) {
	rm := e.relayManager
	if action == "share-home" {
		return e.sharingHome(owner)
	}
	if action == "share-preview" || action == "share-all" {
		if action == "share-all" {
			if sub == nil {
				return nil, errors.New("relay: sharing form required")
			}
			state, err := rm.managementSnapshot()
			if err != nil {
				return nil, err
			}
			d := state.Sharing[strings.Split(sub.ID, ":")[0]]
			if d.Owner != owner || len(d.RemoteOffered) > 32 {
				return nil, errors.New("relay: sharing selection unavailable or exceeds 32 readers")
			}
			sub.Values["remote"] = strings.Join(d.RemoteOffered, ",")
		}
		d, err := rm.previewSharing(owner, sub)
		if err != nil {
			return nil, err
		}
		return e.sharingDraftCard(d), nil
	}
	if action == "share-dir-preview" {
		return e.previewShareDirectory(owner, sub)
	}
	if len(args) == 0 {
		return nil, errors.New("relay: sharing operation identity required")
	}
	switch action {
	case "share-new":
		d, err := rm.newSharingDraft(ctx, owner, args[0])
		if err != nil {
			return nil, err
		}
		alias, _ := rm.externalProject(owner.Project)
		if slices.Contains(d.LocalOffered, alias) {
			d.Local = []string{alias}
		}
		return e.sharingDraftCard(d), nil
	case "share-confirm":
		d, err := rm.confirmSharing(ctx, owner, args[0])
		if err != nil {
			return nil, err
		}
		return e.sharingDraftCard(d), nil
	case "share-status":
		state, err := rm.managementSnapshot()
		if err != nil {
			return nil, err
		}
		d, ok := state.Sharing[args[0]]
		if !ok || d.Owner != owner {
			return nil, errors.New("relay: sharing request unavailable")
		}
		if d.Intent != nil {
			var status map[string]string
			if err := rm.peers.Call(ctx, d.Node, "sharing_status", *d.Intent, &status); err == nil {
				d.RemoteState = sharingAggregate(status)
			} else {
				d.RemoteState = "unknown"
			}
		}
		return e.sharingDraftCard(d), nil
	case "share-request":
		return e.sharingRequestCard(owner, args[0])
	case "share-approve", "share-reject":
		if len(args) != 2 {
			return nil, errors.New("relay: sharing review version required")
		}
		version, err := strconv.Atoi(args[1])
		if err != nil {
			return nil, err
		}
		if err := rm.reviewSharingRequest(owner, args[0], version, action == "share-approve"); err != nil {
			return nil, err
		}
		return e.sharingHome(owner)
	case "share-directory":
		return e.shareDirectoryCard(owner, args[0])
	}
	return nil, errors.New("relay: unknown sharing operation")
}

func (e *Engine) shareDirectoryCard(owner relaypeer.Owner, id string) (*Card, error) {
	rm := e.relayManager
	rm.peersMu.Lock()
	var found *relaySharedRoot
	for _, root := range rm.remote.Shares {
		if bindingValueSnapshot(root) == id {
			copy := root
			found = &copy
			break
		}
	}
	rm.peersMu.Unlock()
	if found == nil {
		return nil, errors.New("relay: shared directory changed; refresh")
	}
	if err := rm.sharingAuthority(owner, found.Project, found.Scope); err != nil {
		return nil, err
	}
	choices := map[string]string{"current": found.Path, "parent": filepath.Dir(found.Path)}
	if project, _, err := rm.sharingProjectRoot(found.Project); err == nil {
		choices["project"] = project
	}
	entries, err := relayfiles.List(found.Path, ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Directory {
			choices["child-"+bindingValueSnapshot(entry.Name)[:16]] = filepath.Join(found.Path, entry.Name)
		}
	}
	if len(choices) > 100 {
		return nil, errors.New("relay: too many subdirectories for this selector; select a narrower existing share")
	}
	d := relaySharingDraft{ID: relaytask.NewID(), Owner: owner, Node: found.Node, State: "draft", Scope: found.Scope, Edit: found, Choices: choices, Revision: 1, Created: time.Now()}
	if err := rm.updateManagement(func(s *relayManagementState) error {
		if len(s.Sharing) >= 128 {
			return errors.New("relay: sharing form limit reached")
		}
		s.Sharing[d.ID] = d
		return nil
	}); err != nil {
		return nil, err
	}
	var keys []string
	for key := range choices {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var options []CardSelectOption
	for _, key := range keys {
		label := filepath.Base(choices[key])
		if !strings.HasPrefix(key, "child-") {
			label = e.i18n.T(MsgKey("sharing_dir_" + key))
		}
		options = append(options, CardSelectOption{Text: label, Value: key})
	}
	return NewCard().Title(e.i18n.T("sharing_edit_directory"), "blue").Markdown(found.Path).Note(e.i18n.T("sharing_directory_confirm")).Form(CardForm{ID: d.ID + ":1", StackButtons: true, Fields: []CardFormField{
		{Name: "directory", Label: e.i18n.T("sharing_directory"), DefaultValue: "current", Options: options},
		{Name: "action", Label: e.i18n.T("relay_bulk_action"), DefaultValue: "change", Options: []CardSelectOption{{Text: e.i18n.T("sharing_change"), Value: "change"}, {Text: e.i18n.T("sharing_revoke"), Value: "revoke"}}},
	}, Submit: PrimaryBtn(e.i18n.T("relay_preview"), "cmd:/relay manage share-dir-preview"), Cancel: DefaultBtn(e.i18n.T("relay_back"), "cmd:/relay manage share-home")}).Build(), nil
}

func (e *Engine) previewShareDirectory(owner relaypeer.Owner, sub *CardFormSubmission) (*Card, error) {
	if sub == nil {
		return nil, errors.New("relay: directory form required")
	}
	parts := strings.Split(sub.ID, ":")
	if len(parts) != 2 || parts[1] != "1" {
		return nil, errors.New("relay: directory form expired")
	}
	var d relaySharingDraft
	err := e.relayManager.updateManagement(func(s *relayManagementState) error {
		var ok bool
		d, ok = s.Sharing[parts[0]]
		if !ok || d.Owner != owner || d.Edit == nil || d.State != "draft" || time.Since(d.Created) > 30*time.Minute {
			return errors.New("relay: directory form expired")
		}
		if sub.Values["action"] != "change" && sub.Values["action"] != "revoke" {
			return errors.New("relay: invalid directory action")
		}
		d.Candidate = d.Choices[sub.Values["directory"]]
		if d.Candidate == "" {
			return errors.New("relay: directory was not offered")
		}
		d.Revoke = sub.Values["action"] == "revoke"
		d.State = "preview"
		d.Revision++
		s.Sharing[d.ID] = d
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e.sharingDraftCard(d), nil
}

func (rm *RelayManager) confirmShareDirectory(owner relaypeer.Owner, d relaySharingDraft) (relaySharingDraft, error) {
	if d.State == "complete" {
		return d, nil
	}
	root := *d.Edit
	if err := rm.sharingAuthority(owner, root.Project, root.Scope); err != nil {
		return d, err
	}
	if !d.Revoke {
		f, err := relayfiles.OpenStrict(d.Candidate, ".", true)
		if err != nil {
			return d, err
		}
		_ = f.Close()
	}
	if err := rm.changeSharedDirectory(root, d.Candidate, d.Revoke, d.ID); err != nil {
		return d, err
	}
	d.State = "complete"
	err := rm.updateManagement(func(s *relayManagementState) error { s.Sharing[d.ID] = d; return nil })
	return d, err
}

func (rm *RelayManager) changeSharedDirectory(before relaySharedRoot, path string, revoke bool, operation string) error {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	for index, current := range next.Shares {
		if current.Node != before.Node || current.Source != before.Source || current.Project != before.Project || current.Name != before.Name {
			continue
		}
		if current.ChangeID == operation {
			return nil
		}
		if current != before {
			return errors.New("relay: shared directory changed after preview")
		}
		current.Revision, current.ChangeID, current.Revoked = relaytask.NewID(), operation, revoke
		if !revoke {
			current.Path = path
		}
		next.Shares[index] = current
		return rm.saveRemoteLocked(next)
	}
	return errors.New("relay: shared directory no longer exists")
}
