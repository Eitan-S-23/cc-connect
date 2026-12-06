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

func TestRelayLocalManagementBindsExistingSourceSession(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	key := "test:source-chat:admin"
	left.b.sessions.GetOrCreateActive(key)
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: key, User: "admin"}
	if _, err := left.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "bind", Owner: owner, Project: "b@right"}); err != nil {
		t.Fatal(err)
	}
	response := make(chan *RelayResponse, 1)
	go func() {
		r, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: key, Message: "management binding test"})
		if err != nil {
			response <- nil
			return
		}
		response <- r
	}()
	liveAwaitPrompt(t, right.as)
	right.as.events <- Event{Type: EventResult, Content: "MANAGEMENT_BIND_OK", Done: true}
	select {
	case r := <-response:
		if r == nil || r.Response != "MANAGEMENT_BIND_OK" {
			t.Fatalf("binding did not deliver real task: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("task result missing")
	}
	for _, bad := range []relaypeer.Owner{
		{Project: "b", Platform: "test", Session: "test:unknown:admin", User: "admin"},
		{Project: "b", Platform: "test", Session: key, User: "guest"},
		{Project: "b", Platform: "test", Session: key},
		{Project: "b", Platform: "missing", Session: key, User: "admin"},
	} {
		if _, err := left.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "inbox", Owner: bad}); err == nil {
			t.Fatal("unverified management route accepted")
		}
	}
	if _, err := left.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "inbox", Owner: owner}); err != nil {
		t.Fatal(err)
	}
	if got := left.rm.live.Inboxes["b"]; got.SessionKey != key || got.UserID != "admin" || got.Platform != "test" {
		t.Fatal("inbox route not preserved")
	}
	left.b.disabledCmds = map[string]bool{"bind": true}
	if _, err := left.rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "bind", Owner: owner, Project: "b@right"}); err == nil {
		t.Fatal("disabled bind accepted")
	}
}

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
	if len(form.Fields) != 1 || defaults["alias"] == "" {
		t.Fatal("first-use Cloud Studio should ask only for the instance alias")
	}
	// Choose an available port, just as a user may change the suggested port.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	_ = listener.Close()
	t.Setenv("CC_RELAY_PORT", port)
	if deliveryFailure {
		p.fileErr = errors.New("fixture attachment delivery unavailable")
	}
	send(strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "studio"}})
	if deliveryFailure {
		if !strings.Contains(strings.Join(p.getSent(), "\n"), p.fileErr.Error()) || len(p.files) != 0 {
			t.Fatal("failed file delivery must be visible")
		}
		p.fileErr = nil
		send(strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "studio"}})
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
	if len(p.files) != 1 {
		t.Fatal("existing endpoint bypassed alias confirmation")
	}
	form = providerFormFromCard(t, p.lastCard(t))
	if len(form.Fields) != 1 || form.Fields[0].DefaultValue != "studio" {
		t.Fatal("saved alias not prefilled")
	}
	send(strings.TrimPrefix(form.Submit.Value, "cmd:"), &CardFormSubmission{ID: form.ID, Values: map[string]string{"alias": "studio"}})
	if len(p.files) != 2 {
		t.Fatal("configured instance should generate after confirming its name")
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
			// Keep the outcome by invitation ID so old cards can explain expiry.
			pending.Expires = time.Now().Add(-time.Second)
			left.rm.peersMu.Lock()
			left.rm.pairRequests[invite.ID] = pending
			left.rm.peersMu.Unlock()
			left.rm.pollPairRequests()
			saved = nil
			if err = left.rm.tasks.Meta("pair_requests", &saved); err != nil || saved[invite.ID].State != "expired" {
				t.Fatal(saved, err)
			}
		})
	}
}

