package relaypeer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPairingOrdinaryGETDoesNotConsumeHandshakeBudget(t *testing.T) {
	_, b, _, _ := pairFixture(t)
	before := b.handshakeTokens
	for range 30 {
		b.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", Path, nil))
	}
	if b.handshakeTokens != before {
		t.Fatal("ordinary GET exhausted legitimate handshake budget")
	}
}

func TestPairingWatchWakesOnDecisionAndPreservesTerminal(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	_, err := a.Claim(context.Background(), i, []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		state, err := a.WaitPair(ctx, i, "b")
		if err != nil {
			done <- err.Error()
		} else {
			done <- state
		}
	}()
	time.Sleep(20 * time.Millisecond)
	if err := b.Approve(i.ID, "a", false, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-done:
		if state != "rejected" {
			t.Fatal(state)
		}
	case <-ctx.Done():
		t.Fatal("waiting request was not notified")
	}
	if state, err := a.CompletePair(ctx, i, "b"); err != nil || state != "rejected" {
		t.Fatal("terminal outcome disappeared", state, err)
	}
}

func TestPairingHTTPFailuresExposeStatusWithoutResponseSecrets(t *testing.T) {
	for _, status := range []int{401, 403, 429, 503, 200} {
		a, _, _, _ := pairFixture(t)
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("secret-remote-html"))
		}))
		roots := x509.NewCertPool()
		roots.AddCert(server.Certificate())
		a.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		_, _, err := a.clientHandshake(context.Background(), server.URL, a.Node(), authentication{Mode: "probe"}, "")
		var detail *Error
		if !errors.As(err, &detail) || detail.Status != status || strings.Contains(err.Error(), "secret-remote-html") {
			t.Fatal("error lost HTTP cause", err)
		}
		if status == 429 && detail.RetryAfter != 7*time.Second {
			t.Fatal("Retry-After discarded")
		}
		server.Close()
	}
}

func TestPairingBidirectionalInstanceGrantsRespectSnapshotAndFuture(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	scopes := []Scope{{Source: "*", Target: "*", Instance: true, Sources: []string{"a1", "a2"}, Targets: []string{"b1", "b2"}, Bidirectional: true, Operations: []string{"submit", "query"}}}
	if _, err := a.Claim(context.Background(), i, scopes); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(i.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CompletePair(context.Background(), i, "b"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return a.Online(b.Node()) && b.Online(a.Node()) })
	for _, src := range []string{"a1", "a2"} {
		for _, dst := range []string{"b1", "b2"} {
			b.mu.Lock()
			conn := b.conns[a.Node()]
			b.mu.Unlock()
			if err := b.Guard(conn, src, dst, "submit", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			reverse := a.conns[b.Node()]
			a.mu.Unlock()
			if err := a.Guard(reverse, dst, src, "submit", func() error { return nil }); err != nil {
				t.Fatal("reverse scope missing", err)
			}
		}
	}
	b.mu.Lock()
	conn := b.conns[a.Node()]
	b.mu.Unlock()
	if err := b.Guard(conn, "a3", "b1", "submit", func() error { return nil }); err == nil {
		t.Fatal("new project inherited snapshot grant")
	}
	scopes[0].Future = true
	if err := b.SetGrants(a.Node(), scopes, func([]Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Guard(conn, "a3", "b3", "submit", func() error { return nil }); err != nil {
		t.Fatal("explicit future grant failed", err)
	}
	if err := b.Guard(conn, "a3", "b3", "read", func() error { return nil }); err == nil {
		t.Fatal("read implicitly granted")
	}
	exception := []Scope{{Source: "a1", Target: "b1", Operations: []string{"submit"}}}
	if err := b.EditGrants(a.Node(), exception, true, func([]Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Guard(conn, "a1", "b1", "submit", func() error { return nil }); err == nil {
		t.Fatal("instance grant overrode explicit project revocation")
	}
	if err := b.Guard(conn, "a2", "b1", "submit", func() error { return nil }); err != nil {
		t.Fatal("exception blocked an unrelated pair", err)
	}
	if err := b.EditGrants(a.Node(), exception, false, func([]Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Guard(conn, "a1", "b1", "submit", func() error { return nil }); err != nil {
		t.Fatal("re-adding did not clear exception", err)
	}
}

func TestPairingSignedAliasAndAdditiveGrants(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	if err := b.SetAlias("actual"); err != nil {
		t.Fatal(err)
	}
	i.Alias = "forged-name"
	verified, err := a.Probe(context.Background(), mustInvite(t, i))
	if err != nil || verified.Alias != "actual" {
		t.Fatal("untrusted invitation alias accepted", err)
	}
	scopes := []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}}
	if _, err := a.Claim(context.Background(), i, scopes); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(i.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	second := []Scope{{Source: "a", Target: "b2", Operations: []string{"query"}}}
	if err := b.EditGrants(a.Node(), second, false, func([]Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	peer, _ := b.Peer(a.Node())
	if len(peer.Grants) != 2 {
		t.Fatal("new grant overwrote old rule")
	}
	if err := b.EditGrants(a.Node(), second, true, func([]Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	peer, _ = b.Peer(a.Node())
	if len(peer.Grants) != 1 || peer.Grants[0].Target != "b" {
		t.Fatal("removal changed unrelated rule")
	}
}

func TestPairingApproveIsIdempotentAndConflictsAreNotExpired(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	_, err := a.Claim(context.Background(), i, []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}})
	if err != nil {
		t.Fatal(err)
	}
	authorize := func(Owner, []Scope) error { return nil }
	if err := b.Approve(i.ID, "a", true, authorize); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(i.ID, "a", true, authorize); err != nil {
		t.Fatal("repeat approval failed", err)
	}
	if err := b.Approve(i.ID, "a", false, authorize); err == nil || strings.Contains(err.Error(), "expired") {
		t.Fatal("contradictory decision did not identify current state", err)
	}
}

func TestPairingInviteTrimsOnlyOuterWhitespace(t *testing.T) {
	_, _, _, encoded := pairFixture(t)
	if _, err := DecodeInvite(" \t" + encoded + "\r\n"); err != nil {
		t.Fatal("pasted invitation rejected", err)
	}
	if _, err := DecodeInvite(encoded[:12] + " " + encoded[12:]); err == nil {
		t.Fatal("internal byte corruption accepted")
	}
}
