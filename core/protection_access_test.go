package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

func accessPanel(t *testing.T, e *Engine, key, user string) CardForm {
	t.Helper()
	card := e.handleAuthenticatedCardNavWithForms("nav:/protect", key, user, true)
	for _, elem := range card.Elements {
		if f, ok := elem.(CardForm); ok {
			return f
		}
	}
	t.Fatal("access form not found")
	return CardForm{}
}

func applyAccess(t *testing.T, e *Engine, key, user, id, scope, feature, dirs string) *Card {
	t.Helper()
	card, _ := e.protectionPanelFor([]string{"save"}, key, user, true, false, true, &CardFormSubmission{ID: id, Values: map[string]string{"scope": scope, "features": feature, "directories": dirs}})
	return card
}

func TestProtectionAccessRejectsStaleAndForgedGrant(t *testing.T) {
	env, a := protectionEnv(t)
	e := env.engine
	key := "test:admin"
	dirs := []credentialguard.Directory{{Name: "docs", Path: t.TempDir()}, {Name: "out", Path: t.TempDir(), Writable: true}}
	e.SetProtectionResources(dirs, []string{"sub/private"}, nil)
	require.NoError(t, e.changeProtection(true, 0))
	session := e.sessions.GetOrCreateActive(key)
	for _, invalid := range []string{"w1", "r1,w1", "r2,w2", "w2,w2", "r3", "/tmp", "../outer"} {
		form := accessPanel(t, e, key, "admin")
		applyAccess(t, e, key, "admin", form.ID, "session", "files", invalid)
		_, rev := e.projectState.protection()
		require.EqualValues(t, 1, rev)
	}
	f := accessPanel(t, e, key, "admin")
	for _, tc := range [][2]string{{key, "guest"}, {key, "second-admin"}, {"test:other", "admin"}} {
		applyAccess(t, e, tc[0], tc[1], f.ID, "project", "files", "r1")
		_, rev := e.projectState.protection()
		require.EqualValues(t, 1, rev)
	}
	session.SetActiveProvider("second")
	require.Contains(t, applyAccess(t, e, key, "admin", f.ID, "project", "files", "r1").RenderText(), "expired")
	f = accessPanel(t, e, key, "admin")
	dirs[0].Path = t.TempDir()
	e.SetProtectionResources(dirs, nil, nil)
	require.Contains(t, applyAccess(t, e, key, "admin", f.ID, "project", "files", "r1").RenderText(), "expired")
	f = accessPanel(t, e, key, "admin")
	require.Contains(t, applyAccess(t, e, key, "admin", f.ID, "project", "images,env", "r1,w2").RenderText(), "Saved.")
	require.Contains(t, applyAccess(t, e, key, "admin", f.ID, "project", "files", "r1").RenderText(), "expired")
	r, err := e.protectionRequest(a, session)
	require.NoError(t, err)
	require.False(t, r.policy.Files)
	require.Equal(t, dirs, r.Access.Directories)
	require.Contains(t, r.Access.Hide, ".env")
	persist := NewProjectStateStore(filepath.Join(env.tempDir, "project.json"))
	v, local := persist.policy(r.accessKey)
	require.False(t, local)
	require.True(t, v.Images)
	require.Len(t, v.Directories, 2)
	session.SetActiveProvider("first")
	r, err = e.protectionRequest(a, session)
	require.NoError(t, err)
	require.Empty(t, r.Access.Directories)
	require.True(t, r.suspended)
	session.SetActiveProvider("second")
	dirs[1].Writable = false
	e.SetProtectionResources(dirs, nil, nil)
	r, err = e.protectionRequest(a, session)
	require.NoError(t, err)
	require.Equal(t, dirs[:1], r.Access.Directories)
	require.True(t, r.suspended)
}

