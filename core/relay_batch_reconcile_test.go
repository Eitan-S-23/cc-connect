package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type managedNetworkTest struct {
	fixtures                    []*liveFixture
	coordinator, source, target *RelayManager
	owner                       relaypeer.Owner
	batch                       relayBindingBatch
	id                          string
}

// All transport, grants and route stores are real; only agent execution is stubbed.
func newManagedNetworkTest(t *testing.T, nodes, coordinator, source, target int, expiry time.Duration) *managedNetworkTest {
	t.Helper()
	fixtures, _ := newBatchNetwork(t, nodes)
	for _, f := range fixtures {
		f.rm.managementPollMu.Lock()
		t.Cleanup(f.rm.managementPollMu.Unlock)
	}
	n := &managedNetworkTest{fixtures: fixtures, coordinator: fixtures[coordinator].rm, source: fixtures[source].rm, target: fixtures[target].rm,
		owner: relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}}
	var selected []relayProjectRef
	for j, f := range fixtures {
		if j != coordinator {
			selected = append(selected, relayProjectRef{Node: f.rm.tasks.Node, Project: "b"})
		}
	}
	var err error
	n.batch, err = n.coordinator.createBindingBatch(n.owner, selected, "all", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	state := batchState(t, n.coordinator)
	for _, id := range n.batch.Edges {
		e := state.Edges[id]
		if e.Intent.Source.Node == n.source.tasks.Node && e.Intent.Target.Node == n.target.tasks.Node {
			n.id = id
		}
	}
	if n.id == "" {
		t.Fatal("missing directed relationship")
	}
	if expiry > 0 {
		old := n.id
		if err := n.coordinator.updateManagement(func(s *relayManagementState) error {
			e := s.Edges[old]
			e.Intent.Expires = time.Now().Add(expiry)
			e.Intent.ID = bindingIntentID(e.Intent)
			n.id = e.Intent.ID
			delete(s.Edges, old)
			s.Edges[n.id] = e
			b := s.Batches[n.batch.ID]
			for j, id := range b.Edges {
				if id == old {
					b.Edges[j] = n.id
				}
			}
			s.Batches[b.ID] = b
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.coordinator.confirmBindingBatch(n.batch.ID, n.owner, false); err != nil {
		t.Fatal(err)
	}
	if n.coordinator != n.source {
		n.advance(t, n.coordinator)
	}
	if err := n.source.approveBindingEdge(n.id, n.owner, true); err != nil {
		t.Fatal(err)
	}
	n.advance(t, n.source)
	if err := n.target.approveBindingEdge(n.id, n.owner, true); err != nil {
		t.Fatal(err)
	}
	if err := n.target.applyManagedBinding(n.id, nil); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *managedNetworkTest) advance(t *testing.T, rm *RelayManager) {
	t.Helper()
	if err := rm.advanceBindingEdge(context.Background(), batchState(t, rm).Edges[n.id]); err != nil {
		t.Fatal(err)
	}
}

func hasManagedTestBinding(rm *RelayManager, id string) bool {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	for _, group := range rm.remote.Bindings {
		for _, b := range group {
			if b.ManagedID == id {
				return true
			}
		}
	}
	return false
}

func (n *managedNetworkTest) grant(t *testing.T, expected bool) {
	t.Helper()
	err := n.target.peers.CheckBindingExecution(n.source.tasks.Node, "b", "b", RelayReadOnly, n.id)
	if (err == nil) != expected {
		t.Fatalf("grant present=%v, want=%v: %v", err == nil, expected, err)
	}
}

func pollManagedTest(rm *RelayManager) {
	rm.managementPollMu.Unlock()
	defer rm.managementPollMu.Lock()
	rm.pollBindingEdges()
}

func TestRelayBatchCancelReconcilesAfterFourOfflineAttempts(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "not committed", true: "committed"}[committed], func(t *testing.T) {
			n := newManagedNetworkTest(t, 2, 0, 1, 0, 0)
			if committed {
				n.advance(t, n.source)
			}
			if err := n.target.confirmBindingBatch(n.batch.ID, n.owner, true); err != nil {
				t.Fatal(err)
			}
			if err := n.target.pauseManagedPeer(n.source.tasks.Node, true); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				n.target.syncBindingCancellation(context.Background(), batchState(t, n.target).Edges[n.id])
			}
			e := batchState(t, n.target).Edges[n.id]
			if !e.CancelPending || e.CancelAttempts != 4 || e.GrantCleanupPending {
				t.Fatal("offline cancellation discarded its uncertainty")
			}
			card, err := n.fixtures[0].b.bindingBatchCard(n.batch.ID, n.owner)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(card.RenderText(), n.fixtures[0].b.i18n.T("relay_cancel_unconfirmed")) {
				t.Fatal("card falsely confirmed cancellation")
			}
			if err := n.target.pauseManagedPeer(n.source.tasks.Node, false); err != nil {
				t.Fatal(err)
			}
			liveWait(t, func() bool {
				return n.target.peers.Online(n.source.tasks.Node) && batchState(t, n.target).Edges[n.id].CancelAttempts == 0
			})
			if committed {
				// A late commit must resolve the receiver's unconfirmed cancellation.
				n.source.syncBindingCommit(context.Background(), batchState(t, n.source).Edges[n.id])
				if e := batchState(t, n.target).Edges[n.id]; e.State != "ready" || e.CancelPending {
					t.Fatal("late commit lost an effective binding")
				}
				n.grant(t, true)
			} else {
				n.target.syncBindingCancellation(context.Background(), batchState(t, n.target).Edges[n.id])
				if err := n.target.cleanupBindingEffects(n.id); err != nil {
					t.Fatal(err)
				}
				if e := batchState(t, n.target).Edges[n.id]; e.CancelPending || e.State != "cancelled" {
					t.Fatal("reconnect did not confirm cancellation")
				}
				n.grant(t, false)
			}
		})
	}
}

