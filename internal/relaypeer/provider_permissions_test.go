package relaypeer

import (
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayProviderGrantsRestartAndDuplicate(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Service, func()) {
		db, err := relaytask.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(db, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s, func() { _ = s.Close(); _ = db.Close() }
	}
	s, closeDB := open()
	s.state.Peers["other"] = Peer{Node: "other", Generation: "gen"}
	sync := Scope{Source: "*", Target: "*", Future: true, Instance: true, BindingID: "provider-sync", Operations: []string{"provider_sync"}}
	push := Scope{Source: "*", Target: "*", Future: true, Instance: true, BindingID: "provider-push", Operations: []string{"provider_push"}}
	auth := func([]Scope) error { return nil }
	if err := s.EditGrants("other", []Scope{sync, push}, false, auth); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Peer("other")
	closeDB()
	s, closeDB = open()
	got, ok := s.Peer("other")
	if !ok || len(got.Grants) != 2 || got.PermissionVersion != p.PermissionVersion {
		t.Fatal("grant lost on restart")
	}
	if err := s.EditGrants("other", []Scope{sync}, false, auth); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Peer("other"); v.PermissionVersion != p.PermissionVersion {
		t.Error("duplicate grant invalidated previews")
	}
	if err := s.EditGrants("other", []Scope{sync}, true, auth); err != nil {
		t.Fatal(err)
	}
	closeDB()
	s, closeDB = open()
	defer closeDB()
	if v, _ := s.Peer("other"); len(v.Grants) != 1 || v.Grants[0].BindingID != "provider-push" || v.PermissionVersion != p.PermissionVersion+1 {
		t.Error("revocation changed unrelated authorization or wrong revision")
	}
}