func protectedTestClient(t *testing.T, cron bool) (*protectedClient, *audioVideoStubPlatform, *protectionAgent) {
	t.Helper()
	env, a := protectionEnv(t)
	e := env.engine
	require.NoError(t, e.changeProtection(true, 0))
	key := "test:admin"
	s := e.sessions.GetOrCreateActive(key)
	r, err := e.protectionRequest(a, s)
	require.NoError(t, err)
	if cron {
		store, err := NewCronStore(t.TempDir())
		require.NoError(t, err)
		e.SetCronScheduler(NewCronScheduler(store))
		t.Cleanup(e.cronScheduler.Stop)
		r.policy.Cron = true
		r.policy.Provider = providerBinding(&r.Provider)
		require.NoError(t, e.saveProtectionAccess(&r, "session", r.policy, 1))
		r, err = e.protectionRequest(a, s)
		require.NoError(t, err)
	}
	gen, ok := s.TryLock()
	require.True(t, ok)
	t.Cleanup(func() { s.Unlock(gen) })
	client := e.bindProtectedClient(&r, key, key, s)
	p := &audioVideoStubPlatform{}
	p.n = "test"
	e.interactiveStates[key] = &interactiveState{protected: true, protectedTurn: gen, ccSessionKey: key, platform: p, replyCtx: "ctx", busySession: s, protectedClient: client}
	return client, p, a
}

func protectedRequest(t *testing.T, c *protectedClient, path string, v any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	method := http.MethodPost
	if v == nil {
		method = http.MethodGet
	}
	q := httptest.NewRequest(method, path, bytes.NewReader(data))
	q.Host = "unix"
	result := httptest.NewRecorder()
	c.ServeHTTP(result, q)
	return result
}

func TestProtectedDeliveryBoundToTaskAndFileLimit(t *testing.T) {
	c, p, _ := protectedTestClient(t, false)
	e := c.engine
	q := SendRequest{Files: []FileAttachment{{FileName: "demo.html", Data: []byte("example"), MimeType: "text/html"}}}
	send := func(q SendRequest) int { return protectedRequest(t, c, "/send", q).Code }
	require.Equal(t, 200, send(q))
	require.Equal(t, q.Files, p.files)
	for _, invalid := range []SendRequest{{Project: "wrong"}, {SessionKey: "test:other"}, {AtAll: true}, {CWD: "/tmp"}, {WorkDir: "/tmp"}, {TTSText: "extra"}} {
		invalid.Files = q.Files
		require.Equal(t, 403, send(invalid))
	}
	require.Equal(t, 403, send(SendRequest{Message: "text only"}))
	require.Equal(t, 403, send(SendRequest{Audios: q.Files}))
	require.Equal(t, 403, send(SendRequest{Files: []FileAttachment{{FileName: "../raw", Data: []byte("x")}}}))
	require.Equal(t, 403, protectedRequest(t, c, "/send", map[string]any{"path": "some-path", "files": q.Files}).Code)
	require.Equal(t, 403, protectedRequest(t, c, "/sessions", nil).Code)
	e.SetMaxAttachmentSize(6)
	require.Equal(t, 403, send(q))
	e.SetMaxAttachmentSize(20)
	e.SetAttachmentSendEnabled(false)
	require.Equal(t, 403, send(q))
	e.SetAttachmentSendEnabled(true)
	media := SendRequest{Images: []ImageAttachment{{FileName: "a.png", MimeType: "image/png", Data: []byte("img")}}, Videos: []FileAttachment{{FileName: "v.mp4", MimeType: "video/mp4", Data: []byte("vid")}}, Audios: []FileAttachment{{FileName: "v.mp3", MimeType: "audio/mpeg", Data: []byte("aud")}}}
	require.Equal(t, 200, send(media))
	require.Len(t, p.images, 1)
	require.Len(t, p.audios, 1)
	require.Len(t, p.videos, 1)
	c.policy.Media = false
	require.Equal(t, 403, send(media))
	require.Len(t, p.images, 1)
	c.policy.Files = false
	require.Equal(t, 403, send(q))
	c.policy.Files = true
	st := e.interactiveStates[c.chat]
	st.replyCtx = nil
	require.Equal(t, 403, send(q))
	st.replyCtx = "ctx"
	st.protectionRestart = true
	require.Equal(t, 403, send(q))
	st.protectionRestart = false
	st.ccSessionKey = "test:other"
	require.Equal(t, 403, send(q))
	st.ccSessionKey = c.chat
	st.protectedClient = nil
	require.Equal(t, 403, send(q))
	require.Len(t, p.files, 1)
}

