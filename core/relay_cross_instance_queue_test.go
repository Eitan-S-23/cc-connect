package core

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func offlineFollowup(t *testing.T) (*liveFixture, *liveFixture, relayQueueItem) {
	t.Helper()
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	owner := relaypeer.Owner{Project: "b", Session: chainKey, Platform: "test", User: "admin"}
	left.b.sessions.GetOrCreateActive(chainKey)
	parent, err := left.rm.Send(t.Context(), RelayRequest{From: "b", SessionKey: chainKey, To: "b@right", Message: "initial", Async: true, composeID: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	chainAwait(t, left, parent.TaskID, "running")
	form := followupForm(t, left.b, owner, "task-steer", parent.TaskID)
	previewFollowup(t, left.b, owner, form, "queue", "after reconnect", "")
	if receipt := sendFollowup(t, left.b, owner, form); !strings.Contains(receipt, "Queued") {
		t.Fatal(receipt)
	}
	queued := queueForTest(t, left.rm)[0]
	if err := left.rm.manageFollowup(owner, queued.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	right.as.events <- Event{Type: EventResult, Content: "completed", Done: true}
	chainAwait(t, left, parent.TaskID, "completed")
	liveWait(t, func() bool { return !right.b.relayActivity.isReserved() })

	trust := left.rm.peers.TLSConfig
	restartBatchFixture(t, left)
	left.rm.peers.TLSConfig = trust
	if err := left.rm.manageFollowup(owner, queued.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	return left, right, queued
}

func TestRelayQueueWaitsForReconnectBeforeClaim(t *testing.T) {
	left, right, queued := offlineFollowup(t)
	checkWaiting := func() {
		t.Helper()
		left.rm.pollFollowups()
		items := queueForTest(t, left.rm)
		if len(items) != 1 || items[0].State != "queued" || items[0].Message != queued.Message || items[0].Child != "" || len(right.as.prompts) != 0 {
			t.Fatalf("unsubmitted follow-up was not preserved: %+v", items)
		}
	}
	checkWaiting()

	// Simulate the previous submission still being reconciled at reconnect.
	func() {
		lock := new(sync.Mutex)
		lock.Lock()
		defer lock.Unlock()
		left.rm.peersMu.Lock()
		left.rm.submitLocks[right.rm.tasks.Node+"\nb"] = lock
		left.rm.peersMu.Unlock()
		if err := left.rm.StartRemote(); err != nil {
			t.Fatal(err)
		}
		liveWait(t, func() bool { return left.rm.peers.Online(right.rm.tasks.Node) })
		checkWaiting()
	}()

	select {
	case message := <-right.as.prompts:
		if !strings.Contains(message, queued.Message) {
			t.Fatal(message)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("queued work was not resumed", queueForTest(t, left.rm))
	}
	right.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveWait(t, func() bool { left.rm.pollFollowups(); return queueForTest(t, left.rm)[0].State == "finished" })
	left.rm.pollFollowups()
	if tasks, err := right.rm.tasks.List(); err != nil || len(tasks) != 2 || len(right.as.prompts) != 0 {
		t.Fatalf("want only parent and one follow-up; got %d tasks, err=%v", len(tasks), err)
	}
}

func TestRelayQueueOfflineStopOrRevocationBlocksReconnect(t *testing.T) {
	for _, action := range []string{"stop", "revoke"} {
		t.Run(action, func(t *testing.T) {
			left, right, queued := offlineFollowup(t)
			rm := left.rm
			rm.pollFollowups()
			if action == "stop" {
				parent, err := rm.tasks.Get(queued.Target.Task)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := rm.stopTree(parent); !errors.Is(err, relaypeer.ErrOffline) {
					t.Fatalf("offline stop must not claim remote delivery: %v", err)
				}
			} else {
				binding := rm.selectionBindings(queued.Owner)[0]
				toggle := relayBindingToggle{Before: binding, Operation: "submit", Denied: true}
				if err := rm.applyBindingToggles(&relayBindingBatch{ID: "deny", Owner: queued.Owner, Toggles: []relayBindingToggle{toggle}}); err != nil {
					t.Fatal(err)
				}
			}
			liveWait(t, func() bool { rm.pollFollowups(); return queueForTest(t, rm)[0].State == "blocked" })
			if err := rm.StartRemote(); err != nil {
				t.Fatal(err)
			}
			liveWait(t, func() bool { return rm.peers.Online(right.rm.tasks.Node) })
			rm.pollFollowups()
			if item := queueForTest(t, rm)[0]; item.State != "blocked" || item.Child != "" || len(right.as.prompts) != 0 {
				t.Fatal("reconnect revived a blocked follow-up", item)
			}
		})
	}
}
