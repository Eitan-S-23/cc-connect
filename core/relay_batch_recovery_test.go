package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func batchState(t *testing.T, rm *RelayManager) relayManagementState {
	t.Helper()
	state, err := rm.managementSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func restartBatchFixture(t *testing.T, f *liveFixture) {
	t.Helper()
	dir := filepath.Dir(f.rm.livePath)
	if err := f.rm.Close(); err != nil {
		t.Fatal(err)
	}
	f.rm = NewRelayManager(dir)
	for _, engine := range []*Engine{f.a, f.b} {
		engine.SetRelayManager(f.rm)
		f.rm.RegisterEngine(engine.name, engine)
	}
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
}

func TestRelayBatchRestartRetainsConsentAndCommittedBinding(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	f.b.agent = &relayPresetTestAgent{liveTestAgent: f.agent}
	source := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	target := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(source.Session)
	f.b.sessions.GetOrCreateActive(target.Session)
	batch, err := f.rm.createBindingBatch(source, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, source, false); err != nil {
		t.Fatal(err)
	}
	restartBatchFixture(t, f)
	f.rm.pollBindingEdges()
	edge := batchState(t, f.rm).Edges[batch.Edges[0]]
	if edge.SourceOwner == nil || *edge.SourceOwner != source || edge.TargetOwner != nil || len(f.rm.liveTargets("a", source.Session)) != 0 {
		t.Fatal("restart lost source consent or invented receiver consent")
	}
	// Keep the poller from completing the edge between the two journal snapshots.
	f.rm.managementPollMu.Lock()
	if err := f.rm.approveBindingEdge(edge.Intent.ID, target, true); err != nil {
		f.rm.managementPollMu.Unlock()
		t.Fatal(err)
	}
	beforeEffect := batchState(t, f.rm)
	if err := f.rm.applyManagedBinding(edge.Intent.ID, nil); err != nil {
		f.rm.managementPollMu.Unlock()
		t.Fatal(err)
	}
	// Recreate a crash after relay_live.json was saved but before the journal commit.
	err = f.rm.updateManagement(func(s *relayManagementState) error { *s = beforeEffect; return nil })
	f.rm.managementPollMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	restartBatchFixture(t, f)
	f.rm.pollBindingEdges()
	state := batchState(t, f.rm)
	if state.Edges[edge.Intent.ID].State != "ready" || state.Batches[batch.ID].State != "ready" || len(f.rm.liveTargets("a", source.Session)) != 1 {
		t.Fatal("restart did not recover the existing binding")
	}
	if err := f.rm.confirmBindingBatch(batch.ID, source, true); err != nil {
		t.Fatal(err)
	}
	if len(f.rm.liveTargets("a", source.Session)) != 1 {
		t.Fatal("cancelling the completed batch removed an effective binding")
	}
}

func TestRelayBatchFailedJournalDoesNotPublishConfirmation(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	batch, err := f.rm.createBindingBatch(owner, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, owner, false); err == nil {
		t.Fatal("confirmation succeeded with an unavailable journal")
	}
	state := batchState(t, f.rm)
	if state.Batches[batch.ID].State != "preview" || state.Edges[batch.Edges[0]].SourceOwner != nil {
		t.Fatal("failed journal write published an uncommitted approval")
	}
}

func TestRelayBatchRecoversPendingReceiverCommit(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	for _, f := range fixtures {
		f.rm.managementPollMu.Lock()
		defer f.rm.managementPollMu.Unlock()
	}
	source, target := fixtures[0].rm, fixtures[1].rm
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	batch, err := source.createBindingBatch(owner, []relayProjectRef{{Node: target.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	id := batch.Edges[0]
	if err := source.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if err := source.advanceBindingEdge(context.Background(), batchState(t, source).Edges[id]); err != nil {
		t.Fatal(err)
	}
	if err := target.approveBindingEdge(id, owner, true); err != nil {
		t.Fatal(err)
	}
	if err := target.applyManagedBinding(id, nil); err != nil {
		t.Fatal(err)
	}
	beforeEffect := batchState(t, source)
	if err := source.advanceBindingEdge(context.Background(), beforeEffect.Edges[id]); err != nil {
		t.Fatal(err)
	}
	if err := source.updateManagement(func(s *relayManagementState) error { *s = beforeEffect; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := source.applyManagedBinding(id, nil); err != nil {
		t.Fatal(err)
	}
	edge := batchState(t, source).Edges[id]
	if edge.State != "ready" || !edge.CommitPending {
		t.Fatal("recovered binding lost the pending receiver acknowledgement")
	}
	source.syncBindingCommit(context.Background(), edge)
	if batchState(t, source).Edges[id].CommitPending || batchState(t, target).Edges[id].State != "ready" {
		t.Fatal("recovered relationship did not converge at both ends")
	}
}

func TestRelayBatchCoordinatorReceiverAcceptsSourceCancellation(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	for _, f := range fixtures {
		f.rm.managementPollMu.Lock()
		defer f.rm.managementPollMu.Unlock()
	}
	target, source := fixtures[0].rm, fixtures[1].rm
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	batch, err := target.createBindingBatch(owner, []relayProjectRef{{Node: source.tasks.Node, Project: "b"}}, "reverse", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	id := batch.Edges[0]
	for _, step := range []func() error{
		func() error { return target.confirmBindingBatch(batch.ID, owner, false) },
		func() error { return target.advanceBindingEdge(context.Background(), batchState(t, target).Edges[id]) },
		func() error { return source.approveBindingEdge(id, owner, true) },
		func() error { return source.advanceBindingEdge(context.Background(), batchState(t, source).Edges[id]) },
		func() error { return target.approveBindingEdge(id, owner, true) },
		func() error { return target.applyManagedBinding(id, nil) },
		func() error { return source.approveBindingEdge(id, owner, false) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	source.syncBindingCancellation(context.Background(), batchState(t, source).Edges[id])
	edge := batchState(t, target).Edges[id]
	if batchState(t, source).Edges[id].CancelPending || edge.State != "cancelled" || !edge.GrantCleanupPending {
		t.Fatal("coordinator rejected its source's cancellation or retained approval")
	}
	// A lost grant-completion checkpoint must not prevent confirmed cleanup.
	if err := target.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[id]
		e.TargetReady = false
		e.CancelPending = false
		e.Next = time.Time{}
		s.Edges[id] = e
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	target.managementPollMu.Unlock()
	cleaned := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		target.pollBindingEdges()
		cleaned = target.peers.CheckBindingExecution(source.tasks.Node, "b", "b", RelayReadOnly, id) != nil
		if cleaned {
			break
		}
		time.Sleep(time.Millisecond)
	}
	target.managementPollMu.Lock()
	if !cleaned {
		t.Fatal("cancellation left a grant active after its journal checkpoint was lost")
	}
}

func TestRelayBatchCoordinatorCancellationPreservesCommittedSource(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	for _, f := range fixtures {
		f.rm.managementPollMu.Lock()
		defer f.rm.managementPollMu.Unlock()
	}
	target, source := fixtures[0].rm, fixtures[1].rm
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	batch, err := target.createBindingBatch(owner, []relayProjectRef{{Node: source.tasks.Node, Project: "b"}}, "reverse", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	id := batch.Edges[0]
	for _, step := range []func() error{
		func() error { return target.confirmBindingBatch(batch.ID, owner, false) },
		func() error { return target.advanceBindingEdge(context.Background(), batchState(t, target).Edges[id]) },
		func() error { return source.approveBindingEdge(id, owner, true) },
		func() error { return source.advanceBindingEdge(context.Background(), batchState(t, source).Edges[id]) },
		func() error { return target.approveBindingEdge(id, owner, true) },
		func() error { return target.applyManagedBinding(id, nil) },
		func() error { return source.advanceBindingEdge(context.Background(), batchState(t, source).Edges[id]) },
		func() error { return target.confirmBindingBatch(batch.ID, owner, true) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	edge := batchState(t, target).Edges[id]
	if edge.GrantCleanupPending || !edge.CancelPending {
		t.Fatal("coordinator revoked the grant before learning the source outcome")
	}
	target.syncBindingCancellation(context.Background(), edge)
	edge = batchState(t, target).Edges[id]
	if edge.State != "ready" || edge.CancelPending || edge.GrantCleanupPending {
		t.Fatal("completed source relationship was cancelled by a delayed callback")
	}
	if err := target.peers.CheckBindingExecution(source.tasks.Node, "b", "b", RelayReadOnly, id); err != nil {
		t.Fatalf("effective receiver grant was lost: %v", err)
	}
	// A later authoritative expiry is not a successful completion receipt.
	if err := target.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[id]
		e.State = "expired"
		s.Edges[id] = e
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	source.syncBindingCommit(context.Background(), batchState(t, source).Edges[id])
	edge = batchState(t, source).Edges[id]
	if edge.State != "expired" || edge.CommitPending {
		t.Fatal("source treated the receiver's expired state as a ready acknowledgement")
	}
	if err := source.cleanupBindingEffects(id); err != nil {
		t.Fatal(err)
	}
	if hasManagedTestBinding(source, id) {
		t.Fatal("receiver terminal receipt retained the source binding")
	}
}
