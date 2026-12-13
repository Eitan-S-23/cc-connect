package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func readyInspectionNetwork(t *testing.T) ([]*liveFixture, relaypeer.Owner) {
	t.Helper()
	fixtures, _ := newBatchNetwork(t, 2)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	completeInspectionBatch(t, fixtures, owner)
	return fixtures, owner
}

func completeInspectionBatch(t *testing.T, fixtures []*liveFixture, owner relaypeer.Owner) {
	t.Helper()
	left, right := fixtures[0], fixtures[1]
	batch, err := left.rm.createBindingBatch(owner, []relayProjectRef{{Node: right.rm.tasks.Node, Project: "b"}}, "both", RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	if err = left.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range fixtures {
			f.rm.pollBindingEdges()
			state, err := f.rm.managementSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			if f == left && len(f.b.approvalItems(owner, state, "")) > 0 {
				t.Fatal("initiator consent was requested again")
			}
			for _, item := range f.b.approvalItems(owner, state, "") {
				if err = f.rm.approveBindingEdge(item.ID, owner, true); err != nil {
					t.Fatal(err)
				}
			}
		}
		state, _ := left.rm.managementSnapshot()
		if state.Batches[batch.ID].State == "ready" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("binding did not converge")
}

func TestRelayBindingInspectionUsesEffectiveOriginalIDAfterReuseAndExpiry(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	original := make([]string, len(fixtures))
	for i, f := range fixtures {
		original[i] = f.rm.selectionBindings(owner)[0].Remote.BindingID
	}
	completeInspectionBatch(t, fixtures, owner)
	for i, f := range fixtures {
		if got := f.rm.selectionBindings(owner)[0].Remote.BindingID; got != original[i] {
			t.Fatal("reuse changed actual binding identity")
		}
		state, _ := f.rm.managementSnapshot()
		var expired relayManagedEdge
		for _, edge := range state.Edges {
			if edge.Intent.Target.Node == f.rm.tasks.Node && edge.State == "ready" {
				expired = edge
				break
			}
		}
		expired.Intent.ID, expired.State, expired.Reused = "new-expired", "expired", false
		expired.Intent.Expires = time.Now().Add(24 * time.Hour)
		if err := f.rm.updateManagement(func(s *relayManagementState) error { s.Edges[expired.Intent.ID] = expired; return nil }); err != nil {
			t.Fatal(err)
		}
		text := f.b.relayBindingsCard(owner, 0, true).RenderText()
		if !strings.Contains(text, "<text_tag color='green'>Bidirectional</text_tag>") || strings.Contains(text, "Reverse direction not confirmed") || strings.Contains(text, "One-way") {
			t.Fatalf("effective original binding hidden by reused/expired request: %s", text)
		}
	}
}

func TestRelayBindingInspectionCeilingMatchesExecutionAndRefresh(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	if text := left.b.relayBindingsCard(owner, 0).RenderText(); !strings.Contains(text, "Bidirectional") {
		t.Fatal(text)
	}
	peer, _ := left.rm.peers.Peer(right.rm.tasks.Node)
	// A second project-level submit rule is invalid. Overlay a scoped instance ceiling.
	grants := append(peer.Grants, relaypeer.Scope{
		Instance: true, Source: "*", Target: "*", Sources: []string{"b"}, Targets: []string{"b"},
		Preset: RelayWorkspace, Operations: []string{"submit"},
	})
	if err := left.rm.peers.SetGrants(right.rm.tasks.Node, grants, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	reverse := right.rm.selectionBindings(owner)[0].Remote
	if err := left.rm.peers.CheckBindingExecution(right.rm.tasks.Node, "b", "b", reverse.Preset, reverse.BindingID); err == nil {
		t.Fatal("executor unexpectedly accepted full above workspace")
	}
	for _, f := range fixtures {
		text := f.b.relayBindingsCard(owner, 0, true).RenderText()
		if !strings.Contains(text, "receiver policy ceiling is Workspace access") || strings.Contains(text, "<text_tag color='green'>Bidirectional") || strings.Contains(text, "One-way") {
			t.Fatalf("binding/ceiling policy displayed incorrectly: %s", text)
		}
	}
	// Explicit refresh replaces a cached remote result immediately.
	if err := left.rm.peers.SetGrants(right.rm.tasks.Node, peer.Grants, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if text := right.b.relayBindingsCard(owner, 0, true).RenderText(); !strings.Contains(text, "<text_tag color='green'>Bidirectional") {
		t.Fatal(text)
	}
}

func TestRelayBindingInspectionCacheCoalescesRefreshExpiresAndFailsClosed(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	bindings := left.rm.selectionBindings(owner)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if got := left.rm.bindingInspectionPage(context.Background(), bindings, false); len(got) != 1 {
				t.Errorf("inspection results=%v", got)
			}
		})
	}
	wg.Wait()
	left.rm.bindingInspectionMu.Lock()
	if len(left.rm.bindingInspections) != 1 {
		t.Fatalf("duplicate cache entries: %d", len(left.rm.bindingInspections))
	}
	var first *bindingInspectionCache
	for _, item := range left.rm.bindingInspections {
		first = item
	}
	first.checked = time.Now().Add(-16 * time.Second)
	left.rm.bindingInspectionMu.Unlock()
	if len(left.rm.bindingInspectionPage(context.Background(), bindings, false)) != 1 {
		t.Fatal("expired check did not refresh")
	}
	left.rm.bindingInspectionMu.Lock()
	for _, item := range left.rm.bindingInspections {
		if item == first {
			t.Fatal("expired result was reused")
		}
	}
	left.rm.bindingInspectionMu.Unlock()
	if err := left.rm.peers.PausePeer(right.rm.tasks.Node, true); err != nil {
		t.Fatal(err)
	}
	if got := left.rm.bindingInspectionPage(context.Background(), bindings, false); len(got) != 0 {
		t.Fatal("paused peer reused cached permission")
	}
	text := left.b.relayBindingsCard(owner, 0).RenderText()
	if strings.Contains(text, "<text_tag color='green'>Bidirectional") || strings.Contains(text, "One-way") {
		t.Fatal(text)
	}
}

