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
	allocate := func(parent string) *relaytask.Task {
		route.ParentID = parent
		v, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "a", TargetProject: "b", TargetNode: f.rm.tasks.Node, Generation: f.rm.tasks.Generation, Message: "sample"}, route, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.rm.tasks.Finish(v.ID, "failed_before_exec", "", "offline", false); err != nil {
			t.Fatal(err)
		}
		return v
	}
	root := allocate("")
	child := allocate(root.ID)
	other := allocate("")
	if _, err := f.rm.exchange(ctx, "stop-tree", "a", r.SessionKey, root.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	saved, _ := f.rm.tasks.Get(child.ID)
	untouched, _ := f.rm.tasks.Get(other.ID)
	if !saved.StopRequested || untouched.StopRequested {
		t.Fatal("wrong stop scope")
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
