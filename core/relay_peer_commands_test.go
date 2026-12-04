package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type peerSetupPlatform struct {
	stubCardPlatform
	files   []FileAttachment
	fileErr error
}

func (*peerSetupPlatform) SupportsCardForms() bool { return true }
func (*peerSetupPlatform) IsPrivateChat(ctx any) bool {
	c, ok := ctx.(liveTestContext)
	return ok && c.private
}
func (p *peerSetupPlatform) SendFile(_ context.Context, _ any, file FileAttachment) error {
	if p.fileErr != nil {
		return p.fileErr
	}
	p.files = append(p.files, file)
	return nil
}
func (p *peerSetupPlatform) lastCard(t *testing.T) *Card {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.repliedCards) == 0 {
		t.Fatalf("no card received; replies: %v", p.getSent())
	}
	return p.repliedCards[len(p.repliedCards)-1]
}

func TestRelayPeerMenuFullWidthButtons(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, element := range f.b.peerMenu().Elements {
		if row, ok := element.(CardActions); ok {
			rows++
			if len(row.Buttons) != 1 || row.Layout != CardActionLayoutEqualColumns {
				t.Fatal("instance actions must each occupy a full-width row on small screens")
			}
		}
	}
	if rows != 7 {
		t.Fatalf("got %d action rows, want 7", rows)
	}
}

func runPeerFirstInviteJourney(t *testing.T) {
	for _, deliveryFailure := range []bool{false, true} {
		t.Run(map[bool]string{false: "delivery", true: "retry_delivery"}[deliveryFailure], func(t *testing.T) {
			runPeerInviteSetup(t, deliveryFailure)
		})
	}
}

func runPeerInviteSetup(t *testing.T, deliveryFailure bool) {
	t.Setenv("X_IDE_SPACE_KEY", "fixture")
	t.Setenv("IDE_APP_ACCESS_URL_DOMAIN", "app.cloudstudio.work")
	t.Setenv("X_IDE_SPACE_REGION", "")
	t.Setenv("X_IDE_SPACE_HOST", "")
	f := newLiveFixture(t)
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	f.b.platforms = []Platform{p}
	msg := Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	send := func(command string, form *CardFormSubmission) {
		m := msg
		m.Content, m.Form = command, form
		f.b.ReceiveMessage(p, &m)
	}
	send("/relay peer", nil)
	menu := p.lastCard(t)
	button, ok := findCardAction(menu, "cmd:/relay peer invite")
	if !ok {
		t.Fatal("instance menu has no invitation action")
	}
	send(strings.TrimPrefix(button.Value, "cmd:"), nil)
	setup := p.lastCard(t)
	var form CardForm
	for _, element := range setup.Elements {
		if value, ok := element.(CardForm); ok {
			form = value
		}
	}
	if form.ID == "" || len(p.files) != 0 {
		t.Fatalf("first invitation must guide endpoint setup; replies: %v", p.getSent())
	}
	defaults := map[string]string{}
	for _, field := range form.Fields {
		defaults[field.Name] = field.DefaultValue
	}
	if defaults["mode"] != "cloudstudio" || defaults["port"] != "9000" || defaults["alias"] == "" || defaults["url"] != "" {
		t.Fatal("Cloud Studio setup should prefill editable settings and derive the URL from the submitted port")
	}
	// Choose an available port, just as a user may change the suggested port.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	_ = listener.Close()
	if deliveryFailure {
		p.fileErr = errors.New("fixture attachment delivery unavailable")
	}
	send(strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "studio", "mode": "cloudstudio", "port": port, "url": ""}})
	if deliveryFailure {
		menu = p.lastCard(t)
		if !strings.Contains(menu.RenderText(), p.fileErr.Error()) || len(p.files) != 0 {
			t.Fatal("failed file delivery must be visible")
		}
		retry, ok := findCardAction(menu, "cmd:/relay peer invite")
		if !ok {
			t.Fatal("configured listener must leave a usable invitation retry action")
		}
		p.fileErr = nil
		send(strings.TrimPrefix(retry.Value, "cmd:"), nil)
	}
	if len(p.files) != 1 || p.files[0].FileName != "cc-connect-invitation.txt" {
		t.Fatalf("setup confirmation must deliver the requested invitation; replies: %v", p.getSent())
	}
	invite, err := relaypeer.DecodeInvite(string(p.files[0].Data))
	if err != nil || invite.URL != "https://fixture--"+port+".app.cloudstudio.work" {
		t.Fatalf("invitation does not use the submitted Cloud Studio port: %v", err)
	}
	if !strings.Contains(p.lastCard(t).RenderText()+strings.Join(p.getSent(), "\n"), f.b.i18n.T(MsgRelayPeerInviteSent)) {
		t.Fatal("setup did not confirm invitation delivery")
	}
	for _, text := range p.getSent() {
		if strings.Contains(text, "ccx1.") {
			t.Fatal("invitation secret escaped into a text message")
		}
	}
	send("/relay peer invite", nil)
	if len(p.files) != 2 {
		t.Fatal("configured instance should generate another invitation directly")
	}
}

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