func TestProtectedCronOnlyOwnPromptJobs(t *testing.T) {
	c, _, a := protectedTestClient(t, true)
	e := c.engine
	req := CronAddRequest{Prompt: "scheduled check", CronExpr: "0 12 * * *"}
	denied := req
	denied.Exec = "no"
	denied.Project = "other"
	call := func(action string, v any) *httptest.ResponseRecorder {
		return protectedRequest(t, c, "/cron/"+action, v)
	}
	require.Equal(t, 403, call("add", denied).Code)
	require.Equal(t, 200, call("add", req).Code)
	j := e.cronScheduler.Store().List()[0]
	require.True(t, e.allowProtectedJob(j, a, c.session))
	require.Equal(t, 200, call("info?id="+j.ID, nil).Code)
	require.NotContains(t, call("list", nil).Body.String(), c.chat)
	require.NotContains(t, call("list", nil).Body.String(), j.ProtectedGrant)
	require.Equal(t, 403, call("edit", map[string]string{"id": j.ID, "field": "exec", "value": "not allowed"}).Code)
	require.Equal(t, 403, call("exec", map[string]string{"id": j.ID}).Code)
	require.Equal(t, 200, call("edit", map[string]string{"id": j.ID, "field": "prompt", "value": "updated"}).Code)
	require.Equal(t, 403, call("del", map[string]string{"id": "other"}).Code)
	e.SetDisabledCommands([]string{"cron"})
	require.Equal(t, 403, call("add", req).Code)
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
	e.SetDisabledCommands(nil)
	c.session.SetActiveProvider("second")
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
	c.session.SetActiveProvider("first")
	require.True(t, e.allowProtectedJob(j, a, c.session))
	require.NoError(t, e.changeProtection(false, 2))
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
	require.Equal(t, 403, call("list", nil).Code)
	require.NoError(t, e.changeProtection(true, 3))
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
}

func TestProtectedPromptRunsOnlyInOriginalAuthorizedSession(t *testing.T) {
	c, _, a := protectedTestClient(t, true)
	e := c.engine
	call := func(action string, v any) *httptest.ResponseRecorder {
		return protectedRequest(t, c, "/cron/"+action, v)
	}
	req := CronAddRequest{Prompt: "scheduled check", CronExpr: "0 12 * * *"}
	require.Equal(t, 200, call("add", req).Code)
	id := c.jobs()[0].ID
	require.Equal(t, 200, call("del", map[string]string{"id": id}).Code)
	require.Empty(t, c.jobs())
	require.Equal(t, 200, call("add", req).Code)
	j := e.cronScheduler.Store().List()[0]
	c.session.Unlock(0)
	require.Equal(t, 403, call("list", nil).Code)
	p := &cujReplyCtxPlatform{&stubPlatformEngine{n: "test"}}
	e.platforms = []Platform{p}
	r, err := e.protectionRequest(a, c.session)
	require.NoError(t, err)
	r.policy.Images = false
	require.NoError(t, e.saveProtectionAccess(&r, "session", r.policy, 2))
	require.True(t, e.allowProtectedJob(j, a, c.session))
	require.NoError(t, e.ExecuteCronJob(j))
	require.Contains(t, p.getSent(), "received by first")
	require.Equal(t, []string{"first/"}, a.starts())
	r.policy.Cron = false
	require.NoError(t, e.saveProtectionAccess(&r, "session", r.policy, 3))
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
	r.policy.Cron = true
	require.NoError(t, e.saveProtectionAccess(&r, "session", r.policy, 4))
	require.ErrorIs(t, e.ExecuteCronJob(j), errProtectedJob)
}

