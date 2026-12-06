package core

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayBindOpensNativeProjectSelection(t *testing.T) {
	f := newLiveFixture(t)
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: "test", SessionKey: "test:a-chat:admin", UserID: "admin", Content: "/bind", ReplyCtx: liveTestContext{key: "test:a-chat:admin", private: true}}
	f.a.ReceiveMessage(p, msg)
	card := p.lastCard(t)
	found := false
	for _, el := range card.Elements {
		if form, ok := el.(CardForm); ok {
			found = true
			for _, field := range form.Fields {
				if field.Name == "projects" {
					if !field.Multi {
						t.Fatal("project selection is not multi-select")
					}
					for _, option := range field.Options {
						if option.Text == "a" {
							t.Fatal("own project offered")
						}
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("bare bind did not open the native selection form")
	}
}

func TestRelayExplicitNewSelectionPreservesEarlierDraft(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	first, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	first.Selected = []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}
	if err := f.rm.updateManagement(func(s *relayManagementState) error { s.Drafts[first.ID] = first; return nil }); err != nil {
		t.Fatal(err)
	}
	second, err := f.rm.selectionDraft(owner, true)
	if err != nil {
		t.Fatal(err)
	}
	state, err := f.rm.managementSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || len(state.Drafts[first.ID].Selected) != 1 {
		t.Fatal("new draft replaced unfinished choices")
	}
	other := owner
	other.User = "guest"
	if err := f.rm.deleteRelayDraft(other, "selection", first.ID); err == nil {
		t.Fatal("another actor deleted draft")
	}
}

func TestRelayDeselectionRemovesOnlyPreviewedChatBinding(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	draft, err := f.rm.selectionDraft(owner)
	if err != nil || len(draft.Selected) != 1 {
		t.Fatalf("existing binding not selected: %+v %v", draft, err)
	}
	draft.Selected = nil
	batch, err := f.rm.createSelectionBatch(draft)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.rm.liveTargets("a", owner.Session)) != 1 {
		t.Fatal("preview already removed binding")
	}
	if err = f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if len(f.rm.liveTargets("a", owner.Session)) != 0 {
		t.Fatal("confirmed deselection did not remove binding")
	}
	f.rm.mu.RLock()
	_, inbox := f.rm.live.Inboxes["b"]
	f.rm.mu.RUnlock()
	if !inbox {
		t.Fatal("removing one chat binding removed receiver inbox")
	}
	if err = f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
}

func TestRelaySelectionOmitsUnsupportedLocalExecutionPresets(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	draft, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	draft.Selected = []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}
	card, err := f.a.selectionCard(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	for _, field := range form.Fields {
		if field.Name == "preset" {
			for _, option := range field.Options {
				if option.Value != "blocked" {
					t.Fatal("unsupported boundary offered", option.Value)
				}
			}
		}
	}
}

func TestRelaySelectionSavesBeforeNavigationAndRejectsStaleActor(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.selectionCard(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	state, _ := f.rm.managementSnapshot()
	d = state.Drafts[d.ID]
	if len(d.Offered) != 1 {
		t.Fatalf("expected one other project: %+v", d.Offered)
	}
	sub := &CardFormSubmission{ID: d.ID + ":" + strconv.Itoa(d.Revision), Values: map[string]string{"projects": projectChoiceID(d.Offered[0]), "instance": d.Node, "direction": "all", "preset": RelayReadOnly}}
	saved, err := f.rm.saveSelection(owner, sub, "select-next")
	if err != nil || len(saved.Selected) != 1 || saved.Page != 1 {
		t.Fatalf("save/navigation failed: %+v %v", saved, err)
	}
	if _, err = f.rm.saveSelection(owner, sub, "select-next"); err == nil {
		t.Fatal("duplicate old form changed state twice")
	}
	other := owner
	other.User = "guest"
	sub.ID = saved.ID + ":" + strconv.Itoa(saved.Revision)
	if _, err = f.rm.saveSelection(other, sub, "select-next"); err == nil {
		t.Fatal("forwarded form inherited the owner's authority")
	}
	sub.Values["projects"] = "forged-project-id"
	if _, err = f.rm.saveSelection(owner, sub, "select-refresh"); err == nil {
		t.Fatal("unoffered project accepted")
	}
	state, _ = f.rm.managementSnapshot()
	if state.Drafts[d.ID].Revision != saved.Revision {
		t.Fatal("failed save published a new revision")
	}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		i := NewI18n(lang)
		for key := range relayManagementMessages {
			if text := i.T(key); text == string(key) || strings.TrimSpace(text) == "" {
				t.Fatalf("missing translation %s/%s", lang, key)
			}
		}
	}
}
