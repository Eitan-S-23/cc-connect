package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayBindingsCardShowsConfirmedLocalDirectionsAndPermissions(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.a.agent = &batchExecutionAgent{}
	f.b.agent = &batchExecutionAgent{}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	if err := f.rm.registerInbox("a", relayInbox{Platform: "test", SessionKey: owner.Session, UserID: owner.User}); err != nil {
		t.Fatal(err)
	}
	f.rm.mu.RLock()
	inboxB := f.rm.live.Inboxes["b"]
	f.rm.mu.RUnlock()
	if err := f.rm.bindLive("b", inboxB, "a"); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.updateLive(func(state *relayLiveState) error {
		forwardKey := relaySourceKey("a", owner.Session)
		forward := state.Links[forwardKey]["b"]
		forward.Preset = RelayReadOnly
		state.Links[forwardKey]["b"] = forward
		reverseKey := relaySourceKey("b", inboxB.SessionKey)
		reverse := state.Links[reverseKey]["a"]
		reverse.Preset = RelayWorkspace
		state.Links[reverseKey]["a"] = reverse
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	text := f.a.relayBindingsCard(owner, 0).RenderText()
	if !strings.Contains(text, "<text_tag color='green'>Bidirectional</text_tag>") || !strings.Contains(text, "a@This instance ↔ b@This instance") {
		t.Fatal("confirmed reverse binding was not shown as bidirectional", text)
	}
	if !strings.Contains(text, "**a@This instance → b@This instance**\nExecution permission: Read only") || !strings.Contains(text, "**b@This instance → a@This instance**\nExecution permission: Workspace access") {
		t.Fatal("the two directions did not retain their independent permissions", text)
	}

	if err := f.rm.updateLive(func(state *relayLiveState) error {
		delete(state.Links[relaySourceKey("b", inboxB.SessionKey)], "a")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	text = f.a.relayBindingsCard(owner, 0).RenderText()
	if !strings.Contains(text, "a@This instance → b@This instance") || !strings.Contains(text, "One-way") || strings.Contains(text, "↔") {
		t.Fatal("a missing reverse binding was not shown as one-way", text)
	}
}

func TestRelayBindingsCardShowsCrossInstanceDirectionOnlyAfterBothApprovals(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}

	complete := func(coordinator *RelayManager, batch relayBindingBatch) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, fixture := range fixtures {
				state, err := fixture.rm.managementSnapshot()
				if err != nil {
					t.Fatal(err)
				}
				for id, edge := range state.Edges {
					if fixture.b.canApproveEdge(owner, edge) {
						if err := fixture.rm.approveBindingEdge(id, owner, true); err != nil {
							t.Fatal(err)
						}
					}
				}
				fixture.rm.pollBindingEdges()
			}
			state, err := coordinator.managementSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			if state.Batches[batch.ID].State == "ready" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("independently approved binding batch did not converge")
	}

	forward, err := fixtures[0].rm.createBindingBatch(owner, []relayProjectRef{{Node: fixtures[1].rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixtures[0].rm.confirmBindingBatch(forward.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	complete(fixtures[0].rm, forward)

	reverse, err := fixtures[1].rm.createBindingBatch(owner, []relayProjectRef{{Node: fixtures[0].rm.tasks.Node, Project: "b"}}, "forward", RelayWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixtures[1].rm.confirmBindingBatch(reverse.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	complete(fixtures[1].rm, reverse)

	text := fixtures[0].b.relayBindingsCard(owner, 0).RenderText()
	if !strings.Contains(text, "<text_tag color='green'>Bidirectional</text_tag>") || !strings.Contains(text, "↔") {
		t.Fatal("cross-instance reverse grant was not shown after both approvals", text)
	}
	if !strings.Contains(text, "Execution permission: Read only") || !strings.Contains(text, "Execution permission: Workspace access") {
		t.Fatal("cross-instance permission levels were merged", text)
	}
}

func TestRelayBindingsCardDoesNotInferUnknownRemoteReverseDirection(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	ownerRef := bindingOwnerRef(f.rm, owner)
	target := relayProjectRef{Node: "unseen-peer", Project: "b"}
	display, state := f.a.reverseBindingDirection(owner, ownerRef, target, relayManagementState{Edges: map[string]relayManagedEdge{}})
	if display != nil || state != bindingReverseUnknown {
		t.Fatalf("unknown remote topology was inferred as a relationship: display=%+v state=%s", display, state)
	}
	pending := relayManagedEdge{Intent: relayBindingIntent{Source: target, Target: ownerRef, Preset: RelayReadOnly, Expires: time.Now().Add(time.Hour)}, State: "target_approval"}
	display, state = f.a.reverseBindingDirection(owner, ownerRef, target, relayManagementState{Edges: map[string]relayManagedEdge{"pending": pending}})
	if display == nil || state != bindingReversePending {
		t.Fatalf("pending reverse request was not distinguished: display=%+v state=%s", display, state)
	}
	pending.Problem = "needs_pairing"
	display, _ = f.a.reverseBindingDirection(owner, ownerRef, target, relayManagementState{Edges: map[string]relayManagedEdge{"pending": pending}})
	if display == nil || display.status != f.a.i18n.T("relay_pair_required") {
		t.Fatalf("missing direct pairing was hidden by generic approval status: display=%+v", display)
	}
}
