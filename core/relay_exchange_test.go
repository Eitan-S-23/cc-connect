package core

import (
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayReassignOnceAndStopTree(t *testing.T) {
	f, src, _ := relaySourceFixture(t)
	ctx := context.Background()
	r := f.request()
	// A failure before dispatch has no target inbox recorded.
	route := relaytask.Route{Project: "a", Session: r.SessionKey, Platform: "test", User: "admin"}
	allocate := func(parent, state string) *relaytask.Task {
		route.ParentID = parent
		v, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "a", TargetProject: "b", TargetNode: f.rm.tasks.Node, Generation: f.rm.tasks.Generation, Message: "sample"}, route, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.rm.tasks.Finish(v.ID, state, "", "", false); err != nil {
			t.Fatal(err)
		}
		return v
	}
	root := allocate("", "failed_before_exec")
	child := allocate(root.ID, "failed_before_exec")
	completed := allocate(root.ID, "completed")
	if err := f.rm.enqueueFollowup(followupOwner(f), "pending", steerTarget{Task: completed.ID, Ref: relayProjectRef{Node: f.rm.tasks.Node, Project: "b"}}, "must not run"); err != nil {
		t.Fatal(err)
	}
	other := allocate("", "failed_before_exec")
	if _, err := f.rm.exchange(ctx, "stop-tree", "a", r.SessionKey, root.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	saved, _ := f.rm.tasks.Get(child.ID)
	untouched, _ := f.rm.tasks.Get(other.ID)
	if !saved.StopRequested || untouched.StopRequested {
		t.Fatal("wrong stop scope")
	}
	finished, err := f.rm.tasks.Get(completed.ID)
	if err != nil || finished.State != "completed" || finished.StopRequested || !finished.FollowupsStopped || finished.ResumePending {
		t.Fatal("stopping siblings invalidated a successful receipt")
	}
	f.rm.pollFollowups()
	if q := queueForTest(t, f.rm); len(q) != 1 || q[0].State != "blocked" {
		t.Fatal("cascade left a queued child eligible for dispatch")
	}
	e := NewEngine("c", &liveTestAgent{session: src}, []Platform{f.pa}, "", LangEnglish)
	e.SetAdminFrom("admin")
	e.SetRelayManager(f.rm)
	e.platformReady[f.pa] = true
	e.SetStreamPreviewCfg(StreamPreviewCfg{})
	f.rm.RegisterEngine("c", e)
	defer e.cancel()
	f.command(e, f.pa, "c-chat", "/bind here")
	f.command(f.a, f.pa, "a-chat", "/bind c")
	dispatched, err := f.rm.exchange(ctx, "reassign", "a", r.SessionKey, other.ID, "c", "check remaining test")
	if err != nil {
		t.Fatal(err)
	}
	id := dispatched.(*RelayResponse).TaskID
	if got := liveAwaitPrompt(t, src); !strings.Contains(got, other.ID) {
		t.Fatal(got)
	}
	if _, err = f.rm.exchange(ctx, "reassign", "a", r.SessionKey, other.ID, "c", "duplicate"); err == nil {
		t.Fatal("duplicated assignment")
	}
	if _, err = f.rm.exchange(ctx, "stop-tree", "a", r.SessionKey, id, "", ""); err != nil {
		t.Fatal(err)
	}
	src.events <- Event{Type: EventResult, Done: true, Content: "stopped"}
	liveWait(t, func() bool { v, _ := f.rm.tasks.Get(id); return v.Terminal() && v.StopRequested })
}
