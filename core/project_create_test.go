package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type projectCreationRegistrarFixture struct{ begins atomic.Int32 }

func (f *projectCreationRegistrarFixture) Begin(_ context.Context, name string) (ProjectRegistration, error) {
	f.begins.Add(1)
	return ProjectRegistration{Code: "device-secret-" + name, URL: "https://accounts.feishu.cn/authorize?name=" + name, Base: feishuAccountsBaseURL, Expires: time.Now().Add(time.Hour)}, nil
}

type projectCreationBlockingRegistrar struct {
	projectCreationRegistrarFixture
	entered chan struct{}
	release chan struct{}
}

func (f *projectCreationBlockingRegistrar) Poll(ctx context.Context, registration ProjectRegistration) (ProjectRegistration, string, error) {
	close(f.entered)
	select {
	case <-f.release:
		return f.projectCreationRegistrarFixture.Poll(ctx, registration)
	case <-ctx.Done():
		return registration, "waiting", ctx.Err()
	}
}

func TestProjectCreationCancellationDuringApprovalPreservesCredentialsAndRecoversSave(t *testing.T) {
	f := newLiveFixture(t)
	owner := relaypeer.Owner{Project: "a", Platform: "test", User: "admin", Session: "test:a-chat:admin"}
	f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	registrar := &projectCreationBlockingRegistrar{entered: make(chan struct{}), release: make(chan struct{})}
	var attempts atomic.Int32
	if err := f.rm.SetProjectCreation(ProjectCreationCallbacks{Apply: func(_ string, _ projectcreate.Spec, credentials projectcreate.Credentials) error {
		if credentials.AppSecret != "approved-secret" {
			t.Error("approved credentials lost")
		}
		if attempts.Add(1) == 1 {
			return errors.New("simulated config save failure")
		}
		return nil
	}}, registrar, ""); err != nil {
		t.Fatal(err)
	}
	p := f.rm.creation
	batch := projectCreationBatch{ID: strings.Repeat("a", 48), Owner: owner, State: "active", Created: time.Now(), Expires: time.Now().Add(time.Hour), Items: []projectCreationItem{{State: "waiting", Spec: projectcreate.Spec{Name: "first"}}, {State: "queued", Spec: projectcreate.Spec{Name: "second"}}}}
	registration, _ := registrar.Begin(context.Background(), "First")
	batch.Items[0].Secrets, _ = p.seal(batch.ID, registration)
	p.mu.Lock()
	err := p.save(batch)
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { p.advance(batch); close(done) }()
	select {
	case <-registrar.entered:
	case <-time.After(time.Second):
		t.Fatal("poll did not start")
	}
	cancelled := make(chan error, 1)
	go func() { _, err := p.confirm(batch.ID, owner, true); cancelled <- err }()
	select {
	case err := <-cancelled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("network request blocked cancel callback")
	}
	close(registrar.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("poll did not finish")
	}
	batch, err = p.batch(batch.ID, owner)
	if err != nil || batch.State != "cancelling" || batch.Items[0].State != "save_failed" || batch.Items[0].Secrets == "" || batch.Items[1].State != "cancelled" {
		t.Fatal("cancel lost an approved app", err)
	}
	// Reconstruct the worker with only durable state; no second authorization.
	p.cancel()
	<-p.stopped
	recovered := &ProjectCreator{rm: p.rm, callbacks: p.callbacks, registrar: p.registrar, ctx: context.Background(), inflight: map[string]bool{}}
	if _, err := recovered.retry(batch.ID, owner); err != nil {
		t.Fatal(err)
	}
	recovered.advance(batch)
	recovered.advance(batch)
	batch, err = p.batch(batch.ID, owner)
	if err != nil || batch.State != "cancelled" || batch.Items[0].State != "saved" || attempts.Load() != 2 || registrar.begins.Load() != 1 {
		t.Fatal("approved app recovery did not complete once", err)
	}
}

func (*projectCreationRegistrarFixture) Poll(_ context.Context, registration ProjectRegistration) (ProjectRegistration, string, error) {
	registration.Credentials = &projectcreate.Credentials{AppID: "app-" + registration.Code, AppSecret: "approved-secret", Owner: "per-app-owner", Platform: "feishu"}
	return registration, "approved", nil
}

