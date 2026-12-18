package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type supervisorFixture struct {
	*liveTestAgent
	reviews chan *liveTestSession
}

func (s *supervisorFixture) NewRelayReviewer() (Agent, error) {
	fresh := &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 1)}
	s.reviews <- fresh
	return &liveTestAgent{session: fresh}, nil
}
func newSupervisor(e *Engine) *supervisorFixture {
	sup := &supervisorFixture{e.agent.(*liveTestAgent), make(chan *liveTestSession, 10)}
	e.agent = sup
	return sup
}
func reviewTool(command string) Event {
	return Event{Type: EventPermissionRequest, RequestID: "perm-1", ToolName: "Bash", ToolInput: command, ToolInputRaw: map[string]any{"command": command}}
}
func (s *supervisorFixture) respond(t *testing.T, want, body string) {
	t.Helper()
	select {
	case a := <-s.reviews:
		if !strings.Contains(liveAwaitPrompt(t, a), want) {
			t.Fatal("wrong request")
		}
		a.events <- Event{Type: EventResult, Done: true, Content: body}
	case <-time.After(8 * time.Second):
		t.Fatal("review missing")
	}
}
func awaitDecision(t *testing.T, as *liveTestSession, want string) PermissionResult {
	t.Helper()
	select {
	case v := <-as.permissions:
		if v.Behavior != want {
			t.Fatal(v)
		}
		return v
	case <-time.After(8 * time.Second):
		t.Fatal("decision missing")
	}
	return PermissionResult{}
}
func runSupervisorJourney(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go test ./core")
	a.respond(t, "go test ./core", `{"Decision":"allow"}`)
	v := awaitDecision(t, f.as, "allow")
	if v.UpdatedInput["command"] != "go test ./core" {
		t.Fatal("changed tool arguments")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "verified"}
	if r := liveAwaitResult(t, done); r.err != nil || r.text != "verified" {
		t.Fatal(r)
	}
	liveWait(t, func() bool { return strings.Contains(strings.Join(f.pa.getSent(), " "), "verified") })
	if strings.Contains(strings.Join(f.pb.getSent(), " "), "go test ./core") {
		t.Fatal("unexpected approval at receiver")
	}
}

