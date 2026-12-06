package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayContinueResultDuplicateClickHasOneAdmissionAndNoReadClaim(t *testing.T) {
	f := newLiveFixture(t)
	key := "test:b-chat:admin"
	f.b.sessions.GetOrCreateActive(key)
	task, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "b", TargetNode: f.rm.tasks.Node, TargetProject: "a", Generation: f.rm.tasks.Generation, Message: "original"}, relaytask.Route{Project: "b", Platform: "test", Session: key, User: "admin"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.tasks.Update(task.ID, func(saved *relaytask.Task) error {
		saved.State = "completed"
		saved.Text = "result for continuation"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	task, err = f.rm.QueryTask("b", key, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	msg := &Message{SessionKey: key, Platform: "test", UserID: "admin", ReplyCtx: liveTestContext{key: key, private: true}}
	for range 2 {
		if err = f.b.continueRelayResult(f.pb, msg, task); err != nil {
			t.Fatal(err)
		}
	}
	if prompt := liveAwaitPrompt(t, f.as); !strings.Contains(prompt, "result for continuation") {
		t.Fatal("result was not handed to source")
	}
	liveWait(t, func() bool {
		saved, err := f.rm.QueryTask("b", key, task.ID)
		return err == nil && saved.Continuation == "accepted"
	})
	saved, _ := f.rm.QueryTask("b", key, task.ID)
	if saved.ModelRead {
		t.Fatal("admission falsely claimed model read")
	}
	f.as.events <- Event{Type: EventResult, Content: "continued", Done: true}
	select {
	case prompt := <-f.as.prompts:
		t.Fatal("duplicate continuation", prompt)
	case <-time.After(30 * time.Millisecond):
	}
}
