package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayBatchAllToAllHasSixIndependentDirections(t *testing.T) {
	members := []relayProjectRef{{Node: "one", Project: "a"}, {Node: "one", Project: "b"}, {Node: "two", Project: "c"}}
	for mode, want := range map[string]int{"forward": 2, "reverse": 2, "both": 4, "all": 6} {
		edges, err := relayBindingEdges(members, mode)
		if err != nil || len(edges) != want {
			t.Fatalf("mode %s: %d %v", mode, len(edges), err)
		}
		seen := map[[2]relayProjectRef]bool{}
		for _, edge := range edges {
			if edge[0] == edge[1] || seen[edge] {
				t.Fatal("self or duplicate relationship")
			}
			seen[edge] = true
		}
	}
	if _, err := relayBindingEdges([]relayProjectRef{members[0], members[0]}, "all"); err == nil {
		t.Fatal("duplicate stable identity accepted")
	}
}

func TestRelayBindingEdgesAcceptHundredOtherProjectsInEveryDirection(t *testing.T) {
	var members []relayProjectRef
	for n := 0; n <= 101; n++ {
		members = append(members, relayProjectRef{Node: "one", Project: fmt.Sprintf("p%03d", n)})
	}
	for _, mode := range []string{"forward", "reverse", "both", "all"} {
		if _, err := relayBindingEdges(members[:101], mode); err != nil {
			t.Fatal(mode, "rejected a current project with 100 others:", err)
		}
		if _, err := relayBindingEdges(members, mode); err == nil {
			t.Fatal(mode, "accepted more than 100 other projects")
		}
	}
}

type relayPresetTestAgent struct {
	*liveTestAgent
	clones chan *liveTestAgent
}

func (*relayPresetTestAgent) RelayExecutionPresets() []string {
	return []string{RelayReadOnly, RelayWorkspace, RelayFullAccess}
}
func (a *relayPresetTestAgent) NewRelayExecutionAgent(string) (Agent, error) {
	clone := &liveTestAgent{session: a.session}
	a.clones <- clone
	return clone, nil
}

func TestCUJ_RelayBatchApprovalsPrecedeIsolatedExecution(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.SetLiveEnabled(true); err != nil {
		t.Fatal(err)
	}
	capable := &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	f.b.agent = capable
	aOwner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	bOwner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(aOwner.Session)
	f.b.sessions.GetOrCreateActive(bOwner.Session)
	batch, err := f.rm.createBindingBatch(aOwner, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, aOwner, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	if len(f.rm.liveTargets("a", aOwner.Session)) != 0 {
		t.Fatal("source approval changed the target's binding before target consent")
	}
	if err = f.rm.approveBindingEdge(batch.Edges[0], aOwner, true); err != nil {
		t.Fatal(err)
	}
	if len(f.rm.liveTargets("a", aOwner.Session)) != 0 {
		t.Fatal("source administrator approved for another project")
	}
	if err = f.rm.approveBindingEdge(batch.Edges[0], bOwner, true); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	if len(f.rm.liveTargets("a", aOwner.Session)) != 1 {
		t.Fatal("both approvals did not create the relationship")
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.rm.Send(context.Background(), RelayRequest{From: "a", To: "b", SessionKey: aOwner.Session, Message: "isolated read"})
		done <- err
	}()
	liveAwaitPrompt(t, f.as)
	clone := <-capable.clones
	if clone.resume != "" || f.agent.starts.Load() != 0 {
		t.Fatal("relay resumed or started the daily chat agent")
	}
	joined := strings.Join(clone.env, "\n")
	if !strings.Contains(joined, "CC_SESSION_KEY=relay-execution:") || strings.Contains(joined, bOwner.Session) {
		t.Fatal("isolated task inherited daily chat command authority")
	}
	f.as.events <- Event{Type: EventPermissionRequest, RequestID: "elevate", ToolName: "write"}
	select {
	case result := <-f.as.permissions:
		if result.Behavior != "deny" {
			t.Fatal("restricted task escalated")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("permission escalation was not resolved")
	}
	f.as.events <- Event{Type: EventResult, Content: "isolated result", Done: true}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("isolated task did not finish")
	}
}

func TestRelayCancelledBatchCannotBeApprovedByOldAction(t *testing.T) {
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
	if err = f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, owner, true); err != nil {
		t.Fatal(err)
	}
	if err = f.rm.approveBindingEdge(batch.Edges[0], owner, true); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	if len(f.rm.liveTargets("a", owner.Session)) != 0 {
		t.Fatal("cancelled approval created a binding")
	}
	state, err := f.rm.managementSnapshot()
	if err != nil || state.Edges[batch.Edges[0]].State != "cancelled" {
		t.Fatal("terminal state revived")
	}
	if err := f.rm.applyManagedBinding(batch.Edges[0], nil); err != nil {
		t.Fatal(err)
	}
	if len(f.rm.liveTargets("a", owner.Session)) != 0 {
		t.Fatal("stale network completion applied after cancellation")
	}
}

func TestRelayManagementRejectsUnknownAndNonAdminRoutes(t *testing.T) {
	f := newLiveFixture(t)
	for _, owner := range []relaypeer.Owner{
		{Project: "missing", Platform: "test", Session: "test:x:admin", User: "admin"},
		{Project: "a", Platform: "test", Session: "test:a-chat:visitor", User: "visitor"},
	} {
		if err := f.rm.authorizeManagementRoute(owner); err == nil {
			t.Fatal("unverified route accepted", owner.Project)
		}
	}
}
