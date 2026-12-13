package core

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayWorkflowRemoteMeshReusePreservesSixApprovedDirections(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 3)
	rm := fixtures[0].rm
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	selected := []relayProjectRef{{Node: fixtures[1].rm.tasks.Node, Project: "b"}, {Node: fixtures[2].rm.tasks.Node, Project: "b"}}
	create := func() relayBindingBatch {
		b, err := rm.createBindingBatch(owner, selected, "all", RelayFullAccess)
		if err != nil {
			t.Fatal(err)
		}
		if err = rm.confirmBindingBatch(b.ID, owner, false); err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := create()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range fixtures {
			f.rm.pollBindingEdges()
			state, _ := f.rm.managementSnapshot()
			for id, edge := range state.Edges {
				if f.b.canApproveEdge(owner, edge) {
					if err := f.rm.approveBindingEdge(id, owner, true); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		state, _ := rm.managementSnapshot()
		if state.Batches[first.ID].State == "ready" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	state, _ := rm.managementSnapshot()
	if state.Batches[first.ID].State != "ready" {
		t.Fatal("first mesh not ready")
	}
	before := make([]string, len(fixtures))
	for i, f := range fixtures {
		before[i] = bindingValueSnapshot(f.rm.selectionBindings(owner))
		if len(f.rm.selectionBindings(owner)) != 2 {
			t.Fatal("initial source lacks two directions")
		}
	}
	second := create()
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range fixtures {
			f.rm.pollBindingEdges()
		}
		state, _ = rm.managementSnapshot()
		if state.Batches[second.ID].State == "ready" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if state.Batches[second.ID].State != "ready" {
		t.Fatal("repeated mesh required another approval")
	}
	for i, f := range fixtures {
		if before[i] != bindingValueSnapshot(f.rm.selectionBindings(owner)) {
			t.Fatal("reused mesh replaced source binding")
		}
		state, _ := f.rm.managementSnapshot()
		for _, edge := range state.Edges {
			if edge.Intent.Batch == second.ID && f.b.canApproveEdge(owner, edge) {
				t.Fatal("reused direction still requests approval")
			}
		}
	}
	// Removal of the exact target grant must prevent reuse even while connected.
	source, target := fixtures[0].rm, fixtures[1].rm
	for _, b := range source.selectionBindings(owner) {
		if b.Remote != nil && b.Target.Node == target.tasks.Node {
			peer, _ := target.peers.Peer(source.tasks.Node)
			if err := target.peers.RemoveBindingGrant(source.tasks.Node, peer.Generation, b.Remote.BindingID); err != nil {
				t.Fatal(err)
			}
		}
	}
	third := create()
	for _, f := range fixtures {
		f.rm.pollBindingEdges()
	}
	state, _ = source.managementSnapshot()
	for _, id := range third.Edges {
		edge := state.Edges[id]
		if edge.Intent.Source.Node == source.tasks.Node && edge.Intent.Target.Node == target.tasks.Node && edge.Reused {
			t.Fatal("revoked grant was reused")
		}
	}
}

func workflowOwners(f *liveFixture) (relaypeer.Owner, relaypeer.Owner) {
	a := relaypeer.Owner{Project: "a", Platform: "test", User: "admin", Session: "test:a-chat:admin"}
	b := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}
	f.a.sessions.GetOrCreateActive(a.Session)
	f.b.sessions.GetOrCreateActive(b.Session)
	return a, b
}

func TestCUJ_RelayWorkflowFullTaskResumesAndStopsFromReceivingChat(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	session := f.b.sessions.GetOrCreateActive(b.Session)
	session.SetAgentSessionID("existing-conversation", "stub")
	session.AddHistory("user", "remember the existing context")
	capable := &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	f.b.agent = capable
	if err := f.rm.updateLive(func(s *relayLiveState) error {
		key := relaySourceKey(a.Project, a.Session)
		link := s.Links[key]["b"]
		link.Preset = RelayFullAccess
		s.Links[key]["b"] = link
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	done := f.send()
	liveAwaitPrompt(t, f.as)
	if f.agent.resume != "existing-conversation" || f.agent.starts.Load() != 1 || len(capable.clones) != 0 {
		t.Fatal("full relay did not resume the daily conversation")
	}
	if !strings.Contains(strings.Join(f.agent.env, "\n"), "CC_SESSION_KEY="+b.Session) {
		t.Fatal("relay replaced the normal chat route")
	}
	f.b.ReceiveMessage(f.pb, &Message{SessionKey: b.Session, Platform: "test", UserID: "guest", Content: "/stop", ReplyCtx: liveTestContext{b.Session, true}})
	if f.as.closed.Load() {
		t.Fatal("another actor stopped the task")
	}
	f.command(f.b, f.pb, "b-chat", "/stop")
	if result := liveAwaitResult(t, done); result.err == nil {
		t.Fatal("stopped collaboration reported success")
	}
	liveWait(t, f.as.closed.Load)
	if !strings.Contains(strings.Join(f.pb.getSent(), "\n"), "Stop requested") {
		t.Fatal("receiving chat hid the stop result")
	}
	if session.GetAgentSessionID() == "" {
		t.Fatal("stop erased conversation identity")
	}
}

func TestRelayWorkflowReuseBothDirectionsWithoutRepeatingApproval(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	create := func() relayBindingBatch {
		batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "both", RelayFullAccess)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
			t.Fatal(err)
		}
		return batch
	}
	first := create()
	f.rm.pollBindingEdges()
	for _, id := range first.Edges {
		if err := f.rm.approveBindingEdge(id, a, true); err != nil {
			t.Fatal(err)
		}
		if err := f.rm.approveBindingEdge(id, b, true); err != nil {
			t.Fatal(err)
		}
	}
	f.rm.pollBindingEdges()
	state, _ := f.rm.managementSnapshot()
	if state.Batches[first.ID].State != "ready" {
		t.Fatal("initial relationships not ready")
	}
	beforeA, beforeB := f.rm.selectionBindings(a), f.rm.selectionBindings(b)
	second := create()
	f.rm.pollBindingEdges()
	state, _ = f.rm.managementSnapshot()
	for _, id := range second.Edges {
		if edge := state.Edges[id]; edge.State != "ready" || !edge.Reused || f.a.canApproveEdge(a, edge) || f.b.canApproveEdge(b, edge) {
			t.Fatal("existing direction requested approval again", edge.State)
		}
	}
	if bindingValueSnapshot(beforeA) != bindingValueSnapshot(f.rm.selectionBindings(a)) || bindingValueSnapshot(beforeB) != bindingValueSnapshot(f.rm.selectionBindings(b)) {
		t.Fatal("reuse replaced the original bindings")
	}
	// A changed permission is a new request, never borrowed old consent.
	f.a.agent = &batchExecutionAgent{started: make(chan *liveTestSession, 1)}
	f.b.agent = &batchExecutionAgent{started: make(chan *liveTestSession, 1)}
	changed, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "both", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(changed.ID, a, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	state, _ = f.rm.managementSnapshot()
	for _, id := range changed.Edges {
		if state.Edges[id].Reused {
			t.Fatal("old consent authorized changed permission")
		}
	}
}

func TestRelayWorkflowExecutionChangePreservesLocalBlocks(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	f.b.agent = &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	if err := f.rm.updateLive(func(s *relayLiveState) error {
		links := s.Links[relaySourceKey(a.Project, a.Session)]
		link := links[b.Project]
		link.Disabled, link.DeniedOperations = true, "query stop"
		links[b.Project] = link
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	card, err := f.a.bindingEditCard(a, "execution")
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	saved, err := f.rm.saveBulkForm(a, &CardFormSubmission{ID: form.ID, Values: map[string]string{
		"items": form.Fields[0].Options[0].Value, "action": "permission", "value": RelayWorkspace,
	}}, "bulk-preview")
	if err != nil {
		t.Fatal(err)
	}
	batch, err := f.rm.bulkBindingBatch(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	if f.rm.selectionBindings(a)[0].Local.Preset == RelayWorkspace {
		t.Fatal("changed before receiver approval")
	}
	if err := f.rm.approveBindingEdge(batch.Edges[0], b, true); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	link := f.rm.selectionBindings(a)[0].Local
	if link.Preset != RelayWorkspace || !link.Disabled || link.DeniedOperations != "query stop" {
		t.Fatal("permission change lost sender restrictions", link)
	}
}

func TestRelayWorkflowBulkBindingsOnlyChangeSelectedProjects(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, _ := workflowOwners(f)
	if err := f.rm.updateLive(func(s *relayLiveState) error {
		key := relaySourceKey(a.Project, a.Session)
		s.Links[key]["c"], s.Links[key]["d"] = s.Links[key]["b"], s.Links[key]["b"]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := f.rm.selectionBindings(a)
	for _, action := range []string{"permission", "unbind"} {
		var items []relayBulkItem
		for _, binding := range f.rm.selectionBindings(a) {
			b := binding
			items = append(items, relayBulkItem{ID: b.Key, Snapshot: bindingValueSnapshot(b), Binding: &b})
		}
		form, err := f.rm.newBulkForm(a, "bindings", "", items)
		if err != nil {
			t.Fatal(err)
		}
		sub := &CardFormSubmission{ID: form.ID + ":1", Values: map[string]string{"items": "b,c", "action": action, "value": "blocked"}}
		saved, err := f.rm.saveBulkForm(a, sub, "bulk-preview")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.rm.saveBulkForm(a, sub, "bulk-preview"); err == nil {
			t.Fatal("duplicate form accepted")
		}
		batch, err := f.rm.bulkBindingBatch(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
			t.Fatal(err)
		}
		if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
			t.Fatal(err)
		}
		current := f.rm.selectionBindings(a)
		if action == "permission" && len(current) != 3 {
			t.Fatal("block erased bindings")
		}
		if action == "unbind" && (len(current) != 1 || current[0].Key != "d") {
			t.Fatal("bulk unbind affected wrong projects")
		}
		if len(f.rm.liveTargets(a.Project, a.Session)) != 1 {
			t.Fatal("blocked bindings remained dispatchable")
		}
		for _, b := range current {
			if b.Key == "d" && bindingValueSnapshot(b) != bindingValueSnapshot(before[2]) {
				t.Fatal("unselected binding changed")
			}
		}
	}
}

func TestRelayWorkflowDirectoryAndAdminRequestsUseEachAppIdentity(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	f.b.SetAdminFrom("admin-b")
	b.User, b.Session = "admin-b", "test:b-chat:admin-b"
	f.b.sessions.GetOrCreateActive(b.Session)
	if err := f.rm.setManagedInstanceAdmin(a, true); err != nil {
		t.Fatal(err)
	}
	if got := f.rm.peerProjectList(b); len(got) != 1 || got[0] != "b" {
		t.Fatal("unapproved project got directory access", got)
	}
	catalog := func(owner relaypeer.Owner) []relayCatalogProject {
		t.Helper()
		value, err := f.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "catalog", Owner: owner})
		if err != nil {
			t.Fatal(err)
		}
		return value.([]relayCatalogProject)
	}
	if got := catalog(b); len(got) != 1 || got[0].Project != "b" {
		t.Fatal("management catalog bypassed directory authority", got)
	}
	forgedOwner := b
	forgedOwner.User = "admin"
	if _, err := f.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "catalog", Owner: forgedOwner}); err == nil {
		t.Fatal("management catalog accepted another App's administrator")
	}
	for _, role := range []string{"directory", "administrator"} {
		if err := f.rm.requestInstanceAccess(b, role); err != nil {
			t.Fatal(err)
		}
		f.rm.mu.RLock()
		var request relayAccessRequest
		for _, r := range f.rm.access.Requests {
			if r.Owner == b && r.Role == role && r.State == "pending" {
				request = r
			}
		}
		revision := strconv.FormatUint(f.rm.access.Revision, 10)
		f.rm.mu.RUnlock()
		principal := RelayInstanceAdmin{Project: b.Project, Platform: b.Platform, User: b.User}
		form := relayBulkForm{ID: "request-" + role, Kind: "requests", Owner: a, Batch: revision, Action: "approve", Selected: []string{request.ID}, Items: []relayBulkItem{{ID: request.ID, Principal: &principal, Snapshot: bindingValueSnapshot(request)}}}
		forged := form
		forged.Owner = b
		if err := f.rm.applyAccessForm(forged); err == nil {
			t.Fatal("applicant promoted itself")
		}
		if err := f.rm.applyAccessForm(form); err != nil {
			t.Fatal(err)
		}
		if err := f.rm.applyAccessForm(form); err != nil {
			t.Fatal("repeated approval not idempotent", err)
		}
		if !slices.Contains(f.rm.peerProjectList(b), "a") {
			t.Fatal("approved directory does not list other projects")
		}
		if got := catalog(b); len(got) != 2 {
			t.Fatal("approved management catalog omitted projects", got)
		}
		if f.rm.instanceAuthority(b) != (role == "administrator") {
			t.Fatal("directory and administrator roles confused")
		}
		if len(f.rm.selectionBindings(b)) != 0 {
			t.Fatal("role grant copied bindings")
		}
	}
}

func TestRelayWorkflowBulkApprovalCannotApproveAnotherProject(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, b := workflowOwners(f)
	batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "both", RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	card, err := f.b.approvalBatchForm(b, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	sub := &CardFormSubmission{ID: form.ID, Values: map[string]string{"action": "approve"}}
	if _, err = f.rm.saveBulkForm(a, sub, "bulk-all"); err == nil {
		t.Fatal("foreign approval form accepted")
	}
	saved, err := f.rm.saveBulkForm(b, sub, "bulk-all")
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Selected) != 1 {
		t.Fatal("batch included a redundant source approval for the receiver's offer")
	}
	if _, err = f.b.confirmBulk(b, saved.ID); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	state, _ := f.rm.managementSnapshot()
	for _, id := range batch.Edges {
		edge := state.Edges[id]
		if edge.Intent.Source.Project == "b" && (edge.TargetOwner == nil || *edge.TargetOwner != a || !edge.Intent.ReceiverOffered) {
			t.Fatal("initiator's receiver offer was lost or attributed to the other project's approval")
		}
	}
}
