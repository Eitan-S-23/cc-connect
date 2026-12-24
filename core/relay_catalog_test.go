package core

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelaySelectionKeepsLegacyBindingWhileAddingSupportedTarget(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	agent := &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	c := NewEngine("c", agent, []Platform{f.pa}, "", LangEnglish)
	c.SetAdminFrom("admin")
	f.rm.RegisterEngine("c", c)
	t.Cleanup(c.cancel)
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	d.Selected = append(d.Selected, relayProjectRef{Node: f.rm.tasks.Node, Project: "c"})
	d.Preset = RelayWorkspace
	if !slices.Contains(f.rm.selectionPresets(d), RelayWorkspace) {
		t.Fatal("legacy b binding blocked a new supported c binding")
	}
	batch, err := f.rm.createSelectionBatch(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Edges) != 1 || len(batch.Retained) != 1 {
		t.Fatal("existing relationship was scheduled for permission migration", batch)
	}
	card, err := f.a.bindingBatchCard(batch.ID, owner)
	if err != nil || !strings.Contains(card.RenderText(), "Keep binding and permissions") || !strings.Contains(card.RenderText(), "Workspace access") {
		t.Fatal("preview hid retained binding or actual requested permission", err)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	current := f.rm.selectionBindings(owner)
	if len(current) != 1 || *current[0].Local != *d.Initial[0].Local {
		t.Fatal("confirming new c relationship modified existing b binding")
	}
	for _, mode := range []string{"both", "all"} {
		d.Mode = mode
		if _, err := f.rm.createSelectionBatch(d); err == nil {
			t.Fatal("unsupported reverse/mesh directions were silently skipped", mode)
		}
	}
}

// relayBindExtraTargets 注册 count 个本机项目，并让 owner 所在会话预先绑定其中前 bound 个。
func relayBindExtraTargets(t *testing.T, f *liveFixture, owner relaypeer.Owner, count, bound int) []relayProjectRef {
	t.Helper()
	var refs []relayProjectRef
	for n := 0; n < count; n++ {
		name := fmt.Sprintf("extra-%02d", n)
		e := NewEngine(name, &stubAgent{}, []Platform{f.pa}, "", LangEnglish)
		e.SetAdminFrom("admin")
		f.rm.RegisterEngine(name, e)
		t.Cleanup(e.cancel)
		refs = append(refs, relayProjectRef{Node: f.rm.tasks.Node, Project: name})
		if n >= bound {
			continue
		}
		if err := f.rm.registerInbox(name, relayInbox{Platform: "test", SessionKey: "test:" + name + "-chat:admin", UserID: "admin"}); err != nil {
			t.Fatal(err)
		}
		if err := f.rm.bindLive(owner.Project, relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}, name); err != nil {
			t.Fatal(err)
		}
	}
	return refs
}

// relaySelectionSubmit 打开新的选择卡片，在预先勾选的旧绑定之外再勾选 added，并按 values 保存。
func relaySelectionSubmit(t *testing.T, f *liveFixture, owner relaypeer.Owner, added []relayProjectRef, values map[string]string) (relaySelectionDraft, error) {
	t.Helper()
	d, err := f.rm.selectionDraft(owner, true)
	if err != nil {
		t.Fatal(err)
	}
	card, err := f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	projects := form.Fields[0].DefaultValue
	for _, ref := range added {
		projects += "," + projectChoiceID(ref)
	}
	sub := &CardFormSubmission{ID: form.ID, Values: map[string]string{"projects": strings.TrimPrefix(projects, ",")}}
	for key, value := range values {
		sub.Values[key] = value
	}
	return f.rm.saveSelection(owner, sub, "select-preview")
}

func TestRelaySelectionAddsTwelfthProjectWithoutUncheckingExisting(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	refs := relayBindExtraTargets(t, f, owner, 12, 11)
	for mode, want := range map[string]int{"forward": 1, "both": 2, "all": 24} {
		d, err := relaySelectionSubmit(t, f, owner, refs[11:], map[string]string{"direction": mode})
		if err != nil || len(d.Initial) != 11 || len(d.Selected) != 12 {
			t.Fatalf("%s: adding a twelfth project required unchecking an existing binding: initial=%d selected=%d %v", mode, len(d.Initial), len(d.Selected), err)
		}
		batch, err := f.rm.createSelectionBatch(d)
		if err != nil {
			t.Fatal(mode, err)
		}
		if len(batch.Retained) != 11 || len(batch.Removals) != 0 || len(batch.Edges) != want {
			t.Fatalf("%s: existing bindings changed: retained=%d removals=%d edges=%d", mode, len(batch.Retained), len(batch.Removals), len(batch.Edges))
		}
	}
}

