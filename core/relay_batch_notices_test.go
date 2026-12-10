package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type durableNoticeCall struct {
	messageID  string
	deliveryID string
	content    string
}

type durableNoticePlatform struct {
	*liveTestPlatform
	calls []durableNoticeCall
	next  int
}

func (p *durableNoticePlatform) SendOrUpdateCard(_ context.Context, _ any, messageID, deliveryID string, card *Card) (string, error) {
	p.calls = append(p.calls, durableNoticeCall{messageID: messageID, deliveryID: deliveryID, content: card.RenderText()})
	if messageID != "" {
		return messageID, nil
	}
	p.next++
	return fmt.Sprintf("notice-%d", p.next), nil
}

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

func TestBindingNoticeAggregateMigratesLegacyFingerprintWithoutReplay(t *testing.T) {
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
	if err := f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	state, err := f.rm.managementSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	edge := state.Edges[batch.Edges[0]]
	legacy := bindingNoticeLegacyFingerprint(map[string]bool{bindingNoticeLegacyScope(edge): true})
	if err := f.rm.updateManagement(func(s *relayManagementState) error {
		s.Notices[bindingNoticeKey(owner, "")] = pairNoticeReceipt{State: "pending", Fingerprint: legacy, Sent: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.rm.deliverBindingNotices()
	if len(f.pa.getSent()) != 0 {
		t.Fatal("migrating identical aggregate content replayed a delivered notice")
	}
	state, err = f.rm.managementSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	receipt := state.Notices[bindingNoticeKey(owner, "")]
	if !receipt.Sent || receipt.FingerprintVersion != bindingNoticeFingerprintVersion || receipt.Fingerprint == legacy {
		t.Fatal("aggregate notice receipt was not migrated to semantic content", receipt)
	}
}

func TestBindingNoticeFingerprintUsesDirectedPermissionContent(t *testing.T) {
	base := relayManagedEdge{Origin: "node-one", OriginGeneration: "generation-one", Intent: relayBindingIntent{
		Batch: "batch-one", Source: relayProjectRef{Node: "node-a", Project: "codex"},
		Target: relayProjectRef{Node: "node-b", Project: "claude"}, Preset: RelayReadOnly,
	}}
	duplicate := base
	duplicate.Intent.Batch = "batch-two"
	duplicate.Origin = "node-two"
	duplicate.OriginGeneration = "generation-two"
	if bindingNoticeScope(base) != bindingNoticeScope(duplicate) {
		t.Fatal("batch or connection generation changed notification identity")
	}
	changedDirection := base
	changedDirection.Intent.Source, changedDirection.Intent.Target = base.Intent.Target, base.Intent.Source
	if bindingNoticeScope(base) == bindingNoticeScope(changedDirection) {
		t.Fatal("reversed direction did not change notification identity")
	}
	changedPermission := base
	changedPermission.Intent.Preset = RelayWorkspace
	if bindingNoticeScope(base) == bindingNoticeScope(changedPermission) {
		t.Fatal("execution permission did not change notification identity")
	}
}

func TestBindingNoticeContentChangeCreatesNewCard(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	if err := f.rm.registerInbox(owner.Project, relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}); err != nil {
		t.Fatal(err)
	}
	durable := &durableNoticePlatform{liveTestPlatform: f.pa}
	f.a.platforms[0] = durable

	createRequest := func(mode, preset string) {
		t.Helper()
		batch, err := f.rm.createBindingBatch(owner, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, mode, preset)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
			t.Fatal(err)
		}
		f.rm.pollBindingEdges()
		f.rm.deliverBindingNotices()
	}

	createRequest("forward", RelayReadOnly)
	f.rm.deliverBindingNotices()
	if len(durable.calls) != 1 {
		t.Fatalf("same pending content sent %d notices, want 1", len(durable.calls))
	}
	if !strings.Contains(durable.calls[0].content, "**a@This instance → b@This instance**") || !strings.Contains(durable.calls[0].content, "Execution permission: Read only") {
		t.Fatal("notice omitted the directed project or its permission", durable.calls[0].content)
	}

	createRequest("forward", RelayReadOnly)
	if len(durable.calls) != 1 {
		t.Fatalf("duplicate batch content sent %d notices, want 1", len(durable.calls))
	}
	createRequest("forward", RelayWorkspace)
	if len(durable.calls) != 2 {
		t.Fatalf("changed permission sent %d notices, want 2 total", len(durable.calls))
	}
	if durable.calls[1].messageID != "" || durable.calls[1].deliveryID == durable.calls[0].deliveryID {
		t.Fatal("changed content reused the previous card or delivery ID", durable.calls)
	}
	if !strings.Contains(durable.calls[1].content, "Workspace access") {
		t.Fatal("replacement notice omitted the changed permission", durable.calls[1].content)
	}
	createRequest("reverse", RelayWorkspace)
	if len(durable.calls) != 3 {
		t.Fatalf("changed direction sent %d notices, want 3 total", len(durable.calls))
	}
	if durable.calls[2].messageID != "" || durable.calls[2].deliveryID == durable.calls[1].deliveryID || !strings.Contains(durable.calls[2].content, "**b@This instance → a@This instance**") {
		t.Fatal("reversed direction did not get a distinct notice", durable.calls[2])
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