func TestRelayBatchExpiredReceiverPreservesAlreadyCommittedSource(t *testing.T) {
	n := newManagedNetworkTest(t, 2, 0, 1, 0, 2*time.Second)
	n.advance(t, n.source)
	expires := batchState(t, n.target).Edges[n.id].Intent.Expires
	<-time.After(time.Until(expires) + time.Millisecond)
	pollManagedTest(n.target)
	e := batchState(t, n.target).Edges[n.id]
	if e.State != "expired" || !e.CancelPending || e.GrantCleanupPending {
		t.Fatalf("expiry skipped source reconciliation: %+v", e)
	}
	n.target.syncBindingCancellation(context.Background(), e)
	n.source.syncBindingCommit(context.Background(), batchState(t, n.source).Edges[n.id])
	if batchState(t, n.target).Edges[n.id].State != "ready" || batchState(t, n.source).Edges[n.id].CommitPending {
		t.Fatal("expiry race failed to converge")
	}
	n.grant(t, true)
}

func TestRelayBatchLateReceiverRejectionChecksSourceOutcome(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "committed"}[committed], func(t *testing.T) {
			n := newManagedNetworkTest(t, 3, 0, 1, 2, 0)
			if committed {
				n.advance(t, n.source)
			}
			if err := n.target.approveBindingEdge(n.id, n.owner, false); err != nil {
				t.Fatal(err)
			}
			e := batchState(t, n.target).Edges[n.id]
			if !e.CancelPending || e.GrantCleanupPending {
				t.Fatal("late rejection immediately revoked a possible effect")
			}
			n.target.syncBindingCancellation(context.Background(), e)
			if committed {
				n.source.syncBindingCommit(context.Background(), batchState(t, n.source).Edges[n.id])
				if batchState(t, n.target).Edges[n.id].State != "ready" {
					t.Fatal("receiver did not preserve confirmed source effect")
				}
			} else {
				if err := n.target.cleanupBindingEffects(n.id); err != nil {
					t.Fatal(err)
				}
				if hasManagedTestBinding(n.source, n.id) {
					t.Fatal("rejected edge created a source binding")
				}
			}
			n.grant(t, committed)
		})
	}
}

func TestRelayBatchUnpairCoordinatorPreservesIndependentCompletion(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "committed"}[committed], func(t *testing.T) {
			n := newManagedNetworkTest(t, 3, 0, 1, 2, 0)
			if committed {
				n.advance(t, n.source)
			}
			if err := n.source.unpairManagedPeer(n.coordinator.tasks.Node); err != nil {
				t.Fatal(err)
			}
			e := batchState(t, n.source).Edges[n.id]
			if committed {
				if e.State != "ready" || !e.CommitPending {
					t.Fatal("unpairing coordinator erased independent completion")
				}
				n.source.syncBindingCommit(context.Background(), e)
				if batchState(t, n.target).Edges[n.id].State != "ready" {
					t.Fatal("receiver never learned completion")
				}
			} else {
				if !e.CancelPending {
					t.Fatal("unpairing coordinator abandoned receiver cleanup")
				}
				n.source.syncBindingCancellation(context.Background(), e)
				if err := n.target.cleanupBindingEffects(n.id); err != nil {
					t.Fatal(err)
				}
			}
			n.grant(t, committed)
		})
	}
}

func TestRelayBatchRecoversEffectBeforeBackoffAndNeverReopensTerminal(t *testing.T) {
	n := newManagedNetworkTest(t, 2, 0, 0, 1, 0)
	before := batchState(t, n.source).Edges[n.id]
	n.advance(t, n.source)
	if err := n.source.updateManagement(func(s *relayManagementState) error {
		before.Next = time.Now().Add(time.Hour)
		s.Edges[n.id] = before
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pollManagedTest(n.source)
	if e := batchState(t, n.source).Edges[n.id]; e.State != "ready" || !e.CommitPending {
		t.Fatal("network backoff delayed local durable recovery")
	}
	n.source.syncBindingCommit(context.Background(), batchState(t, n.source).Edges[n.id])
	if err := n.source.confirmBindingBatch(n.batch.ID, n.owner, true); err != nil {
		t.Fatal(err)
	}
	if batchState(t, n.source).Edges[n.id].CommitPending {
		t.Fatal("old cancel callback restarted a completed commit")
	}
	if err := n.source.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[n.id]
		e.State = "expired"
		s.Edges[n.id] = e
		b := s.Batches[n.batch.ID]
		b.State = "pending"
		s.Batches[b.ID] = b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := n.source.confirmBindingBatch(n.batch.ID, n.owner, true); err != nil {
		t.Fatal(err)
	}
	if e := batchState(t, n.source).Edges[n.id]; e.State != "expired" || e.CommitPending {
		t.Fatal("old action resurrected a terminal relationship")
	}
}

func TestRelayBatchPreviewCannotBeApprovedWithoutConfirmation(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	f.b.agent = &relayPresetTestAgent{liveTestAgent: f.agent}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	b, err := f.rm.createBindingBatch(owner, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.approveBindingEdge(b.Edges[0], owner, true); err == nil {
		t.Fatal("approval bypassed batch preview")
	}
	if e := batchState(t, f.rm).Edges[b.Edges[0]]; e.State != "preview" || e.SourceOwner != nil {
		t.Fatal("unconfirmed preview acquired consent")
	}
}
