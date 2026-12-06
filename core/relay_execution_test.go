package core

import (
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayOfflineStopRemainsRequestedAndDoesNotClaimCompletion(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	key := "test:a-chat:admin"
	task, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "a", TargetProject: "b", TargetNode: "offline-peer", Generation: "generation", Message: "accepted work"}, relaytask.Route{Project: "a", Platform: "test", Session: key, User: "admin"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.tasks.Update(task.ID, func(saved *relaytask.Task) error { saved.State = "running"; return nil }); err != nil {
		t.Fatal(err)
	}
	stopped, err := f.rm.StopTask("a", key, task.ID)
	if err != nil || stopped.State != "stop_requested" || stopped.Terminal() {
		t.Fatal("offline execution misreported stopped", stopped, err)
	}
}