func TestRelayIncomingReviewRequiresInstanceApprovalAndRespectsDenial(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	node := right.rm.tasks.Node
	limit := relaypeer.Scope{Instance: true, Future: true, Source: "*", Target: "*", Operations: []string{"submit"}, Preset: RelayWorkspace}
	for _, deny := range []bool{false, true} {
		limit.Deny = deny
		if err := left.rm.peers.EditGrants(node, []relaypeer.Scope{limit}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
			t.Fatal(err)
		}
		card, err := left.b.incomingBindings(owner)
		if err != nil {
			t.Fatal(err)
		}
		form := providerFormFromCard(t, card)
		saved, err := left.rm.saveBulkForm(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{
			"items": form.Fields[0].Options[0].Value, "value": RelayFullAccess, "action": "merge",
		}}, "bulk-preview")
		if err != nil {
			t.Fatal(err)
		}
		reviews := []relaypeer.BindingReview{*saved.Items[0].Incoming}
		if left.rm.peers.ReviewBindings(reviews, RelayFullAccess, false, false) == nil {
			t.Fatal("project administrator overrode an instance limit")
		}
		err = left.rm.peers.ReviewBindings(reviews, RelayFullAccess, false, true)
		if (err != nil) != deny {
			t.Fatal("instance approval must respect explicit denies", deny, err)
		}
		if allowed := left.rm.peers.CheckBindingExecution(node, "b", "b", RelayFullAccess, reviews[0].BindingID) == nil; allowed == deny {
			t.Fatal("review and dispatch decisions differ")
		}
	}
}

