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

	"github.com/chenhg5/cc-connect/internal/relaypeer"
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
	left, right, owner, lroot, rroot := sharingFixture(t)
	left.b.sessions.GetOrCreateActive(owner.Session).SetAgentSessionID("demo-existing-conversation", left.b.agent.Name())
	left.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	if err := os.Mkdir(filepath.Join(lroot, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	output := map[string]map[string]relayDemoCard{}
	for _, language := range []Language{LangEnglish, LangChinese} {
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
		card, err = left.b.relaySetupAction(context.Background(), owner, "setup-inject", nil)
		add("setup", card, err)
		output[string(language)] = pages
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), lroot, "D:/Demo/current-project")
	text = strings.ReplaceAll(text, rroot, "/workspace/demo-project")
	text = strings.ReplaceAll(text, strings.ReplaceAll(lroot, "\\", "\\\\"), "D:/Demo/current-project")
	text = strings.ReplaceAll(text, strings.ReplaceAll(rroot, "\\", "\\\\"), "/workspace/demo-project")
	fmt.Println("RELAY_DEMO_FIXTURES=" + base64.StdEncoding.EncodeToString([]byte(text)))
}