func TestRelayPairDefaultsAndInstanceAdministratorIsolation(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	f.b.platforms = []Platform{p}
	msg := &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	invite := &relaypeer.Invite{Node: "abcdefghijklmnop", Alias: "remote", Projects: []string{"b", "second"}, Instances: true}
	f.b.openPeerForm(p, msg, "request", invite, "")
	form := providerFormFromCard(t, p.lastCard(t))
	values := map[string]string{}
	for _, field := range form.Fields {
		values[field.Name] = field.DefaultValue
	}
	if values["scope_mode"] != "projects" || values["operations"] != "submit,query,stop,input,artifact" || values["target_project"] != "b" || values["alias"] != "remote" {
		t.Fatal("request defaults missing or excessive", values)
	}
	draftID := form.ID
	f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: "b", Platform: "test", User: "admin"}})
	f.b.openPeerForm(p, msg, "request", invite, "")
	form = providerFormFromCard(t, p.lastCard(t))
	for _, field := range form.Fields {
		values[field.Name] = field.DefaultValue
	}
	if form.ID != draftID || values["scope_mode"] != "projects" || values["direction"] != "forward" {
		t.Fatal("reopening a draft silently expanded its authorization", values)
	}
	f.rm.peersMu.Lock()
	f.rm.removePeerFormLocked(draftID)
	f.rm.peersMu.Unlock()
	f.b.openPeerForm(p, msg, "request", invite, "")
	form = providerFormFromCard(t, p.lastCard(t))
	for _, field := range form.Fields {
		values[field.Name] = field.DefaultValue
	}
	if values["scope_mode"] != "instance" || values["direction"] != "both" || values["future"] != "no" {
		t.Fatal("instance defaults incorrect")
	}
	owner := f.b.peerOwner(msg)
	if !f.rm.instanceAuthority(owner) {
		t.Fatal("explicit instance administrator rejected")
	}
	owner.Project = "a"
	if f.rm.instanceAuthority(owner) {
		t.Fatal("same user ID on a different project inherited authority")
	}
}

func TestRelayPairProjectChoicesUseExternalAliases(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.setProjectAlias("public-b", "b"); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}
	choices := f.rm.peerProjectList(owner)
	if strings.Join(choices, ",") != "a,public-b" {
		t.Fatal("pairing advertised internal names instead of network aliases", choices)
	}
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User, ReplyCtx: liveTestContext{key: owner.Session, private: true}}
	f.b.openPeerForm(p, msg, "request", &relaypeer.Invite{Node: "remote-node", Alias: "remote", Projects: []string{"target"}}, "")
	form := providerFormFromCard(t, p.lastCard(t))
	for _, field := range form.Fields {
		if field.Name == "source_project" && field.DefaultValue != "public-b" {
			t.Fatal("request default cannot match its eventual task source", field.DefaultValue)
		}
	}
}

func TestRelayPairDraftRecoveryAndRepeatedSubmit(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	form := peerForm{ID: "saved-form", Kind: "request", Owner: owner, Expires: time.Now().Add(time.Minute), Invite: &relaypeer.Invite{ID: "invite-id", Projects: []string{"b", "second"}, Instances: true}, Values: map[string]string{"operations": "submit,query"}}
	f.rm.peersMu.Lock()
	err := f.rm.savePeerFormLocked(form)
	f.rm.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]peerForm
	if err = f.rm.tasks.Meta("pair_forms", &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved[form.ID].ProjectChoices) != 2 || !saved[form.ID].InstanceAllowed || saved[form.ID].Values["operations"] != "submit,query" {
		t.Fatal("draft lost verified choices or edits")
	}
	pending := form
	pending.FormID = form.ID
	pending.ID = form.Invite.ID
	pending.State = "connected"
	pending.Kind = "remote"
	f.rm.peersMu.Lock()
	err = f.rm.savePairLocked(pending)
	f.rm.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	msg := &Message{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User, ReplyCtx: liveTestContext{key: owner.Session, private: true}, Form: &CardFormSubmission{ID: form.ID}}
	if err = f.b.submitPeerForm(f.pb, msg, "submit"); err != nil {
		t.Fatal("repeat final submit lost request", err)
	}
	if !strings.Contains(strings.Join(f.pb.getSent(), "\n"), f.b.i18n.T("relay_pair_connected")) {
		t.Fatal("old form did not display current final outcome")
	}
}

func TestRelayPeerEndpointFormsOnlyShowRelevantFields(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	for _, mode := range []string{"listen_cloudstudio", "listen_proxy", "listen_certificate"} {
		f.b.openPeerForm(p, msg, mode, nil, "")
		form := providerFormFromCard(t, p.lastCard(t))
		fields := map[string]bool{}
		for _, field := range form.Fields {
			fields[field.Name] = true
		}
		if fields["certificate"] != (mode == "listen_certificate") || fields["key"] != (mode == "listen_certificate") || fields["url"] != (mode != "listen_cloudstudio") {
			t.Fatal("irrelevant endpoint fields", mode, fields)
		}
	}
}

func TestRelayPairNoticeRetriesAreBounded(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	pending := peerForm{ID: "notice", State: "failed", Owner: relaypeer.Owner{Project: "b", Platform: "missing", Session: "test:b-chat:admin", User: "admin"}}
	f.rm.peersMu.Lock()
	err := f.rm.savePairLocked(pending)
	f.rm.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		f.rm.notifyPairOutcome(pending)
	}
	f.rm.peersMu.Lock()
	attempts := f.rm.pairRequests[pending.ID].NoticeAttempts
	f.rm.peersMu.Unlock()
	if attempts != 1 {
		t.Fatalf("rapid retries bypassed notice budget: %d", attempts)
	}
}