func TestIncomingReviewUnifiesConflictAndRejectsStalePreview(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	node := right.rm.tasks.Node
	peer, _ := left.rm.peers.Peer(node)
	binding := right.rm.selectionBindings(owner)[0].Remote
	limit := relaypeer.Scope{Source: "b", Target: "b", Operations: []string{"submit"}, Preset: RelayWorkspace}
	if err := left.rm.peers.EditGrants(node, []relaypeer.Scope{limit}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if left.rm.peers.CheckBindingExecution(node, "b", "b", RelayFullAccess, binding.BindingID) == nil {
		t.Fatal("legacy limit ignored")
	}
	card, err := left.b.incomingBindings(owner)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	options := form.Fields[0].Options
	if len(options) != 1 || !strings.Contains(options[0].Text, "Legacy conflict") {
		t.Fatal(options, peer.Alias)
	}
	f, err := left.rm.saveBulkForm(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"items": options[0].Value, "value": "full", "action": "merge"}}, "bulk-preview")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := left.b.confirmBulk(owner, f.ID); err != nil {
		t.Fatal(err)
	}
	if err := left.rm.peers.CheckBindingExecution(node, "b", "b", RelayFullAccess, binding.BindingID); err != nil {
		t.Fatal(err)
	}
	if left.rm.peers.CheckExecution(node, "b", "b", RelayFullAccess) == nil {
		t.Fatal("legacy route widened")
	}
	if left.b.applyIncomingBindings(f) == nil {
		t.Fatal("stale review accepted")
	}
	for _, remove := range []bool{true, false} {
		if err := left.rm.peers.EditGrants(node, []relaypeer.Scope{limit}, remove, func([]relaypeer.Scope) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if left.rm.peers.CheckBindingExecution(node, "b", "b", RelayFullAccess, binding.BindingID) == nil {
		t.Fatal("recreated rule revived an old exception")
	}
	limit.Deny = true
	if err := left.rm.peers.EditGrants(node, []relaypeer.Scope{limit}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if left.rm.peers.CheckBindingExecution(node, "b", "b", RelayFullAccess, binding.BindingID) == nil {
		t.Fatal("deny ignored")
	}
}

func TestIncomingReviewRevokeShowsOnlyRevocationAndKeepsReverse(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	forward := right.rm.selectionBindings(owner)[0].Remote
	reverse := left.rm.selectionBindings(owner)[0].Remote
	card, err := left.b.incomingBindings(owner)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	f, err := left.rm.saveBulkForm(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{
		"items": form.Fields[0].Options[0].Value, "action": "revoke", "value": RelayWorkspace,
	}}, "bulk-preview")
	if err != nil {
		t.Fatal(err)
	}
	preview := left.b.bulkCard(f).RenderText()
	if f.Value != "" || !strings.Contains(preview, "Revoke") || strings.Contains(preview, "Workspace access") || strings.Contains(preview, "Allow") {
		t.Fatal(preview)
	}
	if _, err := left.b.confirmBulk(owner, f.ID); err != nil {
		t.Fatal(err)
	}
	if left.rm.peers.CheckBindingExecution(right.rm.tasks.Node, "b", "b", RelayFullAccess, forward.BindingID) == nil {
		t.Fatal("revoked direction still executable")
	}
	if err := right.rm.peers.CheckBindingExecution(left.rm.tasks.Node, "b", "b", RelayFullAccess, reverse.BindingID); err != nil {
		t.Fatal("reverse direction changed", err)
	}
}

func TestRelayBindingInspectionDirectBindingsWithoutPreset(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	for _, f := range []*liveFixture{left, right} {
		text := f.b.relayBindingsCard(owner, 0).RenderText()
		if !strings.Contains(text, "Bidirectional") || strings.Count(text, f.b.i18n.T("relay_legacy")) != 2 {
			t.Fatalf("direct binding did not match legacy execution: %s", text)
		}
	}
	if err := right.rm.SetLiveEnabled(false); err != nil {
		t.Fatal(err)
	}
	if text := right.b.relayBindingsCard(owner, 0).RenderText(); strings.Contains(text, "Bidirectional") {
		t.Fatalf("local relay switch did not override cached status: %s", text)
	}
}

func TestRelayBindingInspectionWithholdsReverseRouteForUnavailableInbox(t *testing.T) {
	fixtures, owner := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	check := func(reason string) {
		t.Helper()
		bindings := left.rm.selectionBindings(owner)
		b := bindings[0].Remote
		page := left.rm.bindingInspectionPage(context.Background(), bindings, true)
		got := page[bindingInspectionKey(b.Node, bindingQuery(*b))]
		if got != (bindingInspection{Policy: relaypeer.ExecutionPolicy{Reason: reason}}) {
			t.Fatalf("expected only %s, got %+v", reason, got)
		}
	}
	if err := right.rm.SetLiveEnabled(false); err != nil {
		t.Fatal(err)
	}
	check("receiver_unavailable")
	if err := right.rm.SetLiveEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := right.rm.updateLive(func(s *relayLiveState) error {
		s.InboxGenerations[owner.Project] = "replacement"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check("inbox_changed")
}

func TestRelayBindingInspectionDoesNotDiscloseUnauthorizedProjectRoutes(t *testing.T) {
	fixtures, _ := readyInspectionNetwork(t)
	left, right := fixtures[0], fixtures[1]
	peer, _ := left.rm.peers.Peer(right.rm.tasks.Node)
	query := bindingInspectionQuery{Source: "hidden", Target: "b", Preset: RelayFullAccess, BindingID: "invented"}
	var results map[string]bindingInspection
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "binding_inspect", bindingInspectionRequest{Generation: peer.Generation, Queries: []bindingInspectionQuery{query}}, &results); err != nil {
		t.Fatal(err)
	}
	item := results[inspectionID(query)]
	if item.Policy.Allowed || item.ReverseChecked || item.ReverseBound || item.ReverseID != "" || item.ReverseInbox != "" {
		t.Fatal("unauthorized pair disclosed a route", item)
	}
	encoded, _ := json.Marshal(results)
	if strings.Contains(string(encoded), "SessionKey") || strings.Contains(string(encoded), "UserID") {
		t.Fatal("private conversation identifiers disclosed")
	}
	queries := make([]bindingInspectionQuery, 21)
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "binding_inspect", bindingInspectionRequest{Generation: peer.Generation, Queries: queries}, nil); err == nil {
		t.Fatal("unbounded page accepted")
	}
}

func TestRelayReverseBindingGrantAcceptsEqualLegacyGeneration(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensureTasks(); err != nil {
		t.Fatal(err)
	}
	grant := relaypeer.Scope{Source: "remote", Target: "b", Operations: []string{"submit"}, Preset: RelayFullAccess, BindingID: "original"}
	if err := f.rm.tasks.SetMeta("peer_state", map[string]any{"peers": map[string]relaypeer.Peer{"peer": {Node: "peer", Grants: []relaypeer.Scope{grant}}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	inbox := relayInbox{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin"}
	if err := f.rm.registerInbox("b", inbox); err != nil {
		t.Fatal(err)
	}
	edge := relayManagedEdge{Intent: relayBindingIntent{ID: "original", Source: relayProjectRef{Node: "peer", Project: "remote"}, Target: relayProjectRef{Node: f.rm.tasks.Node, Project: "b"}, Preset: RelayFullAccess}, TargetInbox: inbox}
	if !hasReverseBindingGrant(f.rm, edge, "b") {
		t.Fatal("equal empty legacy generation rejected despite current exact grant")
	}
	edge.TargetPeerGeneration = "different"
	if hasReverseBindingGrant(f.rm, edge, "b") {
		t.Fatal("mismatched generation accepted")
	}
}
