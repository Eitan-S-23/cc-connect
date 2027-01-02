package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const cronRetryWindow = 5 * time.Minute

var errCronRequestConflict = errors.New("request_id already used for a different scheduled task")

func cronCreationErrorStatus(err error) int {
	if errors.Is(err, errCronRequestConflict) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// Keep only digests of the original request. Subsequent edits, a disabled job,
// or a scheduler restart must not turn a retry into a second schedule.
type cronCreation struct {
	Key     string `json:"key,omitempty"`
	Payload string `json:"payload"`
}

func cronDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type cronAddResult struct {
	*CronJob
	Reused bool `json:"reused,omitempty"`
}

// All three callers supply resolved project and chat names. Only the
// protected handler may set a grant, and never from the request body.
func (cs *CronScheduler) addRequestedJob(q CronAddRequest, grant string) (*cronAddResult, error) {
	if len(q.RequestID) > 128 || (q.RequestID != "" && strings.TrimSpace(q.RequestID) == "") {
		return nil, errors.New("request_id must be nonblank and at most 128 bytes")
	}
	var create cronCreation
	if q.RequestID != "" {
		key, err := json.Marshal([4]string{q.Project, q.SessionKey, grant, q.RequestID})
		if err != nil {
			return nil, err
		}
		create.Key = cronDigest(key)
		q.RequestID = ""
	}
	q.SessionMode = NormalizeCronSessionMode(q.SessionMode)
	payload, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	create.Payload = cronDigest(payload)
	id := GenerateCronID()
	job, err := cs.addJob(&CronJob{
		ID: id, Project: q.Project, SessionKey: q.SessionKey, ProtectedGrant: grant,
		CronExpr: q.CronExpr, Prompt: q.Prompt, Exec: q.Exec, WorkDir: q.WorkDir,
		Description: q.Description, Enabled: true, Silent: q.Silent,
		SessionMode: q.SessionMode, Mode: q.Mode, TimeoutMins: q.TimeoutMins, CreatedAt: time.Now(),
	}, &create)
	if err != nil {
		return nil, err
	}
	// The store returned a snapshot. Keep retry metadata local.
	job.Creation = nil
	return &cronAddResult{CronJob: job, Reused: job.ID != id}, nil
}

// Called under the store lock, immediately before appending. A job moved to
// a different chat or grant cannot be returned through the original request.
func (s *CronStore) findCreationLocked(job *CronJob, create *cronCreation) (*CronJob, error) {
	for _, j := range s.jobs {
		if j.Creation == nil || j.Project != job.Project || j.SessionKey != job.SessionKey ||
			j.ProtectedGrant != job.ProtectedGrant || j.Creation.Key != create.Key {
			continue
		}
		if create.Key == "" {
			if j.Creation.Payload != create.Payload || job.CreatedAt.Sub(j.CreatedAt) >= cronRetryWindow {
				continue
			}
		} else if j.Creation.Payload != create.Payload {
			return nil, errCronRequestConflict
		}
		snapshot := *j
		return &snapshot, nil
	}
	return nil, nil
}
