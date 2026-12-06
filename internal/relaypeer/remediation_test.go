package relaypeer

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayHandshakeFromRetiredPairCannotAttachAfterRepair(t *testing.T) {
	a, b, invite, _ := pairFixture(t)
	scopes := []Scope{{Source: "a", Target: "b", Operations: []string{"query"}}}
	if _, err := a.Claim(context.Background(), invite, scopes); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(invite.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CompletePair(context.Background(), invite, "b"); err != nil {
		t.Fatal(err)
	}
	ws, _, err := a.clientHandshake(context.Background(), invite.URL, b.Node(), authentication{Mode: "connect"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Unpair(b.Node()); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	next := a.cloneLocked()
	next.Peers[b.Node()] = Peer{Node: b.Node(), Alias: "b", Generation: "new-generation"}
	err = a.saveLocked(next)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	c := a.attach(ws, b.Node(), invite.ID)
	select {
	case <-c.done:
	default:
		t.Fatal("old handshake attached to a new pairing")
	}
	if a.Online(b.Node()) {
		t.Fatal("retired handshake reported online")
	}
}

func TestRelayBindingGrantPreservesExistingRulesAndCannotReviveAfterRevoke(t *testing.T) {
	db, err := relaytask.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
	old := Scope{Source: "a", Target: "b", Operations: []string{"read", "query"}}
	s.state.Peers["peer"] = Peer{Node: "peer", Generation: "generation", Grants: []Scope{old}}
	grant := Scope{Source: "a", Target: "b", Operations: []string{"submit", "query"}, Preset: "readonly", BindingID: "intent-one"}
	auth := func([]Scope) error { return nil }
	if err := s.InstallBindingGrant("peer", "generation", 0, grant, auth); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Peer("peer")
	if len(p.Grants) != 2 || !reflect.DeepEqual(p.Grants[0], old) {
		t.Fatal("existing project rules replaced", p.Grants)
	}
	if err := s.CheckExecution("peer", "a", "b", "readonly"); err == nil {
		t.Fatal("scoped grant allowed an unrelated request")
	}
	if err := s.CheckBindingExecution("peer", "a", "b", "readonly", grant.BindingID); err != nil {
		t.Fatal(err)
	}
	if err := s.EditGrants("peer", []Scope{grant}, true, auth); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallBindingGrant("peer", "generation", 0, grant, auth); err == nil {
		t.Fatal("old approval recreated a revoked grant")
	}
	p, _ = s.Peer("peer")
	if len(p.Grants) != 1 || !reflect.DeepEqual(p.Grants[0], old) {
		t.Fatal("revocation removed another rule")
	}
	if err := s.InstallBindingGrant("peer", "old-generation", p.PermissionVersion, grant, auth); err == nil {
		t.Fatal("old pairing accepted")
	}
}

func TestRelayUnicodeAliasRejectsInvisibleAndRouteSeparators(t *testing.T) {
	for _, name := range []string{"node-1", "腾讯容器2", "東京_3", "café"} {
		if !ValidAlias(name) {
			t.Fatalf("valid readable name rejected: %q", name)
		}
	}
	for _, name := range []string{"", "a@b", "a b", "a\u200bb", "a\u202eb", ".hidden", strings.Repeat("界", 65)} {
		if ValidAlias(name) {
			t.Fatalf("unsafe/ambiguous name accepted: %q", name)
		}
	}
}

func TestRelayBindingOperationsCannotBorrowAnotherGrantAfterRevocation(t *testing.T) {
	db, err := relaytask.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
	c := &Connection{Node: "peer", epoch: 1}
	s.conns["peer"] = c
	// This synthetic connection has no socket and must not be closed by Service.
	t.Cleanup(func() { delete(s.conns, "peer") })
	s.state.Peers["peer"] = Peer{Node: "peer", Generation: "generation", Grants: []Scope{
		{Source: "a", Target: "b", BindingID: "another", Operations: []string{"query", "stop", "input", "artifact"}},
		{Source: "a", Target: "b", Operations: []string{"query", "artifact"}},
	}}
	for _, op := range []string{"query", "stop", "input", "artifact"} {
		if err := s.GuardBindingOperation(c, "a", "b", op, "revoked", func() error { t.Fatal("revoked operation executed"); return nil }); err == nil {
			t.Fatalf("%s borrowed another grant", op)
		}
		if err := s.GuardBindingOperation(c, "a", "b", op, "another", func() error { return nil }); err != nil {
			t.Fatalf("valid %s rejected: %v", op, err)
		}
	}
	if err := s.GuardBindingOperation(c, "a", "b", "input", "", func() error { return nil }); err == nil {
		t.Fatal("unbound transfer borrowed scoped input grant")
	}
	if err := s.GuardBindingOperation(c, "a", "b", "query", "", func() error { return nil }); err != nil {
		t.Fatal("legacy project grant stopped working", err)
	}
}

func TestRelaySavedListenerIsIdempotent(t *testing.T) {
	db, err := relaytask.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
	cfg := ListenerConfig{Listen: "127.0.0.1:0", URL: "https://fixture.invalid", TrustedProxy: true}
	if err := s.StartListener(cfg); err != nil {
		t.Fatal(err)
	}
	first := s.listener
	if err := s.StartListener(cfg); err != nil {
		t.Fatal(err)
	}
	if s.listener != first {
		t.Fatal("same endpoint started another listener")
	}
	changed := cfg
	changed.Listen = "127.0.0.1:1"
	if err := s.StartListener(changed); err == nil {
		t.Fatal("live endpoint changed without maintenance")
	}
	if s.Listener() != cfg {
		t.Fatal("failed change corrupted saved endpoint")
	}
}

func TestRelayExecutionGrantRejectsLegacyAndEscalation(t *testing.T) {
	db, err := relaytask.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
	s.state.Peers["peer"] = Peer{Node: "peer", Grants: []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}, Preset: "readonly"}}}
	for _, preset := range []string{"", "workspace", "full", "unknown"} {
		if s.CheckExecution("peer", "a", "b", preset) == nil {
			t.Fatalf("unauthorized preset accepted: %q", preset)
		}
	}
	if err := s.CheckExecution("peer", "a", "b", "readonly"); err != nil {
		t.Fatal(err)
	}
	if err := s.PausePeer("peer", true); err != nil {
		t.Fatal(err)
	}
	if s.CheckExecution("peer", "a", "b", "readonly") == nil {
		t.Fatal("paused peer admitted a task")
	}
	if err := s.Unpair("peer"); err != nil {
		t.Fatal(err)
	}
	if s.CheckExecution("peer", "a", "b", "readonly") == nil {
		t.Fatal("revoked peer admitted a task")
	}
}