func TestRelaySelectionLimitsOnlyNewProjectsPerBatch(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	refs := relayBindExtraTargets(t, f, owner, 23, 11)
	d, err := relaySelectionSubmit(t, f, owner, refs[11:22], nil)
	if err != nil || len(d.Selected) != 22 {
		t.Fatalf("existing bindings consumed the new-project allowance: selected=%d %v", len(d.Selected), err)
	}
	_, err = relaySelectionSubmit(t, f, owner, refs[11:], nil)
	if err == nil || f.a.relayPairError(err) != f.a.i18n.T(MsgRelayAddProjectsLimit) {
		t.Fatal("twelve new projects were accepted in one batch", err)
	}
	// 全部互通并补齐已有成员之间的方向：12 个旧成员加 1 个新项目会申请 145 个方向。
	if d, err = relaySelectionSubmit(t, f, owner, refs[11:12], map[string]string{"direction": "all", "existing": "complete"}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.rm.createSelectionBatch(d); err == nil || f.a.relayPairError(err) != f.a.i18n.T(MsgRelayBatchDirectionsLimit) {
		t.Fatal("a mesh completion over 132 new directions was accepted", err)
	}
}

func TestRelaySelectionRetainsOnlyOwnersForwardEdgesInEveryDirection(t *testing.T) {
	self := relayProjectRef{Node: "one", Project: "a"}
	b := relayProjectRef{Node: "two", Project: "b"}
	c := relayProjectRef{Node: "three", Project: "c"}
	retained := []relayBindingRemoval{{Target: b}}
	for mode, want := range map[string]int{"forward": 1, "reverse": 2, "both": 3, "all": 5} {
		edges, err := relayBindingEdges([]relayProjectRef{self, b, c}, mode)
		if err != nil {
			t.Fatal(err)
		}
		fresh := selectionNewEdges(edges, self, retained)
		if len(fresh) != want {
			t.Fatalf("%s lost an unapproved reverse or third-party direction: %v", mode, fresh)
		}
		if mode == "all" && (!slices.Contains(fresh, [2]relayProjectRef{b, c}) || !slices.Contains(fresh, [2]relayProjectRef{c, b})) {
			t.Fatal("mesh preview omitted third-party relationships")
		}
	}
}

func TestRelaySelectionRejectsChangedRetainedBinding(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := f.rm.createSelectionBatch(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.updateLive(func(state *relayLiveState) error {
		delete(state.Links[relaySourceKey(owner.Project, owner.Session)], "b")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, owner, false); err == nil {
		t.Fatal("preview confirmed a retained relationship that no longer exists")
	}
}

func TestRelaySelectionAutoPresetUsesAvailablePolicyAndNeverWidensExplicitChoice(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	remote := relayProjectRef{Node: "remote", Project: "claude"}
	d.Selected = append(d.Selected, remote)
	d.Capabilities = map[string][]string{remote.key(): {RelayFullAccess}}
	batch, err := f.rm.createSelectionBatch(d)
	if err != nil || batch.Preset != RelayFullAccess || batch.State != "preview" {
		t.Fatal("auto policy did not produce a full-access preview for a full-only receiver", batch, err)
	}
	d.Preset = RelayReadOnly
	if _, err := f.rm.createSelectionBatch(d); err == nil {
		t.Fatal("explicit readonly choice was silently widened")
	}
}

func TestRelayBindOpensNativeProjectSelection(t *testing.T) {
	f := newLiveFixture(t)
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: "test", SessionKey: "test:a-chat:admin", UserID: "admin", Content: "/bind", ReplyCtx: liveTestContext{key: "test:a-chat:admin", private: true}}
	f.a.ReceiveMessage(p, msg)
	card := p.lastCard(t)
	if _, ok := card.Elements[0].(CardSelect); !ok {
		t.Fatal("instance selector must be before project selection")
	}
	found := false
	for _, el := range card.Elements {
		if form, ok := el.(CardForm); ok {
			found = true
			if !form.StackButtons {
				t.Fatal("selection actions are not one button per row")
			}
			for _, field := range form.Fields {
				if field.Name == "direction" && field.Label != f.a.i18n.T("relay_requested_direction") {
					t.Fatal("request direction was presented as current binding state")
				}
				if field.Name == "search" {
					t.Fatal("optional filter must not replace or precede the project list")
				}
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

func TestRelayCatalogPaginationFiltersAllProjectsAndRetainsSelections(t *testing.T) {
	f := newLiveFixture(t)
	for n := 0; n < 110; n++ {
		name := fmt.Sprintf("extra-%03d", n)
		e := NewEngine(name, &stubAgent{}, []Platform{f.pa}, "", LangEnglish)
		e.SetAdminFrom("admin")
		f.rm.RegisterEngine(name, e)
		t.Cleanup(e.cancel)
	}
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	card, err := f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	if len(form.Fields[0].Options) != 100 {
		t.Fatal("first catalog page is incomplete")
	}
	selected := form.Fields[0].Options[0].Value
	sub := &CardFormSubmission{ID: form.ID, Values: map[string]string{"projects": selected}}
	d, err = f.rm.saveSelection(owner, sub, "select-next")
	if err != nil {
		t.Fatal(err)
	}
	card, err = f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	form = providerFormFromCard(t, card)
	if len(form.Fields[0].Options) != 11 {
		t.Fatal("second catalog page missing")
	}
	sub = &CardFormSubmission{ID: form.ID, Values: map[string]string{"search": "extra-001"}}
	d, err = f.rm.saveSelection(owner, sub, "select-refresh")
	if err != nil || len(d.Selected) != 1 {
		t.Fatal("filter lost a selection on another page", err)
	}
	card, err = f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	form = providerFormFromCard(t, card)
	if len(form.Fields[0].Options) != 1 || form.Fields[0].Options[0].Text != "extra-001" {
		t.Fatal("filter searched only the current page")
	}
}

func TestRelayCatalogEmptyStillShowsDisabledProjectSelector(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	d, err := f.rm.selectionDraft(owner)
	if err != nil {
		t.Fatal(err)
	}
	d.Search = "no-match"
	card, err := f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	field := providerFormFromCard(t, card).Fields[0]
	if field.Name != "projects" || !field.Multi || !field.Disabled || field.Placeholder == "" {
		t.Fatal("empty catalog hid the project selector")
	}
	if !strings.Contains(card.RenderText(), "No projects are visible") {
		t.Fatal("empty catalog has no explanation")
	}
}

func TestRelayBindingsCardUsesCurrentChatAndShowsLegacyPermissions(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	card := f.a.relayBindingsCard(owner, 0)
	if text := card.RenderText(); !strings.Contains(text, "a@This instance → b@This instance") || !strings.Contains(text, "Existing agent permission mode") {
		t.Fatal("binding view omitted current targets or invented a restricted preset", text)
	}
	owner.Session = "test:other-chat:admin"
	if text := f.a.relayBindingsCard(owner, 0).RenderText(); strings.Contains(text, "a@This instance → b@This instance") {
		t.Fatal("bindings from another chat leaked into this view")
	}
}

func TestRelayCatalogDirectoryGrantDoesNotAuthorizeExecution(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	before, err := left.rm.projectCatalog(context.Background(), owner, right.rm.tasks.Node)
	if err != nil || len(before) != 1 {
		t.Fatal("unexpected starting catalog", before, err)
	}
	right.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: "b", Platform: "test", User: "admin"}})
	scope := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, Operations: []string{"request"}}
	if _, err := right.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "grant", Owner: owner, Node: left.rm.tasks.Node, Scopes: []relaypeer.Scope{scope}}); err != nil {
		t.Fatal(err)
	}
	after, err := left.rm.projectCatalog(context.Background(), owner, right.rm.tasks.Node)
	if err != nil || len(after) != 2 {
		t.Fatal("directory sharing did not expose the complete catalog", after, err)
	}
	for _, project := range after {
		if project.Project == "a" && project.Authorized {
			t.Fatal("directory sharing granted execution")
		}
	}
	var desc remoteDescription
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "describe", relayWireRequest{Source: "b", Target: "a"}, &desc); err == nil {
		t.Fatal("directory-only target could be bound without execution approval")
	}
	guest := owner
	guest.User = "guest"
	if _, err := right.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "grant", Owner: guest, Node: left.rm.tasks.Node, Scopes: []relaypeer.Scope{scope}}); err == nil {
		t.Fatal("non-admin could expose the instance directory")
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
	reopened, err := f.rm.selectionDraft(owner)
	if err != nil || reopened.ID == draft.ID || len(reopened.Selected) != 0 || len(reopened.Initial) != 0 {
		t.Fatal("reopening selection reused stale bindings after a completed removal", err)
	}
	if _, err := f.rm.createSelectionBatch(draft); err == nil {
		t.Fatal("consumed selection draft created a second batch")
	}
}

func TestRelayDifferentPresetsForTwoDirections(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, _ := workflowOwners(f)
	f.b.agent = &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	d, err := f.rm.selectionDraft(a)
	if err != nil {
		t.Fatal(err)
	}
	card, err := f.a.selectionCard(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	ref := relayProjectRef{Node: f.rm.tasks.Node, Project: "b"}
	d, err = f.rm.saveSelection(a, &CardFormSubmission{ID: form.ID, Values: map[string]string{
		"projects": projectChoiceID(ref), "direction": "both", "preset": RelayWorkspace, "reverse_preset": RelayFullAccess,
	}}, "select-preview")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.rm.createSelectionBatch(d)
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.rm.managementSnapshot()
	if err != nil || len(b.Edges) != 2 || s.Edges[b.Edges[0]].Intent.Preset != RelayWorkspace || s.Edges[b.Edges[1]].Intent.Preset != RelayFullAccess {
		t.Fatal("wrong direction or preset", err, b)
	}
}

func TestRelaySelectionOffersOnlyCurrentSessionAndBlocked(t *testing.T) {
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
				if option.Value != "blocked" && option.Value != RelayFullAccess {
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
