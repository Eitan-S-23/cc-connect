package relaypeer

import (
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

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
