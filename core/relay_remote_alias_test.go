package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayRenamedPeerKeepsBoundTaskIdentityAndRemoval(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	left.b.sessions.GetOrCreateActive(owner.Session)
	card, err := left.b.relayComposeCard(owner)
	if err != nil {
		t.Fatal(err)
	}
	var form CardForm
	for _, element := range card.Elements {
		if f, ok := element.(CardForm); ok {
			form = f
		}
	}
	if form.ID == "" {
		t.Fatal("missing task form")
	}
	if err := left.rm.peers.RenamePeer(right.rm.tasks.Node, "renamed"); err != nil {
		t.Fatal(err)
	}
	if targets := left.rm.liveTargets("b", owner.Session); !slices.Equal(targets, []string{"b@renamed"}) {
		t.Fatalf("bound targets retained the old display name: %v", targets)
	}
	if _, _, ok := left.rm.findRemoteBinding("b", owner.Session, "b@right"); ok {
		t.Fatal("old display alias still resolved")
	}
	done := make(chan error, 1)
	go func() {
		_, err := left.rm.submitComposedTask(context.Background(), owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"target": "b@right", "message": "same peer after rename"}})
		done <- err
	}()
	liveAwaitPrompt(t, right.as)
	right.as.events <- Event{Type: EventResult, Content: "same peer", Done: true}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("renamed binding did not return its task")
	}
	if err := left.rm.removeRemoteBinding("b", owner.Session, "-b@renamed"); err != nil {
		t.Fatal(err)
	}
	if len(left.rm.liveTargets("b", owner.Session)) != 0 {
		t.Fatal("removal by the current alias left the old stored binding")
	}
}

func TestRelayReusedAliasCannotOverwriteAnOlderPeerBinding(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 3)
	source, first, second := fixtures[0].rm, fixtures[1].rm, fixtures[2].rm
	owner := relayInbox{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin"}
	for _, receiver := range []*RelayManager{first, second} {
		err := receiver.peers.SetGrants(source.tasks.Node, []relaypeer.Scope{{Source: "b", Target: "b", Operations: []string{"submit", "query"}}}, func([]relaypeer.Scope) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := source.peers.RenamePeer(first.tasks.Node, "original"); err != nil {
		t.Fatal(err)
	}
	if err := source.bindRemote(context.Background(), "b", owner, "b@original"); err != nil {
		t.Fatal(err)
	}
	// Load the same relationship under the key used by older releases.
	source.peersMu.Lock()
	next := source.copyRemoteLocked()
	bindings := next.Bindings[relaySourceKey("b", owner.SessionKey)]
	for key, binding := range bindings {
		delete(bindings, key)
		bindings["b@original"] = binding
		break
	}
	err := source.saveRemoteLocked(next)
	source.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := source.peers.RenamePeer(first.tasks.Node, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := source.peers.RenamePeer(second.tasks.Node, "original"); err != nil {
		t.Fatal(err)
	}
	if err := source.bindRemote(context.Background(), "b", owner, "b@original"); err != nil {
		t.Fatal(err)
	}
	if names := source.liveTargets("b", owner.SessionKey); !slices.Equal(names, []string{"b@original", "b@renamed"}) {
		t.Fatalf("alias reuse lost an existing stable identity: %v", names)
	}
	for alias, node := range map[string]string{"b@original": second.tasks.Node, "b@renamed": first.tasks.Node} {
		_, binding, ok := source.findRemoteBinding("b", owner.SessionKey, alias)
		if !ok || binding.Node != node {
			t.Fatal("alias resolved to an unrelated stored binding", alias)
		}
	}
}