func TestRelayPeerInvalidCloudStudioEnvironmentKeepsProxyMode(t *testing.T) {
	t.Setenv("X_IDE_SPACE_KEY", "workspace")
	t.Setenv("IDE_APP_ACCESS_URL_DOMAIN", "invalid/domain")
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	msg := &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	ready, err := f.b.preparePeerInvitation(p, msg)
	if err != nil || ready {
		t.Fatal("invalid metadata should request the missing proxy address", err)
	}
	card := p.lastCard(t)
	if !strings.Contains(card.RenderText(), f.b.i18n.T("relay_endpoint_cloudstudio_incomplete")) {
		t.Fatal("missing daemon environment diagnosis")
	}
	form := providerFormFromCard(t, card)
	for _, field := range form.Fields {
		if field.Name == "certificate" || field.Name == "key" || field.Name == "email" {
			t.Fatal("Cloud Studio was sent to certificate setup")
		}
	}
}

func TestRelayPairConnectedHasItsOwnNoticeBudget(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	pending := peerForm{ID: "notice", State: "approved", Invite: &relaypeer.Invite{Node: "remote"},
		NoticeAttempts: 5, NoticeNext: time.Now().Add(time.Hour),
		Owner: relaypeer.Owner{Project: "b", Platform: "missing", Session: "test:b-chat:admin", User: "admin"}}
	f.rm.peersMu.Lock()
	err := f.rm.savePairLocked(pending)
	f.rm.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	f.rm.notifyPeerConnected("remote")
	f.rm.peersMu.Lock()
	current := f.rm.pairRequests[pending.ID]
	f.rm.peersMu.Unlock()
	if current.State != "connected" || current.NoticeAttempts != 1 || current.Notified {
		t.Fatal("approval notification failures suppressed the connection notice")
	}
}

func TestRelayPairIncomingNoticeRetriesAndKeepsTerminalReceipt(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	i := relaypeer.Invitation{Invite: relaypeer.Invite{ID: "incoming"}, State: "pending", Applicant: "remote-node", ApplicantAlias: "remote",
		Owner: relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}}
	f.pb.mu.Lock()
	f.pb.fail = true
	f.pb.mu.Unlock()
	f.rm.notifyPair(i)
	f.rm.notifyPair(i)
	var receipts map[string]pairNoticeReceipt
	if err := f.rm.tasks.Meta("pair_notice_receipts", &receipts); err != nil {
		t.Fatal(err)
	}
	receipt := receipts[i.ID]
	if receipt.Attempts != 1 || receipt.Sent {
		t.Fatal("failed notification lost its retry budget")
	}
	receipt.Next = time.Time{}
	receipts[i.ID] = receipt
	if err := f.rm.tasks.SetMeta("pair_notice_receipts", receipts); err != nil {
		t.Fatal(err)
	}
	f.pb.mu.Lock()
	f.pb.fail = false
	f.pb.mu.Unlock()
	f.rm.notifyPair(i)
	if err := f.rm.tasks.Meta("pair_notice_receipts", &receipts); err != nil || !receipts[i.ID].Sent {
		t.Fatal("successful retry not persisted", err)
	}
	i.State = "rejected"
	f.rm.notifyPair(i)
	count := len(f.pb.getSent())
	i.State = "pending"
	f.rm.notifyPair(i)
	if len(f.pb.getSent()) != count {
		t.Fatal("late pending callback revived a terminal notification")
	}
}

func TestRelayPairCancellationBudgetAllowsRetentionCleanup(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	pending := peerForm{ID: "cancelled", State: "cancelled", CancelPending: true, CancelAttempts: 3,
		Finished: time.Now().Add(-8 * 24 * time.Hour), Invite: &relaypeer.Invite{ID: "cancelled", Node: "remote", URL: "https://127.0.0.1:1"}}
	f.rm.peersMu.Lock()
	f.rm.pairTargetNext = map[string]time.Time{}
	err := f.rm.savePairLocked(pending)
	f.rm.peersMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.rm.pairWorkers.Add(1)
	f.rm.runPairRequest(ctx, cancel, pending)
	f.rm.peersMu.Lock()
	defer f.rm.peersMu.Unlock()
	current := f.rm.pairRequests[pending.ID]
	if current.CancelPending || current.CancelAttempts != 4 || current.State != "cancelled" {
		t.Fatal("cancellation remained pending after exhausting its retry budget")
	}
	err = f.rm.rememberPairRequestLocked(peerForm{ID: "new-form", Invite: &relaypeer.Invite{ID: "new-request", Node: "remote"}}, "remote")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := f.rm.pairRequests[pending.ID]; exists {
		t.Fatal("exhausted cancellation retained beyond the retention deadline")
	}
}
