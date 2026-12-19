package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayOfferedBindingAfterWorkspaceChange(t *testing.T) {
	for _, scenario := range []string{"cold", "previously-checked", "disabled", "changed-permission", "revoked-admin", "moved-source"} {
		t.Run(scenario, func(t *testing.T) {
			f := newLiveFixture(t)
			if err := f.rm.ensurePeers(); err != nil {
				t.Fatal(err)
			}
			a, b := workflowOwners(f)
			for _, o := range []relaypeer.Owner{a, b} {
				if err := f.rm.registerInbox(o.Project, relayInbox{Platform: o.Platform, SessionKey: o.Session, UserID: o.User}); err != nil {
					t.Fatal(err)
				}
			}
			submit := func(preset string) string {
				batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: b.Project}}, "reverse", preset)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
					t.Fatal(err)
				}
				return batch.Edges[0]
			}
			old := submit(RelayFullAccess)
			f.rm.pollBindingEdges()
			initial, _ := f.rm.managementSnapshot()
			if initial.Edges[old].State != "ready" {
				t.Fatal("fixture has no existing relationship")
			}
			if err := f.rm.updateLive(func(l *relayLiveState) error {
				links := l.Links[relaySourceKey(b.Project, b.Session)]
				link := links[a.Project]
				link.DeniedOperations = "artifact"
				link.Disabled = scenario == "disabled"
				links[a.Project] = link
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			preset := RelayFullAccess
			switch scenario {
			case "cold":
				// A workspace switch creates a fresh session store, not a new inbox.
				f.b.sessions = NewSessionManager("")
			case "changed-permission":
				f.a.agent = &batchExecutionAgent{started: make(chan *liveTestSession, 1)}
				preset = RelayReadOnly
			case "revoked-admin":
				f.b.SetAdminFrom("different-admin")
			case "moved-source":
				if err := f.rm.registerInbox(b.Project, relayInbox{Platform: b.Platform, SessionKey: "test:moved:admin", UserID: b.User}); err != nil {
					t.Fatal(err)
				}
			}
			before := bindingValueSnapshot(f.rm.selectionBindings(b))
			id := submit(preset)
			if scenario == "previously-checked" || scenario == "changed-permission" {
				if err := f.rm.updateManagedEdge(id, func(edge *relayManagedEdge) {
					edge.ReuseChecked = true
					edge.Problem = "waiting_for_authority_or_connection"
				}); err != nil {
					t.Fatal(err)
				}
			}
			f.rm.pollBindingEdges()
			f.rm.deliverBindingNotices()
			state, err := f.rm.managementSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			edge := state.Edges[id]
			if before != bindingValueSnapshot(f.rm.selectionBindings(b)) {
				t.Fatal("replaced the existing binding or its restrictions")
			}
			switch scenario {
			case "cold", "previously-checked":
				if !edge.Reused || edge.State != "ready" || edge.Problem != "" || state.Batches[edge.Intent.Batch].State != "ready" || len(f.b.approvalItems(b, state, "")) != 0 || len(f.pb.getSent()) != 0 {
					t.Fatalf("identical offer prompted the sender: state=%s reused=%v notices=%d", edge.State, edge.Reused, len(f.pb.getSent()))
				}
				if scenario == "cold" && f.b.sessions.ActiveSessionID(b.Session) != "" {
					t.Fatal("reuse created a session")
				}
			default:
				if edge.Reused || edge.State == "ready" {
					t.Fatal("reused an invalid or different binding")
				}
				if scenario == "changed-permission" {
					if edge.Problem != "" || f.a.pendingBindingStatus(edge) != f.a.i18n.T("relay_pending_outgoing") {
						t.Fatal("the sender is available but the approval still reports a route check")
					}
					items := f.b.approvalItems(b, state, "")
					if len(items) != 1 || !strings.Contains(items[0].Label, "outgoing") || !strings.Contains(strings.Join(f.pb.getSent(), " "), "outgoing") {
						t.Fatal("no explanation of the sender's outgoing binding change")
					}
				}
			}
		})
	}
}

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