func TestProtectionAccessReopeningRetiresConfirmation(t *testing.T) {
	env, a := protectionEnv(t)
	e := env.engine
	const key = "test:admin"
	require.NoError(t, e.changeProtection(true, 0))
	card := e.handleAuthenticatedCardNav("nav:/protect", key, "admin")
	confirm := e.handleAuthenticatedCardNav(card.CollectButtons()[0][0].Data, key, "admin")
	old := confirm.CollectButtons()[0][0].Data
	form := accessPanel(t, e, key, "admin")
	require.Contains(t, e.handleAuthenticatedCardNav(old, key, "admin").RenderText(), "expired")
	require.True(t, a.required())
	s := e.sessions.GetOrCreateActive(key)
	require.Contains(t, applyAccess(t, e, key, "admin", form.ID, "project", "images", "").RenderText(), "Saved.")
	f := accessPanel(t, e, key, "admin")
	require.Contains(t, applyAccess(t, e, key, "admin", f.ID, "session", "files", "").RenderText(), "Saved.")
	f = accessPanel(t, e, key, "admin")
	c, _ := e.protectionPanelFor([]string{"inherit"}, key, "admin", true, false, true, &CardFormSubmission{ID: f.ID})
	require.Contains(t, c.RenderText(), "Using project defaults")
	r, err := e.protectionRequest(a, s)
	require.NoError(t, err)
	require.True(t, r.policy.Images)
	require.False(t, r.policy.Files)
	f = accessPanel(t, e, key, "admin")
	c, _ = e.protectionPanelFor([]string{"defaults"}, key, "admin", true, false, true, &CardFormSubmission{ID: f.ID, Values: map[string]string{"scope": "project"}})
	require.Contains(t, c.RenderText(), "Saved.")
	r, err = e.protectionRequest(a, s)
	require.NoError(t, err)
	require.Equal(t, defaultProtectionPolicy(), r.policy)
}

type protectedDeliveryAgent struct {
	*protectionAgent
	ready   chan ProtectionRequest
	release chan struct{}
}

func (a *protectedDeliveryAgent) StartProtectedSession(_ context.Context, id string, r ProtectionRequest) (AgentSession, error) {
	s, err := a.start(r.Provider.Name, id)
	if err != nil {
		return nil, err
	}
	return &protectedDeliverySession{AgentSession: s, onSend: func() {
		a.ready <- r
		select {
		case <-a.release:
		case <-time.After(10 * time.Second):
		}
	}}, nil
}

type protectedDeliverySession struct {
	AgentSession
	onSend func()
}

func (s *protectedDeliverySession) Send(prompt, id string, images []ImageAttachment, files []FileAttachment) error {
	s.onSend()
	return s.AgentSession.Send(prompt, id, images, files)
}

func TestProtectedDeliveryDuringReceiveMessage(t *testing.T) {
	env, a := protectionEnv(t)
	e := env.engine
	agent := &protectedDeliveryAgent{a, make(chan ProtectionRequest, 1), make(chan struct{}, 1)}
	e.agent = agent
	p := &stubMediaPlatform{}
	p.n = "test"
	e.platforms = []Platform{p}
	const key = "test:admin"
	require.NoError(t, e.changeProtection(true, 0))
	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "admin", MessageID: "id", ReplyCtx: "current", Content: "provide an HTML file"})
	var r ProtectionRequest
	select {
	case r = <-agent.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not receive prompt")
	}
	require.NotNil(t, r.Access.Handler)
	require.Contains(t, r.ToolInstructions, "cc-connect send")
	require.NotContains(t, r.ToolInstructions, key)
	require.NotContains(t, r.ToolInstructions, r.Provider.APIKey)
	c := r.Access.Handler.(*protectedClient)
	q := SendRequest{Message: "Your document", Files: []FileAttachment{{FileName: "output.html", Data: []byte("<p>ready</p>")}}}
	require.Equal(t, 200, protectedRequest(t, c, "/send", q).Code)
	require.Contains(t, p.getSent(), q.Message)
	require.Equal(t, q.Files, p.files)
	agent.release <- struct{}{}
	waitAttentionSessionIdle(t, e, key)
	require.Equal(t, 403, protectedRequest(t, c, "/send", q).Code)
	require.True(t, c.matches(a, c.session, key, nil))
	require.False(t, c.matches(a, c.session, "test:other", nil))
	c.session.SetActiveProvider("second")
	require.False(t, c.matches(a, c.session, key, nil))
}
