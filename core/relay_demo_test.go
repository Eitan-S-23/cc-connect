package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type relayDemoElement struct {
	Kind string `json:"kind"`
	Data any    `json:"data"`
}
type relayDemoCard struct {
	Title    string             `json:"title"`
	Elements []relayDemoElement `json:"elements"`
}

func demoCard(card *Card) relayDemoCard {
	result := relayDemoCard{Title: card.Header.Title}
	for _, element := range card.Elements {
		kind := ""
		switch element.(type) {
		case CardMarkdown:
			kind = "markdown"
		case CardNote:
			kind = "note"
		case CardActions:
			kind = "actions"
		case CardSelect:
			kind = "select"
		case CardForm:
			kind = "form"
		case CardDivider:
			kind = "divider"
		case CardListItem:
			kind = "list_item"
		}
		result.Elements = append(result.Elements, relayDemoElement{Kind: kind, Data: element})
	}
	return result
}

// Exports actual production card constructors with entirely synthetic state.
// The offline renderer is evidence of layout only, never live service acceptance.
func TestRelayDemoExportsNativeCardFixtures(t *testing.T) {
	if os.Getenv("RELAY_DEMO_EXPORT") != "1" {
		t.Skip("explicit CI export only")
	}
	output := map[string]map[string]relayDemoCard{}
	for _, language := range []Language{LangEnglish, LangChinese} {
		left, right, owner, lroot, rroot := sharingFixture(t)
		left.b.sessions.GetOrCreateActive(owner.Session).SetAgentSessionID("demo-existing-conversation", left.b.agent.Name())
		left.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
		if err := os.Mkdir(filepath.Join(lroot, "docs"), 0700); err != nil {
			t.Fatal(err)
		}
		left.b.i18n.SetLang(language)
		right.b.i18n.SetLang(language)
		pages := map[string]relayDemoCard{}
		add := func(name string, card *Card, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(name, err)
			}
			pages[name] = demoCard(card)
		}
		add("home", left.b.relayHomeCard(owner), nil)
		add("bindings", left.b.relayBindingsCard(owner, 0), nil)
		card, err := left.b.bindingEditCard(owner)
		add("binding-edit", card, err)
		var editForm CardForm
		for _, element := range card.Elements {
			if f, ok := element.(CardForm); ok {
				editForm = f
			}
		}
		var selectedBindings []string
		for _, f := range editForm.Fields {
			if f.Name == "items" {
				for _, o := range f.Options {
					selectedBindings = append(selectedBindings, o.Value)
				}
			}
		}
		bulk, err := left.rm.saveBulkForm(owner, &CardFormSubmission{ID: editForm.ID, Values: map[string]string{"items": strings.Join(selectedBindings, ","), "action": "permission", "value": "read", "decision": "deny"}}, "bulk-preview")
		if err != nil {
			t.Fatal(err)
		}
		preview, err := left.rm.bulkBindingBatch(bulk)
		if err != nil {
			t.Fatal(err)
		}
		card, err = left.b.bindingBatchCard(preview.ID, owner)
		add("binding-preview", card, err)
		card, err = left.b.relayComposeCard(owner)
		add("compose", card, err)
		draft, err := left.rm.selectionDraft(owner, true)
		if err != nil {
			t.Fatal(err)
		}
		card, err = left.b.selectionCard(context.Background(), draft)
		add("selection", card, err)
		a, _ := workflowOwners(left)
		batch, err := left.rm.createBindingBatch(a, []relayProjectRef{{Node: left.rm.tasks.Node, Project: "b"}}, "forward", RelayFullAccess)
		if err != nil {
			t.Fatal(err)
		}
		if err := left.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
			t.Fatal(err)
		}
		left.rm.pollBindingEdges()
		card, err = left.b.approvalsCard(owner)
		add("approvals", card, err)
		var approvalForm CardForm
		for _, element := range card.Elements {
			if f, ok := element.(CardForm); ok {
				approvalForm = f
			}
		}
		bulk, err = left.rm.saveBulkForm(owner, &CardFormSubmission{ID: approvalForm.ID, Values: map[string]string{"action": "approve"}}, "bulk-all")
		if err != nil {
			t.Fatal(err)
		}
		add("approval-preview", left.b.bulkCard(bulk), nil)
		applied := bulk
		applied.State = "applied"
		add("applied", left.b.bulkCard(applied), nil)
		add("instances", left.b.relayInstancesCard(), nil)
		add("access", left.b.accessCard(owner), nil)
		card, err = left.b.accessFormCard(owner, false)
		add("access-edit", card, err)
		card, err = left.b.sharingHome(owner)
		add("sharing", card, err)
		share, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
		if err != nil {
			t.Fatal(err)
		}
		add("share-form", left.b.sharingDraftCard(share), nil)
		share, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: share.ID + ":1", Values: map[string]string{"local": "b", "remote": "b", "direction": "both", "scope": "project"}})
		if err != nil {
			t.Fatal(err)
		}
		add("share-preview", left.b.sharingDraftCard(share), nil)
		instance, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node, "instance")
		if err != nil {
			t.Fatal(err)
		}
		add("instance-form", left.b.sharingDraftCard(instance), nil)
		instance, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: instance.ID + ":1", Values: map[string]string{"local": "b", "remote": "b", "local_directory": "b", "remote_directory": "b", "direction": "both", "scope": "instance"}})
		if err != nil {
			t.Fatal(err)
		}
		add("instance-preview", left.b.sharingDraftCard(instance), nil)
		share, err = left.rm.confirmSharing(context.Background(), owner, share.ID)
		if err != nil {
			t.Fatal(err)
		}
		add("share-pending", left.b.sharingDraftCard(share), nil)
		workflowOwners(right)
		card, err = right.b.sharingRequestCard(owner, share.ID)
		add("share-review", card, err)
		left.rm.peersMu.Lock()
		root := left.rm.remote.Shares[0]
		left.rm.peersMu.Unlock()
		card, err = left.b.shareDirectoryCard(owner, bindingValueSnapshot(root))
		add("directory", card, err)
		var directoryForm CardForm
		for _, element := range card.Elements {
			if f, ok := element.(CardForm); ok {
				directoryForm = f
			}
		}
		card, err = left.b.previewShareDirectory(owner, &CardFormSubmission{ID: directoryForm.ID, Values: map[string]string{"directory": "parent", "action": "change"}})
		add("directory-preview", card, err)
		card, err = left.b.relayDraftsCard(owner, 0)
		add("drafts", card, err)
		card, err = left.b.relaySetupAction(context.Background(), owner, "setup-inject", nil)
		add("setup", card, err)
		card, err = left.b.relaySetupAction(context.Background(), owner, "setup-view", nil)
		add("setup-view", card, err)
		state, err := left.rm.managementSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		for id, op := range state.Setups {
			if op.Owner != owner {
				continue
			}
			op.State = "confirmed"
			if err := left.rm.updateManagement(func(s *relayManagementState) error { s.Setups[id] = op; return nil }); err != nil {
				t.Fatal(err)
			}
			card, err = left.b.relaySetupAction(context.Background(), owner, "setup-status", []string{id})
			add("setup-confirmed", card, err)
			break
		}
		state, err = right.rm.managementSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		r := state.ShareRequests[share.ID]
		if r.Canonical != "" {
			r = state.ShareRequests[r.Canonical]
		}
		if err := right.rm.reviewSharingRequest(owner, r.Intent.ID, r.Revision, true); err != nil {
			t.Fatal(err)
		}
		card, err = left.b.sharingAction(context.Background(), owner, "share-status", []string{share.ID}, nil)
		add("share-approved", card, err)
		card, err = left.b.sharingHome(owner)
		add("sharing-saved", card, err)
		raw, err := json.Marshal(pages)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for source, replacement := range map[string]string{lroot: "D:/Demo/current-project", rroot: "/workspace/demo-project"} {
			encoded, _ := json.Marshal(source)
			text = strings.ReplaceAll(text, string(encoded[1:len(encoded)-1]), replacement)
		}
		if err := json.Unmarshal([]byte(text), &pages); err != nil {
			t.Fatal(err)
		}
		output[string(language)] = pages
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("RELAY_DEMO_FIXTURES=" + base64.StdEncoding.EncodeToString(data))
}
