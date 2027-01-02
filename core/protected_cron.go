package core

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var errProtectedJob = errors.New("scheduled prompt no longer authorized in its protected session")

func protectedJobGrant(scope, chat, grant string) string {
	if scope == "" || chat == "" || grant == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(scope+"\x00"+chat+"\x00"+grant)))
}

func (c *protectedClient) grant() string {
	return protectedJobGrant(c.scope, c.chat, c.policy.GrantID)
}

// Re-check both before doing any work and under the launch lock. A delayed
// prompt must never execute as a different user, provider or daily account.
func (e *Engine) allowProtectedJob(j *CronJob, a Agent, s *Session) bool {
	if s == nil || e.cronScheduler == nil || e.relayCommandDisabled("cron", "") || j.Project != e.name || j.ProtectedGrant == "" || j.Mode != "" || j.SessionMode != "" || j.WorkDir != "" || j.Exec != "" || !validProtectedPrompt(j.Prompt) || !e.protectionRequired() {
		return false
	}
	r, err := e.protectionRequest(a, s)
	return err == nil && r.policy.Cron && j.ProtectedGrant == protectedJobGrant(r.Scope, j.SessionKey, r.policy.GrantID)
}

func validProtectedPrompt(v string) bool {
	v = strings.TrimSpace(v)
	return v != "" && !strings.HasPrefix(v, "/") && len(v) <= 16384
}

type protectedJobView struct {
	ID          string `json:"id"`
	Expr        string `json:"cron_expr"`
	Prompt      string `json:"prompt"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Reused      bool   `json:"reused,omitempty"`
}

func protectedPrompt(j *CronJob) protectedJobView {
	return protectedJobView{ID: j.ID, Expr: j.CronExpr, Prompt: j.Prompt, Description: j.Description, Enabled: j.Enabled}
}

// Only return data created via this same grant. Never serialize a CronJob,
// which also contains a session key and internal scheduler diagnostics.
func (c *protectedClient) jobs() []protectedJobView {
	store := c.engine.cronScheduler.Store()
	store.mu.Lock()
	defer store.mu.Unlock()
	grant := c.grant()
	jobs := []protectedJobView{}
	for _, j := range store.jobs {
		if j.Project == c.engine.name && j.SessionKey == c.chat && j.ProtectedGrant == grant && j.Exec == "" {
			jobs = append(jobs, protectedPrompt(j))
		}
	}
	return jobs
}

func (c *protectedClient) cron(w http.ResponseWriter, r *http.Request, target protectedTarget) bool {
	scheduler := c.engine.cronScheduler
	if scheduler == nil || c.grant() == "" {
		return false
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/cron/list":
			if r.URL.RawQuery != "" {
				return false
			}
			apiJSON(w, 200, c.jobs())
			return true
		case "/cron/info":
			for _, j := range c.jobs() {
				if j.ID == r.URL.Query().Get("id") {
					apiJSON(w, 200, j)
					return true
				}
			}
		}
		return false
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" {
		return false
	}
	if r.URL.Path == "/cron/add" {
		var q CronAddRequest
		if !decodeProtectedBody(r, 32<<10, &q) || q.Project != "" || q.SessionKey != "" || q.WorkDir != "" || q.Exec != "" || q.Silent != nil || q.SessionMode != "" || q.Mode != "" || q.TimeoutMins != nil || len(strings.Fields(q.CronExpr)) != 5 || !validProtectedPrompt(q.Prompt) {
			return false
		}
		if !c.current(target) || r.Context().Err() != nil {
			return false
		}
		q.Project, q.SessionKey = c.engine.name, c.chat
		j, err := scheduler.addRequestedJob(q, c.grant())
		if errors.Is(err, errCronRequestConflict) {
			http.Error(w, c.engine.i18n.T("protect_cron_conflict"), http.StatusConflict)
			return true
		}
		if err != nil || j.Exec != "" {
			return false
		}
		view := protectedPrompt(j.CronJob)
		view.Reused = j.Reused
		apiJSON(w, 200, view)
		return true
	}
	var q struct {
		ID, Field string
		Value     any
	}
	if !decodeProtectedBody(r, 32<<10, &q) {
		return false
	}
	if !c.current(target) {
		return false
	}
	for _, j := range c.jobs() {
		if j.ID != q.ID {
			continue
		}
		switch r.URL.Path {
		case "/cron/del":
			if !scheduler.RemoveJob(j.ID) {
				return false
			}
			apiJSON(w, 200, map[string]bool{"ok": true})
			return true
		case "/cron/edit":
			v, _ := q.Value.(string)
			switch q.Field {
			case "cron_expr":
				if len(strings.Fields(v)) != 5 {
					return false
				}
			case "prompt":
				if !validProtectedPrompt(v) {
					return false
				}
			case "description", "enabled":
			default:
				return false
			}
			if scheduler.UpdateJob(j.ID, q.Field, q.Value) != nil {
				return false
			}
			for _, updated := range c.jobs() {
				if updated.ID == j.ID {
					apiJSON(w, 200, updated)
					return true
				}
			}
		}
	}
	return false
}
