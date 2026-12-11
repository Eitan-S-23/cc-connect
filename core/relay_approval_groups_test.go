package core

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestRelayApprovalsGroupDuplicateScopesWithoutCombiningPermissions(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	for _, preset := range []string{RelayFullAccess, RelayFullAccess, RelayReadOnly} {
		batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", preset)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
			t.Fatal(err)
		}
	}
	f.rm.pollBindingEdges()
	state, err := f.rm.managementSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	items := f.b.approvalItems(b, state, "")
	if len(items) != 2 {
		t.Fatalf("want two permission scopes, got %d", len(items))
	}
	var grouped relayBulkItem
	for _, item := range items {
		if len(item.Approvals) == 2 {
			grouped = item
		}
	}
	if grouped.ID == "" {
		t.Fatal("same scope not grouped")
	}
	form, err := f.rm.newBulkForm(b, "approvals", "", items)
	if err != nil {
		t.Fatal(err)
	}
	selectAll := &CardFormSubmission{ID: form.ID + ":" + strconv.Itoa(form.Revision), Values: map[string]string{"action": "approve"}}
	form, err = f.rm.saveBulkForm(b, selectAll, "bulk-select-all")
	if err != nil || len(form.Selected) != 2 || form.State != "draft" {
		t.Fatal(form, err)
	}
	// Select just the grouped full-access item, leaving the distinct scope alone.
	preview := &CardFormSubmission{ID: form.ID + ":" + strconv.Itoa(form.Revision), Values: map[string]string{"items": grouped.ID, "action": "approve"}}
	form, err = f.rm.saveBulkForm(b, preview, "bulk-preview")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.b.confirmBulk(b, form.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.b.confirmBulk(b, form.ID); err != nil {
		t.Fatal("repeat confirmation", err)
	}
	state, _ = f.rm.managementSnapshot()
	for _, edge := range state.Edges {
		if (edge.TargetOwner != nil) != (edge.Intent.Preset == RelayFullAccess) {
			t.Fatal("approval leaked into another permission scope")
		}
	}
	for range 3 {
		f.rm.pollBindingEdges()
	}
	state, _ = f.rm.managementSnapshot()
	ready, reused := 0, 0
	for _, edge := range state.Edges {
		if edge.Intent.Preset != RelayFullAccess {
			continue
		}
		if edge.State == "ready" {
			ready++
		}
		if edge.Reused {
			reused++
		}
	}
	if ready != 2 || reused != 1 || len(f.rm.selectionBindings(a)) != 1 {
		t.Fatal("duplicate approved scopes did not converge to one actual binding", ready, reused)
	}
}

func TestRelayAddingLocalProjectPreservesOldReverseAndShowsMissingInbox(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, _ := workflowOwners(f)
	c := NewEngine("c", f.agent, []Platform{f.pb}, "", LangEnglish)
	c.SetAdminFrom("admin")
	f.rm.RegisterEngine("c", c)
	t.Cleanup(c.cancel)
	d, err := f.rm.selectionDraft(a)
	if err != nil {
		t.Fatal(err)
	}
	d.Mode, d.Preset = "both", RelayFullAccess
	d.Selected = append(d.Selected, relayProjectRef{Node: f.rm.tasks.Node, Project: "c"})
	batch, err := f.rm.createSelectionBatch(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Edges) != 2 || len(batch.Retained) != 1 {
		t.Fatal("old reverse was recreated", batch)
	}
	state, _ := f.rm.managementSnapshot()
	for _, id := range batch.Edges {
		edge := state.Edges[id]
		if edge.Intent.Source.Project == "b" || edge.Intent.Target.Project == "b" {
			t.Fatal("old project included in new approval")
		}
	}
	card, err := f.a.bindingBatchCard(batch.ID, a)
	if err != nil || !strings.Contains(card.RenderText(), "no confirmed receiving chat") {
		t.Fatal(card.RenderText(), err)
	}
	// Explicit completion remains possible and keeps its separate preview.
	d2, err := f.rm.selectionDraft(a, true)
	if err != nil {
		t.Fatal(err)
	}
	d2.Mode, d2.Preset, d2.Existing = "both", RelayFullAccess, "complete"
	d2.Selected = append(d2.Selected, relayProjectRef{Node: f.rm.tasks.Node, Project: "c"})
	self := relayProjectRef{Node: f.rm.tasks.Node, Project: "a"}
	edges, err := relayBindingEdges(append([]relayProjectRef{self}, d2.Selected...), d2.Mode)
	if err != nil {
		t.Fatal(err)
	}
	requested := selectionRequestedEdges(d2, self, edges)
	if !slices.Contains(requested, [2]relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}, self}) {
		t.Fatal("explicit completion lost existing reverse direction")
	}
}

func TestRelayAddingMeshMemberRequestsOnlyDirectionsInvolvingNewMember(t *testing.T) {
	self := relayProjectRef{Node: "node", Project: "a"}
	b := relayProjectRef{Node: "node", Project: "b"}
	c := relayProjectRef{Node: "node", Project: "c"}
	d := relaySelectionDraft{Initial: []relayBindingRemoval{{Target: b}}, Mode: "all"}
	edges, err := relayBindingEdges([]relayProjectRef{self, b, c}, d.Mode)
	if err != nil {
		t.Fatal(err)
	}
	requested := selectionRequestedEdges(d, self, edges)
	if len(requested) != 4 || !slices.Contains(requested, [2]relayProjectRef{b, c}) || !slices.Contains(requested, [2]relayProjectRef{c, b}) {
		t.Fatal("adding a mesh member lost its relationships", requested)
	}
	for _, edge := range requested {
		if edge[0] != c && edge[1] != c {
			t.Fatal("old mesh directions recreated", requested)
		}
	}
}

func TestRelayUnregisteredRecipientConfirmsChatBeforeApproval(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	f.rm.deliverBindingNotices()
	if len(f.pb.getSent()) != 0 {
		t.Fatal("guessed a receiver chat")
	}
	f.command(f.b, f.pb, "b-chat", "/relay manage inbox-check")
	f.rm.mu.RLock()
	_, exists := f.rm.live.Inboxes["b"]
	f.rm.mu.RUnlock()
	if exists {
		t.Fatal("preview registered inbox")
	}
	f.command(f.b, f.pb, "b-chat", "/relay manage inbox-confirm")
	f.rm.mu.RLock()
	inbox, exists := f.rm.live.Inboxes["b"]
	f.rm.mu.RUnlock()
	if !exists || inbox.SessionKey != b.Session {
		t.Fatal("explicit receiver confirmation failed")
	}
	state, _ := f.rm.managementSnapshot()
	if state.Edges[batch.Edges[0]].TargetOwner != nil {
		t.Fatal("inbox registration auto-approved request")
	}
	if _, err := f.b.approvalsCard(b); err != nil {
		t.Fatal(err)
	}
}

func TestRelayReusedRelationshipsDoNotSendAnotherNotice(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, _ := workflowOwners(f)
	batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	if err = f.rm.updateManagement(func(s *relayManagementState) error {
		edge := s.Edges[batch.Edges[0]]
		edge.State, edge.Reused = "ready", true
		s.Edges[batch.Edges[0]] = edge
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := len(f.pb.getSent())
	f.rm.deliverBindingNotices()
	if len(f.pb.getSent()) != before {
		t.Fatal("reused binding sent a fresh notification")
	}
}
