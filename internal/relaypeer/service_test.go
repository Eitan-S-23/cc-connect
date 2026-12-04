package relaypeer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/gorilla/websocket"
)

func pairFixture(t *testing.T) (*Service, *Service, Invite, string) {
	t.Helper()
	newService := func() *Service {
		db, err := relaytask.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(db, func(_ context.Context, c *Connection, op string, data json.RawMessage) (any, error) {
			var v string
			_ = json.Unmarshal(data, &v)
			return op + ":" + v, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
		return s
	}
	a, b := newService(), newService()
	server := httptest.NewTLSServer(b)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	a.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	b.state.Listener.URL = server.URL
	encoded, err := b.Invite(Owner{Project: "b", Platform: "test", Session: "chat", User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := a.Probe(context.Background(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	return a, b, invite, encoded
}

func TestHandshakeHonorsContextAfterWebSocketUpgrade(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			db, err := relaytask.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s, err := New(db, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close(); _ = db.Close() })
			ready := make(chan *websocket.Conn, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				ws, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = ws.Close() }()
				var h hello
				if ws.ReadJSON(&h) != nil {
					return
				}
				ready <- ws
				_, _, _ = ws.ReadMessage() // Deliberately never send the challenge.
			}))
			t.Cleanup(server.Close)
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			s.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			ctx, cancel := context.WithCancel(context.Background())
			if mode == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
			}
			defer cancel()
			done := make(chan error, 1)
			go func() {
				ws, _, err := s.clientHandshake(ctx, server.URL, s.Node(), authentication{Mode: "probe"}, "")
				if ws != nil {
					_ = ws.Close()
				}
				done <- err
			}()
			select {
			case ws := <-ready:
				defer func() { _ = ws.Close() }()
			case <-time.After(2 * time.Second):
				t.Fatal("websocket did not upgrade")
			}
			if mode == "cancel" {
				cancel()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("stalled handshake succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("handshake ignored context after upgrade")
			}
		})
	}
}
func await(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("condition timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPairIdentityScopesCodeAndBidirectionalWSS(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	scopes := []Scope{{Source: "a", Target: "b", Operations: []string{"submit", "query"}}}
	code, err := a.Claim(context.Background(), i, scopes)
	if err != nil {
		t.Fatal(err)
	}
	pending := b.Pending()
	if len(pending) != 1 || pending[0].Code != code || pending[0].Secret != "" {
		t.Fatal(pending)
	}
	wrong := []Scope{{Source: "a", Target: "b", Operations: []string{"read"}}}
	if _, err = a.Claim(context.Background(), i, wrong); err == nil {
		t.Fatal("changed final permission request accepted")
	}
	if err = b.Approve(i.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if state, err := a.CompletePair(context.Background(), i, "b"); err != nil || state != "approved" {
		t.Fatal(state, err)
	}
	await(t, func() bool { return a.Online(b.Node()) && b.Online(a.Node()) })
	var out string
	if err = a.Call(context.Background(), b.Node(), "test", "forward", &out); err != nil || out != "test:forward" {
		t.Fatal(out, err)
	}
	if err = b.Call(context.Background(), a.Node(), "test", "reverse", &out); err != nil || out != "test:reverse" {
		t.Fatal(out, err)
	}
	if _, err = a.Claim(context.Background(), i, scopes); err == nil {
		t.Fatal("invitation reused")
	}
}

func TestWrongPinnedIdentityDoesNotSendInvitation(t *testing.T) {
	a, _, i, _ := pairFixture(t)
	i.Node = a.Node()
	if _, err := a.Probe(context.Background(), mustInvite(t, i)); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatal(err)
	}
}
func mustInvite(t *testing.T, i Invite) string {
	t.Helper()
	s, err := i.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestInviteBoundsExpiryAndCloudStudio(t *testing.T) {
	_, _, i, _ := pairFixture(t)
	i.URL = "https://" + strings.Repeat("x", 1000) + ".example"
	if _, err := i.Encode(); err == nil {
		t.Fatal("oversize invite")
	}
	i.URL = "https://example.test"
	i.Expires = time.Now().Add(-time.Second).Unix()
	if _, err := DecodeInvite(mustInvite(t, i)); err == nil {
		t.Fatal("expired invite")
	}
	env := map[string]string{"X_IDE_SPACE_KEY": "space", "X_IDE_SPACE_REGION": "ap", "X_IDE_SPACE_HOST": "studio.example"}
	url, err := CloudStudioURL(func(k string) string { return env[k] }, 9000)
	if err != nil || url != "https://space--9000.ap.studio.example" {
		t.Fatal(url, err)
	}
	for _, url := range []string{"http://example.test", "https://example.test?secret=x", "https://user:pass@example.test", "https://example.test/admin"} {
		if _, err := Endpoint(url); err == nil {
			t.Fatal(url)
		}
	}
}

func TestConnectionReplacementFencesOldSocketAndNoTransitiveRoute(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	scopes := []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}}
	if _, err := a.Claim(context.Background(), i, scopes); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(i.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CompletePair(context.Background(), i, "b"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return b.Online(a.Node()) })
	b.mu.Lock()
	old := b.conns[a.Node()]
	b.mu.Unlock()
	ws, _, err := a.clientHandshake(context.Background(), i.URL, b.Node(), authentication{Mode: "connect"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Close() }()
	await(t, func() bool { return !b.Current(old) })
	if err = b.Guard(old, "a", "b", "submit", func() error { t.Fatal("old socket admitted"); return nil }); err == nil {
		t.Fatal("old connection accepted")
	}
	if err = a.Call(context.Background(), "unconnected-third-node", "ping", nil, nil); err == nil {
		t.Fatal("invented transit route")
	}
}

func TestThreeNodesRequireEveryDirectPairAndRevocationKeepsIdentity(t *testing.T) {
	a, b, i, _ := pairFixture(t)
	grant := []Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}}
	if _, err := a.Claim(context.Background(), i, grant); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(i.ID, "a", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CompletePair(context.Background(), i, "b"); err != nil {
		t.Fatal(err)
	}
	db, err := relaytask.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(db, func(context.Context, *Connection, string, json.RawMessage) (any, error) { return "third", nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(); _ = db.Close() })
	c.TLSConfig = a.TLSConfig
	encoded, err := b.Invite(Owner{Project: "b", Platform: "test", User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	ci, err := c.Probe(context.Background(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Claim(context.Background(), ci, grant); err != nil {
		t.Fatal(err)
	}
	if err = b.Approve(ci.ID, "c", true, func(Owner, []Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = c.CompletePair(context.Background(), ci, "b"); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool {
		return a.Online(b.Node()) && c.Online(b.Node()) && b.Online(a.Node()) && b.Online(c.Node())
	})
	var out string
	if err = b.Call(context.Background(), c.Node(), "test", "reverse", &out); err != nil || out != "third" {
		t.Fatal(out, err)
	}
	if err = a.Call(context.Background(), c.Node(), "test", nil, nil); err == nil {
		t.Fatal("A-B-C became A-C")
	}
	b.mu.Lock()
	conn := b.conns[a.Node()]
	b.mu.Unlock()
	if err = b.Guard(conn, "a", "b", "submit", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err = b.SetGrants(a.Node(), nil, func(scopes []Scope) error {
		if len(scopes) != 1 {
			t.Fatal("old authority omitted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = b.Guard(conn, "a", "b", "submit", func() error { t.Fatal("revocation bypassed"); return nil }); err == nil {
		t.Fatal("revocation accepted")
	}
	if _, ok := b.Peer(a.Node()); !ok {
		t.Fatal("revocation erased identity/replay domain")
	}
}
