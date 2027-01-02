package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProtectedCronRetryAndScopeNotice(t *testing.T) {
	c, _, _ := protectedTestClient(t, true)
	q := CronAddRequest{CronExpr: "0 9 * * 1", Prompt: "一周摘要"}
	for range 2 {
		w := protectedRequest(t, c, "/cron/add", q)
		require.Equal(t, 200, w.Code)
		require.NotContains(t, w.Body.String(), c.chat)
	}
	require.Len(t, c.jobs(), 1)
	card := c.engine.handleAuthenticatedCardNavWithForms("nav:/protect", c.chat, "admin", true)
	require.Contains(t, card.RenderText(), "scheduled prompts may pause")
}

func TestCronAddRetriesAreScopedAndSurviveReload(t *testing.T) {
	root := t.TempDir()
	newServer := func() *APIServer {
		s, err := NewCronStore(root)
		require.NoError(t, err)
		cs := NewCronScheduler(s)
		t.Cleanup(cs.Stop)
		return &APIServer{cron: cs}
	}
	server := newServer()
	request := func(api *APIServer, key, chat, prompt string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"cron_expr": "0 9 * * *", "prompt": prompt, "project": "local", "request_id": key, "session_key": chat})
		w := httptest.NewRecorder()
		api.handleCronAdd(w, httptest.NewRequest(http.MethodPost, "/cron/add", bytes.NewReader(payload)))
		return w
	}
	const key = "weekly-retry"
	var wg sync.WaitGroup
	responses := make([]*httptest.ResponseRecorder, 10)
	for i := range responses {
		wg.Go(func() { responses[i] = request(server, key, "a", "digest") })
	}
	wg.Wait()
	require.Len(t, server.cron.Store().List(), 1)
	require.Len(t, server.cron.entries, 1)
	job := server.cron.Store().List()[0]
	for _, resp := range responses {
		require.Equal(t, 200, resp.Code)
		require.Contains(t, resp.Body.String(), job.ID)
		require.NotContains(t, resp.Body.String(), key)
	}
	raw, err := os.ReadFile(server.cron.Store().path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), key)
	reload := newServer()
	resp := request(reload, key, "a", "digest")
	require.Equal(t, 200, resp.Code)
	require.Contains(t, resp.Body.String(), job.ID)
	require.Contains(t, resp.Body.String(), `"reused":true`)
	require.NotContains(t, resp.Body.String(), "creation")
	require.Equal(t, http.StatusConflict, request(reload, key, "a", "different").Code)
	require.Equal(t, 200, request(reload, key, "b", "digest").Code)
	require.Equal(t, 200, request(reload, "another", "a", "digest").Code)
	require.Len(t, reload.cron.Store().List(), 3)
}

func TestCronAddImplicitRetryWindow(t *testing.T) {
	c, _, _ := protectedTestClient(t, true)
	q := CronAddRequest{CronExpr: "0 8 * * 1", Prompt: "weekly"}
	require.Equal(t, 200, protectedRequest(t, c, "/cron/add", q).Code)
	cs := c.engine.cronScheduler
	store := cs.Store()
	store.mu.Lock()
	store.jobs[0].CreatedAt = time.Now().Add(-time.Hour)
	store.mu.Unlock()
	require.Equal(t, 200, protectedRequest(t, c, "/cron/add", q).Code)
	require.Len(t, c.jobs(), 2)
}

func TestProtectedCronRetriesRespectEditsAndGrantChanges(t *testing.T) {
	c, _, _ := protectedTestClient(t, true)
	req := CronAddRequest{RequestID: "r1", CronExpr: "0 8 * * 1", Prompt: "weekly"}
	add := func(q CronAddRequest) *httptest.ResponseRecorder { return protectedRequest(t, c, "/cron/add", q) }
	require.Equal(t, 200, add(req).Code)
	id := c.jobs()[0].ID
	require.NoError(t, c.engine.cronScheduler.DisableJob(id))
	require.NoError(t, c.engine.cronScheduler.UpdateJob(id, "description", "updated"))
	resp := add(req)
	require.Equal(t, 200, resp.Code)
	require.JSONEq(t, `{"id":"`+id+`","cron_expr":"0 8 * * 1","prompt":"weekly","description":"updated","enabled":false,"reused":true}`, resp.Body.String())
	require.Empty(t, c.engine.cronScheduler.entries)
	changed := req
	changed.Prompt = "other"
	require.Equal(t, 409, add(changed).Code)
	for _, bad := range []string{"  ", strings.Repeat("x", 129)} {
		changed.RequestID = bad
		require.Equal(t, 403, add(changed).Code)
	}
	c.policy.GrantID = "new-grant"
	require.Empty(t, c.jobs())
	resp = add(req)
	require.Equal(t, 200, resp.Code)
	require.NotContains(t, resp.Body.String(), id)
	require.Len(t, c.jobs(), 1)
	require.Len(t, c.engine.cronScheduler.Store().List(), 2)
	require.Len(t, c.engine.cronScheduler.entries, 1)
}

func TestCronAddFailureDoesNotLeavePhantomJob(t *testing.T) {
	store, err := NewCronStore(t.TempDir())
	require.NoError(t, err)
	sched := NewCronScheduler(store)
	t.Cleanup(sched.Stop)
	goodPath := store.path
	store.path = t.TempDir() // a directory cannot be replaced by a file
	req := CronAddRequest{Project: "one", SessionKey: "same", RequestID: "retry", CronExpr: "0 8 * * 1", Prompt: "weekly"}
	_, err = sched.addRequestedJob(req, "")
	require.Error(t, err)
	require.Empty(t, store.List())
	require.Empty(t, sched.entries)
	store.path = goodPath
	first, err := sched.addRequestedJob(req, "")
	require.NoError(t, err)
	require.False(t, first.Reused)
	req.Project = "two"
	second, err := sched.addRequestedJob(req, "")
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	require.Len(t, store.List(), 2)
}
