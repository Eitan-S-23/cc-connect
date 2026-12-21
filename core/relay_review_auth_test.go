package core

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type mutableRelaySupervisor struct {
	*supervisorFixture
	restricted atomic.Bool
}

type interactiveRelaySupervisor struct{ *supervisorFixture }

func (*interactiveRelaySupervisor) RelayToolReviewAutomatic() bool { return false }

func TestRelayDefaultSupervisorDispatchesButRequiresHumanToolApproval(t *testing.T) {
	f := newLiveFixture(t)
	a := &interactiveRelaySupervisor{newSupervisor(f.a)}
	f.a.agent = a
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.as.events <- reviewTool("go version")
	liveWait(t, func() bool {
		saved, err := f.rm.tasks.Get(task.ID)
		return err == nil && saved.ReviewState == "user"
	})
	if len(a.reviews) != 0 || len(f.as.permissions) != 0 {
		t.Fatal("default supervisor automatically reviewed or approved a tool")
	}
	task, err := f.rm.tasks.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.decideReview(followupOwner(f), []string{task.ID, task.ReviewID, "allow"}, nil); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "human-approved result"}
	if result := liveAwaitResult(t, done); result.err != nil || result.text != "human-approved result" {
		t.Fatal(result)
	}
}

func (a *mutableRelaySupervisor) RelayDelegationCeiling() string {
	if a.restricted.Load() {
		return RelayReadOnly
	}
	return RelayFullAccess
}

func TestRelayReviewRevocationInvalidatesOutstandingDecision(t *testing.T) {
	for _, mode := range []string{"binding", "permission", "session"} {
		t.Run(mode, func(t *testing.T) {
			f := newLiveFixture(t)
			a := &mutableRelaySupervisor{supervisorFixture: newSupervisor(f.a)}
			f.a.agent = a
			f.setup()
			r := f.request()
			r.Async = true
			r.composeID = "manual"
			f.a.sessions.GetOrCreateActive(r.SessionKey)
			resp, err := f.rm.Send(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			liveAwaitPrompt(t, f.as)
			f.as.events <- reviewTool("go version")
			var reviewer *liveTestSession
			select {
			case reviewer = <-a.reviews:
			case <-time.After(5 * time.Second):
				t.Fatal("no review")
			}
			liveAwaitPrompt(t, reviewer)
			task, err := f.rm.tasks.Get(resp.TaskID)
			if err != nil || task.SourceRoute.Conversation == "" {
				t.Fatal("manual task lost owner", err)
			}
			switch mode {
			case "permission":
				a.restricted.Store(true)
			case "binding":
				f.command(f.a, f.pa, "a-chat", "/bind -b")
			case "session":
				f.a.sessions.NewSession(r.SessionKey, "")
			}
			reviewer.events <- Event{Type: EventResult, Done: true, Content: `{"Decision":"allow"}`}
			liveWait(t, func() bool { return len(f.as.permissions) > 0 || f.as.closed.Load() })
			select {
			case decision := <-f.as.permissions:
				if decision.Behavior != "deny" {
					t.Fatal("stale approval")
				}
			default:
			}
			f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
		})
	}
}

func TestRelayReviewUnauthenticatedOrInvalidRequestFailsClosed(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	r, _ := workerReviewRequest(task.ID, reviewTool("go version"))
	if _, err := f.rm.pollReview("other-node", r); err == nil {
		t.Fatal("wrong peer accepted")
	}
	if _, ok := workerReviewRequest(task.ID, reviewTool("cc-connect relay ask another-id 'question'")); ok {
		t.Fatal("wrong task accepted")
	}
	if _, ok := workerReviewRequest(task.ID, reviewTool("export API_KEY=test")); ok {
		t.Fatal("sensitive arguments sent to supervisor")
	}
	r.Depth = 6
	if _, err := f.rm.pollReview(f.rm.tasks.Node, r); err == nil {
		t.Fatal("depth limit ignored")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}

func TestRelayReviewInvalidResponseEscalatesAndNativeFormIsScoped(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.as.events <- Event{Type: EventPermissionRequest, RequestID: "branch", ToolName: "AskUserQuestion", Questions: []UserQuestion{{Question: "branch?"}}, ToolInputRaw: map[string]any{}}
	a.respond(t, "branch?", `{"Decision":"allow"}`)
	liveWait(t, func() bool { task, _ = f.rm.tasks.Get(task.ID); return task.ReviewState == "user" })
	if !IsNativeFormCommand("/relay manage review " + task.ID + " " + task.ReviewID + " answer") {
		t.Fatal("missing native form")
	}
	args := []string{task.ID, task.ReviewID, "answer"}
	owner := followupOwner(f)
	form := &CardFormSubmission{ID: relaytask.NewID(), Values: map[string]string{"reply": "main"}}
	if f.rm.decideReview(owner, args, form) == nil {
		t.Fatal("accepted wrong form")
	}
	form.ID = task.ReviewID
	if err := f.rm.decideReview(owner, args, form); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}

func TestRelayReviewTimeoutAndErrorCancelApproval(t *testing.T) {
	f := newLiveFixture(t)
	a := newSupervisor(f.a)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.rm.tasksMu.Lock()
	turn := f.rm.turns[task.ID]
	f.rm.tasksMu.Unlock()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if v := turn.reviewPermission(ctx, reviewTool("go version")); v.Behavior != "deny" {
		t.Fatal("timed out request accepted")
	}
	f.as.events <- reviewTool("go version")
	var reviewer *liveTestSession
	select {
	case reviewer = <-a.reviews:
	case <-time.After(5 * time.Second):
		t.Fatal("no review")
	}
	liveAwaitPrompt(t, reviewer)
	close(f.as.events)
	if outcome := liveAwaitResult(t, done); outcome.err == nil {
		t.Fatal("lost worker was reported successful")
	}
	reviewer.events <- Event{Type: EventResult, Done: true, Content: `{"Decision":"allow"}`}
	liveWait(t, func() bool { task, _ = f.rm.tasks.Get(task.ID); return task.ReviewID == "" })
	if len(f.as.permissions) != 0 || strings.Contains(strings.Join(task.ReviewLog, " "), " allow ") {
		t.Fatal("late result applied")
	}
}
