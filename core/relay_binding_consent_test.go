package core

import (
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayInitiatorConsentLocalDirections(t *testing.T) {
	for _, mode := range []string{"forward", "reverse", "both"} {
		t.Run(mode, func(t *testing.T) {
			f := newLiveFixture(t)
			if err := f.rm.ensurePeers(); err != nil {
				t.Fatal(err)
			}
			a, b := workflowOwners(f)
			for _, owner := range []relaypeer.Owner{a, b} {
				if err := f.rm.registerInbox(owner.Project, relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}); err != nil {
					t.Fatal(err)
				}
			}
			batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, mode, RelayFullAccess)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				f.rm.pollBindingEdges()
			}
			state, _ := f.rm.managementSnapshot()
			if len(f.a.approvalItems(a, state, "")) != 0 {
				t.Fatal("initiator was asked to approve its own submitted scope")
			}
			approvals := f.b.approvalItems(b, state, "")
			want := 1
			if mode == "reverse" {
				want = 0
			}
			if len(approvals) != want {
				t.Fatalf("receiver approvals=%d, want %d", len(approvals), want)
			}
			for _, item := range approvals {
				if err = f.rm.approveBindingEdge(item.ID, b, true); err != nil {
					t.Fatal(err)
				}
			}
			for range 3 {
				f.rm.pollBindingEdges()
			}
			state, _ = f.rm.managementSnapshot()
			if state.Batches[batch.ID].State != "ready" {
				t.Fatal("one approval did not complete the selected directions", state.Edges)
			}
			if len(f.a.approvalItems(a, state, ""))+len(f.b.approvalItems(b, state, "")) != 0 {
				t.Fatal("approval loop reopened")
			}
			for range 3 {
				if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
					t.Fatal(err)
				}
			}
			wantA, wantB := 1, 1
			if mode == "forward" {
				wantB = 0
			}
			if mode == "reverse" {
				wantA = 0
			}
			if len(f.rm.selectionBindings(a)) != wantA || len(f.rm.selectionBindings(b)) != wantB {
				t.Fatal("binding directions differ from the submitted scope")
			}
		})
	}
}

func TestRelayInitiatorConsentRemoteBothNeedsOnlyReceiverApproval(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	left, right := fixtures[0], fixtures[1]
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	batch, err := left.rm.createBindingBatch(owner, []relayProjectRef{{Node: right.rm.tasks.Node, Project: "b"}}, "both", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = left.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	approved := false
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range fixtures {
			f.rm.pollBindingEdges()
		}
		state, _ := left.rm.managementSnapshot()
		if len(left.b.approvalItems(owner, state, "")) != 0 {
			t.Fatal("reverse permission requested approval from its initiator")
		}
		state, _ = right.rm.managementSnapshot()
		items := right.b.approvalItems(owner, state, "")
		if len(items) > 0 {
			if approved || len(items) != 1 {
				t.Fatal("remote approval repeated or included the offered direction")
			}
			if err = right.rm.approveBindingEdge(items[0].ID, owner, true); err != nil {
				t.Fatal(err)
			}
			approved = true
		}
		state, _ = left.rm.managementSnapshot()
		if state.Batches[batch.ID].State == "ready" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, _ := left.rm.managementSnapshot()
	if !approved || state.Batches[batch.ID].State != "ready" {
		t.Fatal("bidirectional consent did not converge", state.Edges)
	}
	for _, f := range fixtures {
		if len(f.rm.selectionBindings(owner)) != 1 {
			t.Fatal("exact reverse or forward effect missing")
		}
		state, _ = f.rm.managementSnapshot()
		if len(f.b.approvalItems(owner, state, "")) != 0 {
			t.Fatal("a completed direction still asks for approval")
		}
	}
}
