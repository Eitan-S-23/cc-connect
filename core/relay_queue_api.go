package core

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

var queueRequestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Do not expose owner, session, message or binding metadata on the CLI.
type queueReceipt struct {
	ID    string `json:"id"`
	Task  string `json:"task_id"`
	State string `json:"state"`
	Child string `json:"child_id,omitempty"`
}

func (q relayQueueItem) receipt() queueReceipt {
	return queueReceipt{ID: q.ID, Task: q.Target.Task, State: q.State, Child: q.Child}
}

// The local CLI supplies no administrator identity or binding. Derive both
// from the source task and verify its pinned active conversation before use.
func (rm *RelayManager) queueTarget(from, session, id string) (relayQueueItem, *relaytask.Task, error) {
	t, err := rm.QueryTask(from, session, id)
	if err != nil {
		return relayQueueItem{}, nil, errSteerStale
	}
	r := t.SourceRoute
	owner := relaypeer.Owner{Project: from, Session: session, Platform: r.Platform, User: r.User}
	if t.SourceNode != rm.tasks.Node || r.Conversation == "" || rm.authorizeManagementRoute(owner) != nil {
		return relayQueueItem{}, nil, errSteerStale
	}
	rm.mu.RLock()
	e := rm.engines[from]
	rm.mu.RUnlock()
	if e == nil {
		return relayQueueItem{}, nil, errSteerStale
	}
	a, sm := e.sessionContextForKey(session)
	if sm == nil {
		return relayQueueItem{}, nil, errSteerStale
	}
	s := sm.FindByID(r.Conversation)
	if s == nil || sm.ActiveSessionID(session) != r.Conversation || s.GetExplicitActivatedAt().UnixNano() != r.Activation || r.Thread != "" && s.GetAgentSessionID() != r.Thread {
		return relayQueueItem{}, nil, errSteerStale
	}
	if w, ok := a.(interface{ GetWorkDir() string }); ok && w.GetWorkDir() != r.WorkDir {
		return relayQueueItem{}, nil, errSteerStale
	}
	conversation := rm.followupConversation(owner)
	dest, ok := rm.followupTarget(owner, t)
	if !ok || conversation == "" {
		return relayQueueItem{}, nil, errSteerStale
	}
	return relayQueueItem{Owner: owner, Conversation: conversation, Target: dest}, t, nil
}

func (rm *RelayManager) queueCommand(operation, from, session, id, request, text string) (any, error) {
	if from == "" || session == "" || !rm.LiveEnabled() {
		return nil, errSteerStale
	}
	if err := rm.ensureTasks(); err != nil {
		return nil, err
	}
	op := strings.TrimPrefix(operation, "queue-")
	if op == "add" {
		text = strings.TrimSpace(text)
		if !queueRequestID.MatchString(request) || text == "" || len(text) > 4096 || utf8.RuneCountInString(text) > 1000 {
			return nil, errors.New("relay: invalid queue request ID or message")
		}
		item, t, err := rm.queueTarget(from, session, id)
		if err != nil {
			return nil, err
		}
		item.ID = bindingValueSnapshot([]string{"queue-v1", from, session, id, request})[:48]
		item.RequestHash = bindingValueSnapshot(text)
		if t.State != "running" {
			return nil, errors.New("relay: task not running; inspect queue list before retrying")
		}
		item.Created, item.State, item.Message = time.Now(), "queued", text
		saved, err := rm.insertFollowup(item)
		return saved.receipt(), err
	}
	if request != "" || text != "" || (op == "list") != (id == "") {
		return nil, errSteerStale
	}
	items, err := rm.queueSnapshot()
	if err != nil {
		return nil, err
	}
	receipts := []queueReceipt{}
	for _, v := range items {
		if v.Owner.Project != from || v.Owner.Session != session || id != "" && v.ID != id {
			continue
		}
		current, _, err := rm.queueTarget(from, session, v.Target.Task)
		if err != nil || current.Owner != v.Owner || current.Conversation != v.Conversation || current.Target != v.Target {
			continue
		}
		if op == "list" {
			receipts = append(receipts, v.receipt())
			continue
		}
		if err := rm.manageFollowup(v.Owner, id, op); err != nil {
			return nil, err
		}
		return map[string]string{"id": id, "applied": op}, nil
	}
	if op != "list" {
		return nil, errSteerStale
	}
	return receipts, nil
}