func TestRelayReviewAsyncQuestionStaysOnWorkerTurn(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	worker := &steerCardWorker{liveTestSession: f.as, inputs: make(chan string, 2)}
	f.agent.override = worker
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	q := Event{Type: EventUserInputRequest, RequestID: "async", Questions: []UserQuestion{{Question: "which branch?"}}}
	f.as.events <- q
	f.as.events <- q
	a.respond(t, "which branch?", `{"Decision":"answer","Answers":["main"]}`)
	select {
	case reply := <-worker.inputs:
		if reply != "which branch?: main" {
			t.Fatal(reply)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no reply")
	}
	if len(f.as.permissions) > 0 || len(a.reviews) > 0 || strings.Contains(strings.Join(f.pb.getSent(), " "), "which branch?") {
		t.Fatal("duplicate or misrouted question")
	}
	q.RequestID = "late"
	f.as.events <- q
	var pending *liveTestSession
	select {
	case pending = <-a.reviews:
	case <-time.After(4 * time.Second):
		t.Fatal("no review")
	}
	liveAwaitPrompt(t, pending)
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
	pending.events <- Event{Type: EventResult, Done: true, Content: `{"Decision":"answer","Answers":["late"]}`}
	liveWait(t, pending.closed.Load)
	if len(worker.inputs) > 0 {
		t.Fatal("late input reached another turn")
	}
}

func TestRelayReviewNativeQuestionAndLegacyAsk(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.as.events <- reviewTool("cc-connect relay ask " + task.ID + " \"which suite?\"")
	a.respond(t, "which suite?", `{"Decision":"answer","Answers":["core"]}`)
	if v := awaitDecision(t, f.as, "deny"); !strings.Contains(v.Message, "Answer: core") {
		t.Fatal(v)
	}
	f.as.events <- Event{Type: EventPermissionRequest, RequestID: "native", ToolName: "AskUserQuestion", Questions: []UserQuestion{{Question: "branch?"}}, ToolInputRaw: map[string]any{}}
	a.respond(t, "branch?", `{"Decision":"answer","Answers":["main"]}`)
	if v := awaitDecision(t, f.as, "allow"); v.UpdatedInput["answers"] == nil {
		t.Fatal(v)
	}
	if len(f.pa.getSent()) > 0 && strings.Contains(strings.Join(f.pa.getSent(), " "), "Supervisor requests") {
		t.Fatal("unnecessary escalation")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "ok"}
	liveAwaitResult(t, done)
}

func TestRelayReviewTaskScopedRepeatAndDeny(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go version")
	a.respond(t, "go version", `{"Decision":"repeat"}`)
	awaitDecision(t, f.as, "allow")
	f.as.events <- reviewTool("go version")
	awaitDecision(t, f.as, "allow")
	f.as.events <- reviewTool("go env")
	a.respond(t, "go env", `{"Decision":"deny","Reason":"Use go version"}`)
	if v := awaitDecision(t, f.as, "deny"); v.Message != "Use go version" {
		t.Fatal(v)
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}

func TestRelayReviewEscalatesAcrossThreeInstances(t *testing.T) {
	a, b, c := newLiveFixture(t), newLiveFixture(t), newLiveFixture(t)
	top, mid := newSupervisor(a.b), newSupervisor(b.b)
	connectFixtures(t, a, b)
	connectFixtures(t, b, c)
	const key = "test:b-chat:admin"
	send := func(left, right *liveFixture) string {
		left.b.sessions.GetOrCreateActive(key)
		r, err := left.rm.Send(t.Context(), RelayRequest{From: "b", To: "b@right", SessionKey: key, Message: "verify the workspace", Async: true})
		if err != nil {
			t.Fatal(err)
		}
		liveAwaitPrompt(t, right.as)
		return r.TaskID
	}
	parent := send(a, b)
	child := send(b, c)
	c.as.events <- reviewTool("go version")
	mid.respond(t, "go version", `{"Decision":"escalate"}`)
	top.respond(t, "go version", `{"Decision":"allow"}`)
	awaitDecision(t, c.as, "allow")
	for _, item := range []struct {
		f  *liveFixture
		id string
	}{{a, parent}, {b, child}} {
		entry, err := item.f.rm.tasks.Get(item.id)
		if err != nil || len(entry.ReviewLog) != 1 || !strings.Contains(entry.ReviewLog[0], " allow ") {
			t.Fatal("missing approval trail", err)
		}
	}
	c.as.events <- Event{Type: EventResult, Done: true, Content: "verified"}
	b.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
}

func TestRelayReviewUserActionIsBoundToRequest(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.as.events <- reviewTool("go version")
	liveWait(t, func() bool { task, _ = f.rm.tasks.Get(task.ID); return task.ReviewState == "user" })
	owner := relaypeer.Owner{Project: "a", Session: f.request().SessionKey, Platform: "test", User: "admin"}
	args := []string{task.ID, task.ReviewID, "allow"}
	other := owner
	other.User = "guest"
	if f.rm.decideReview(other, args, nil) == nil {
		t.Fatal("wrong user accepted")
	}
	if f.rm.decideReview(owner, []string{task.ID, "stale", "allow"}, nil) == nil {
		t.Fatal("stale approval accepted")
	}
	if _, err := f.rm.exchange(t.Context(), "answer", "a", owner.Session, task.ID, task.ReviewID, "allow"); err == nil {
		t.Fatal("chat answer accepted as permission")
	}
	if err := f.rm.decideReview(owner, args, nil); err != nil {
		t.Fatal(err)
	}
	if f.rm.decideReview(owner, args, nil) == nil {
		t.Fatal("duplicate decision")
	}
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}
