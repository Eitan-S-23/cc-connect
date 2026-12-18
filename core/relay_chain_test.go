package core

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const chainKey = "test:b-chat:admin"

func chainSend(t *testing.T, from, to *liveFixture) string {
	t.Helper()
	from.b.sessions.GetOrCreateActive(chainKey)
	resp, err := from.rm.Send(t.Context(), RelayRequest{From: "b", To: "b@right", Message: "verify", SessionKey: chainKey, Async: true})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, to.as)
	chainAwait(t, from, resp.TaskID, "running")
	return resp.TaskID
}

func chainAwait(t *testing.T, f *liveFixture, id, state string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		v, err := f.rm.tasks.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.State == state {
			return
		}
		if v.Terminal() || time.Now().After(deadline) {
			t.Fatalf("wanted %s, got %s", state, v.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRelayChainEarlyReturnStillReviewsAndReportsFailure(t *testing.T) {
	a, b, c := newLiveFixture(t), newLiveFixture(t), newLiveFixture(t)
	top, mid := newSupervisor(a.b), newSupervisor(b.b)
	connectFixtures(t, a, b)
	connectFixtures(t, b, c)
	ab := chainSend(t, a, b)
	bc := chainSend(t, b, c)
	b.as.events <- Event{Type: EventResult, Content: "initial report", Done: true}
	chainAwait(t, a, ab, "waiting_children")
	if len(a.as.prompts) != 0 {
		t.Fatal("premature wake")
	}
	c.as.events <- Event{Type: EventPermissionRequest, RequestID: "late", ToolName: "AskUserQuestion", Questions: []UserQuestion{{Question: "suite?"}}, ToolInputRaw: map[string]any{}}
	mid.respond(t, "suite?", `{"Decision":"escalate"}`)
	top.respond(t, "suite?", `{"Decision":"answer","Answers":["core"]}`)
	awaitDecision(t, c.as, "allow")
	c.as.events <- Event{Type: EventText, Content: "private partial"}
	c.as.events <- Event{Type: EventError, Error: errors.New("worker failure")}
	chainAwait(t, b, bc, "interrupted")
	if got := liveAwaitPrompt(t, b.as); !strings.Contains(got, "private partial") || !strings.Contains(got, "worker failure") {
		t.Fatal("partial result did not reach direct supervisor")
	}
	b.as.events <- Event{Type: EventResult, Content: "reviewed", Done: true}
	chainAwait(t, a, ab, "interrupted")
	got := liveAwaitPrompt(t, a.as)
	if !strings.Contains(got, "initial report") || !strings.Contains(got, "interrupted") || strings.Contains(got, "private partial") {
		t.Fatal("missing or overshared report", got)
	}
	a.as.events <- Event{Type: EventResult, Content: "received", Done: true}
}

func TestRelayChainWaitsForEveryChild(t *testing.T) {
	parent := &relaytask.Task{Request: relaytask.Request{ID: "parent"}, Children: []string{"first", "second"}, Expires: time.Now().Add(time.Hour)}
	route := relaytask.Route{SupervisorID: parent.ID}
	children := map[string]*relaytask.Task{"first": {State: "completed", SourceRoute: route}, "second": {State: "running", SourceRoute: route}}
	for _, tc := range []struct{ state, want string }{{"running", ""}, {relayWaitingChildren, ""}, {"completed", "completed"}, {"interrupted", "interrupted"}, {"rejected", "interrupted"}, {"unknown", "unknown"}} {
		children["second"].State = tc.state
		if got, _ := chainOutcome(parent, children); got != tc.want {
			t.Errorf("child %s yielded %s", tc.state, got)
		}
	}
}

func TestRelayChainUnknownDoesNotSealActiveSiblings(t *testing.T) {
	parent := &relaytask.Task{Request: relaytask.Request{ID: "parent"}, Children: []string{"first", "second"}, Expires: time.Now().Add(time.Hour)}
	route := relaytask.Route{SupervisorID: parent.ID}
	for _, first := range []*relaytask.Task{nil, {State: "unknown", SourceRoute: route}} {
		children := map[string]*relaytask.Task{"first": first, "second": {State: "running", SourceRoute: route}}
		if got, _ := chainOutcome(parent, children); got != "" {
			t.Fatalf("sealed while another child was running: %s", got)
		}
		children["second"].State = "interrupted"
		if got, _ := chainOutcome(parent, children); got != "unknown" {
			t.Fatalf("lost unconfirmed outcome: %s", got)
		}
	}
}

func TestRelayChainStopAfterParentReturn(t *testing.T) {
	a, b, c := newLiveFixture(t), newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, a, b)
	connectFixtures(t, b, c)
	ab := chainSend(t, a, b)
	bc := chainSend(t, b, c)
	b.as.events <- Event{Type: EventResult, Content: "early", Done: true}
	chainAwait(t, a, ab, relayWaitingChildren)
	if _, err := a.rm.exchange(t.Context(), "stop-tree", "b", chainKey, ab, "", ""); err != nil {
		t.Fatal(err)
	}
	chainAwait(t, a, ab, "interrupted")
	chainAwait(t, b, bc, "interrupted")
	if !c.as.closed.Load() || len(a.as.prompts) > 0 {
		t.Fatal("stop failed to reach descendant or caused a wake")
	}
}
