package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayBindingNotificationsDeduplicateAndNeverGuessInbox(t *testing.T) {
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
	f.rm.pollBindingEdges()
	for range 3 {
		f.rm.deliverBindingNotices()
	}
	count := 0
	for _, text := range f.pa.getSent() {
		if strings.Contains(text, "collaboration request involving this project") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("duplicate pending notice: %d", count)
	}
	if len(f.pb.getSent()) != 0 {
		t.Fatal("notification guessed an unregistered receiver inbox")
	}
}

func TestRelayNoticeMigrationDoesNotReplayDeliveredBatches(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	a, _ := workflowOwners(f)
	batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	if err = f.rm.updateManagement(func(s *relayManagementState) error {
		s.Notices[bindingNoticeKey(a, batch.ID)] = pairNoticeReceipt{State: "pending", Sent: true, Updated: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.rm.deliverBindingNotices()
	if len(f.pa.getSent()) != 0 {
		t.Fatal("upgrade replayed an already delivered notification")
	}
	state, _ := f.rm.managementSnapshot()
	if !state.Notices[bindingNoticeKey(a, "")].Sent {
		t.Fatal("migration receipt missing")
	}
}

func TestRelayInboxConfirmationCannotOverwriteAnotherConfirmedChat(t *testing.T) {
	f := newLiveFixture(t)
	original := relayInbox{Platform: "test", SessionKey: "test:original:admin", UserID: "admin"}
	if err := f.rm.registerInbox("b", original); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.registerInboxExpected("b", relayInbox{Platform: "test", SessionKey: "test:old-card:admin", UserID: "admin"}, true); err == nil {
		t.Fatal("old confirmation overwrote current receiver")
	}
	f.rm.mu.RLock()
	got := f.rm.live.Inboxes["b"]
	f.rm.mu.RUnlock()
	if got != original {
		t.Fatal("inbox changed")
	}
}

func TestRelayCatalogExposesOnlyGrantedOrExplicitlyRequestableProjects(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	var catalog []relayCatalogProject
	wire := relayWireRequest{Source: "b"}
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "catalog", wire, &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != 1 || catalog[0].Project != "b" || !catalog[0].Authorized {
		t.Fatal("catalog leaked an ungranted project", catalog)
	}
	if err := right.rm.peers.SetGrants(left.rm.tasks.Node, []relaypeer.Scope{{Source: "b", Target: "a", Operations: []string{"request"}}}, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "catalog", wire, &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != 1 || catalog[0].Project != "a" || catalog[0].Authorized {
		t.Fatal("request visibility became execution authorization", catalog)
	}
	var desc remoteDescription
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "describe", relayWireRequest{Source: "b", Target: "a"}, &desc); err == nil {
		t.Fatal("request visibility granted task access")
	}
}
