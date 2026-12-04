package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayPeerFormActorSessionExpiryFieldsAndPrivateContext(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	base := Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	owner := f.b.peerOwner(&base)
	form := peerForm{ID: "fixture-form", Kind: "alias", Owner: owner, Expires: time.Now().Add(time.Minute), Fields: []string{"alias", "project"}}
	for _, which := range []string{"actor", "session", "expired", "unknown-field", "private"} {
		t.Run(which, func(t *testing.T) {
			f.rm.peersMu.Lock()
			f.rm.peerForms = map[string]peerForm{form.ID: form}
			f.rm.peersMu.Unlock()
			msg := base
			msg.Form = &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "external", "project": "b"}}
			switch which {
			case "actor":
				msg.UserID = "other"
			case "session":
				msg.SessionKey = "test:other:admin"
			case "expired":
				f.rm.peersMu.Lock()
				expired := form
				expired.Expires = time.Now().Add(-time.Minute)
				f.rm.peerForms[form.ID] = expired
				f.rm.peersMu.Unlock()
			case "unknown-field":
				msg.Form.Values["private"] = "true"
			case "private":
				msg.ReplyCtx = liveTestContext{key: base.SessionKey, private: false}
			}
			if err := f.b.peerAuthority(f.pb, &msg); err == nil {
				if err = f.b.submitPeerForm(f.pb, &msg, "submit"); err == nil {
					t.Fatal("unauthorized form applied")
				}
			}
		})
	}
	if err := f.rm.setProjectAlias("a", "b"); err == nil {
		t.Fatal("alias hijacked local project")
	}
	if err := f.rm.authorizePeerTargets("test", "other", []relaypeer.Scope{{Source: "a", Target: "b", Operations: []string{"submit"}}}); err == nil {
		t.Fatal("unauthorized target approval")
	}
	f.b.cmdRelayPeer(f.pb, &base, []string{"connect", "ccx1.fake-invitation"})
	for _, text := range f.pb.getSent() {
		if strings.Contains(text, "ccx1.fake-invitation") {
			t.Fatal("secret reflected into chat")
		}
	}
}

func TestRelayPairFormPersistenceAndFailureRecovery(t *testing.T) {
	for _, failStore := range []bool{false, true} {
		t.Run(map[bool]string{false: "persist_and_expire", true: "storage_failure"}[failStore], func(t *testing.T) {
			left, right := newLiveFixture(t), newLiveFixture(t)
			for _, f := range []*liveFixture{left, right} {
				if err := f.rm.ensurePeers(); err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewTLSServer(right.rm.peers)
			t.Cleanup(server.Close)
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			left.rm.peers.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			if err := right.rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "127.0.0.1:0", URL: server.URL, TrustedProxy: true}); err != nil {
				t.Fatal(err)
			}
			owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
			encoded, err := right.rm.peers.Invite(owner)
			if err != nil {
				t.Fatal(err)
			}
			invite, err := left.rm.peers.Probe(context.Background(), encoded)
			if err != nil {
				t.Fatal(err)
			}
			form := peerForm{ID: "native-form-id", Kind: "request", Owner: owner, Invite: &invite, Expires: time.Now().Add(time.Minute), Fields: []string{"alias", "source_project", "target_project", "operations"}}
			left.rm.peersMu.Lock()
			left.rm.peerForms = map[string]peerForm{form.ID: form}
			left.rm.peersMu.Unlock()
			if failStore {
				if err = left.rm.tasks.Close(); err != nil {
					t.Fatal(err)
				}
			}
			msg := &Message{Platform: "test", SessionKey: owner.Session, UserID: owner.User, ReplyCtx: liveTestContext{key: owner.Session, private: true}, Form: &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "right", "source_project": "b", "target_project": "b", "operations": "submit,query"}}}
			err = left.b.submitPeerForm(left.pb, msg, "submit")
			if failStore {
				if err == nil {
					t.Fatal("reported pairing saved despite storage failure")
				}
				left.rm.peersMu.Lock()
				retained, ok := left.rm.peerForms[form.ID]
				count := len(left.rm.pairRequests)
				left.rm.peersMu.Unlock()
				if !ok || retained.Invite.Secret == "" || count != 0 {
					t.Fatal("lost retryable form or published uncommitted request")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]peerForm
			if err = left.rm.tasks.Meta("pair_requests", &saved); err != nil {
				t.Fatal(err)
			}
			pending := saved[invite.ID]
			if pending.ID != invite.ID || pending.Invite == nil || pending.Invite.Secret != "" {
				t.Fatal("incorrect durable request identity or retained secret")
			}
			// Expiry must remove by invitation ID, not by the previous native form ID.
			pending.Expires = time.Now().Add(-time.Second)
			left.rm.peersMu.Lock()
			left.rm.pairRequests[invite.ID] = pending
			left.rm.peersMu.Unlock()
			left.rm.pollPairRequests()
			saved = nil
			if err = left.rm.tasks.Meta("pair_requests", &saved); err != nil || len(saved) != 0 {
				t.Fatal(saved, err)
			}
		})
	}
}