func TestProjectCreationSequentialDurableAuthorizationAndPrivateBatchPage(t *testing.T) {
	f := newLiveFixture(t)
	owner := relaypeer.Owner{Project: "a", Platform: "test", User: "admin", Session: "test:a-chat:admin"}
	f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	RegisterAgent("creation-fixture", func(map[string]any) (Agent, error) { return &stubAgent{}, nil })
	t.Cleanup(func() { delete(agentFactories, "creation-fixture") })
	registrar := &projectCreationRegistrarFixture{}
	var applied atomic.Int32
	err := f.rm.SetProjectCreation(ProjectCreationCallbacks{
		Preview: func(plan projectcreate.Plan) (projectcreate.Plan, error) { return plan, projectcreate.Validate(plan) },
		Apply: func(id string, spec projectcreate.Spec, credentials projectcreate.Credentials) error {
			if credentials.Owner != "per-app-owner" || credentials.AppSecret != "approved-secret" {
				t.Error("approval identity lost")
			}
			applied.Add(1)
			return nil
		},
	}, registrar, "http://127.0.0.1:9820/api/v1/setup/project-batch")
	if err != nil {
		t.Fatal(err)
	}
	p := f.rm.creation
	batch, err := p.create(owner, projectcreate.Plan{Items: []projectcreate.Spec{
		{Name: "first", BotName: "First", Agent: "creation-fixture"},
		{Name: "second", BotName: "Second", Agent: "creation-fixture"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if registrar.begins.Load() != 0 {
		t.Fatal("preview started authorization")
	}
	if _, err := p.confirm(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if _, err := p.confirm(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	advance := func() projectCreationBatch {
		t.Helper()
		p.mu.Lock()
		current, err := p.batch(batch.ID, owner)
		if err != nil {
			t.Fatal(err)
		}
		for i := range current.Items {
			current.Items[i].Next = time.Time{}
		}
		if err := p.save(current); err != nil {
			t.Fatal(err)
		}
		p.mu.Unlock()
		p.advance(current)
		updated, err := p.batch(batch.ID, owner)
		if err != nil {
			t.Fatal(err)
		}
		return updated
	}
	batch = advance()
	if registrar.begins.Load() != 1 || batch.Items[1].State != "queued" {
		t.Fatal("second authorization started before first approval")
	}
	raw, _ := json.Marshal(batch)
	if strings.Contains(string(raw), "device-secret") || strings.Contains(string(raw), "approved-secret") {
		t.Fatal("creation journal contains plaintext secrets")
	}
	requestPage := func(token string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"ID": batch.ID, "Token": token})
		response := httptest.NewRecorder()
		p.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(payload))))
		return response
	}
	if requestPage("wrong").Code != http.StatusForbidden {
		t.Fatal("batch page exposed private authorization without its capability")
	}
	response := requestPage(p.token(batch))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "device-secret") || !strings.Contains(response.Body.String(), "First") {
		t.Fatal("private batch page omitted item or exposed secret")
	}
	batch = advance()
	if applied.Load() != 1 || registrar.begins.Load() != 1 || batch.Items[0].State != "saved" {
		t.Fatal("first authorization was not durably applied")
	}
	batch = advance()
	batch = advance()
	batch = advance()
	if batch.State != "complete" || applied.Load() != 2 || registrar.begins.Load() != 2 {
		t.Fatal("batch did not finish sequentially")
	}
	advance()
	if applied.Load() != 2 || registrar.begins.Load() != 2 {
		t.Fatal("completed batch repeated an effect")
	}
	f.rm.SetInstanceAdmins(nil)
	if requestPage(p.token(batch)).Code != http.StatusForbidden {
		t.Fatal("revoked administrator retained batch access")
	}
}

func TestProjectCreationBatchNamingAndAuthorizationURL(t *testing.T) {
	for command, want := range map[string]string{"pr": "provider", "pro": "provider", "provider": "provider", "proj": "project", "project": "project"} {
		if got := matchPrefix(command, builtinCommands); got != want {
			t.Fatalf("command %s = %s, want %s", command, got, want)
		}
	}
	plan, err := creationPlanFromForm("codex", map[string]string{"count": "3", "start": "4", "name": "dev-", "bot": "Robot-", "template": "source"})
	if err != nil || plan.Items[0].Name != "dev-4" || plan.Items[2].BotName != "Robot-6" {
		t.Fatal("batch names are wrong", err)
	}
	for _, link := range []string{"https://accounts.feishu.cn.evil.invalid/auth", "http://accounts.feishu.cn/auth", "https://user:pass@accounts.feishu.cn/auth", "https://accounts.feishu.cn:8443/auth"} {
		if validProjectAuthorizationURL(link) {
			t.Fatal("unsafe authorization URL accepted")
		}
	}
}

func TestProjectCreationBatchLinkNormalizesWebSocketAndDedicatedPath(t *testing.T) {
	for _, entrance := range []string{"https://instance.invalid", "https://instance.invalid" + relaypeer.Path, "wss://instance.invalid" + relaypeer.Path} {
		t.Run(entrance, func(t *testing.T) {
			f := newLiveFixture(t)
			if err := f.rm.ensurePeers(); err != nil {
				t.Fatal(err)
			}
			if err := f.rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "127.0.0.1:0", URL: entrance, TrustedProxy: true}); err != nil {
				t.Fatal(err)
			}
			p := &ProjectCreator{rm: f.rm}
			batch := projectCreationBatch{ID: strings.Repeat("a", 48), Expires: time.Now().Add(time.Hour)}
			link, err := url.Parse(p.pageURL(batch))
			if err != nil || link.Scheme != "https" || link.Path != relaypeer.Path || link.RawQuery != "project_batch=1" || link.Fragment != batch.ID+"."+p.token(batch) {
				t.Fatal("batch link does not reach the browser HTTP handler", link, err)
			}
		})
	}
}
