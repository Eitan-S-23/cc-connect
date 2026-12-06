package relaypeer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"testing"
)

func TestRelaySimultaneousPairingConvergesWithoutMergingPermissions(t *testing.T) {
	a, b, toB, _ := pairFixture(t)
	server := httptest.NewTLSServer(a)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	b.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	a.state.Listener.URL = server.URL
	encoded, err := a.Invite(Owner{Project: "a", Platform: "test", Session: "a-chat", User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	toA, err := b.Probe(context.Background(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	first := []Scope{{Source: "a", Target: "b", Operations: []string{"submit", "query"}}}
	second := []Scope{{Source: "b", Target: "a", Operations: []string{"read"}}}
	if _, err = a.Claim(context.Background(), toB, first); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Claim(context.Background(), toA, second); err != nil {
		t.Fatal(err)
	}
	small, large := a, b
	canonical, linked := toB, toA
	want := first
	if a.Node() > b.Node() {
		small, large = b, a
		canonical, linked = toA, toB
		want = second
	}
	authorize := func(Owner, []Scope) error { return nil }
	if err := small.Approve(linked.ID, "other", true, authorize); err == nil {
		t.Fatal("noncanonical concurrent request installed a second generation")
	}
	if err := large.Approve(canonical.ID, "small", true, authorize); err != nil {
		t.Fatal(err)
	}
	if state, err := small.CompletePair(context.Background(), canonical, "large"); err != nil || state != "approved" {
		t.Fatal(state, err)
	}
	await(t, func() bool { return small.Online(large.Node()) && large.Online(small.Node()) })
	left, _ := small.Peer(large.Node())
	right, _ := large.Peer(small.Node())
	if left.Generation != canonical.ID || right.Generation != canonical.ID {
		t.Fatal("pairing generations did not converge")
	}
	if len(left.Grants) != 0 || !samePairScopes(right.Grants, want) {
		t.Fatal("different scopes were implicitly merged")
	}
	request, ok := small.PairRequest(linked.ID)
	if !ok || request.State != "linked" || request.LinkedID != canonical.ID || len(request.Request) == 0 {
		t.Fatal("noncanonical intent was lost", request)
	}
	if state, err := large.CompletePair(context.Background(), linked, "small"); err != nil || state != "needs_attention" {
		t.Fatal("unapplied permissions misreported", state, err)
	}
	if err := small.Approve(linked.ID, "other", true, authorize); err == nil {
		t.Fatal("old approval changed canonical permissions")
	}
}
