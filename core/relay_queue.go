package core

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// Form data stays in memory until confirmed. Only queued work survives a restart.
type relayFollowups struct {
	mu     sync.Mutex
	drafts map[string]steerDraft
	queue  []relayQueueItem
	loaded bool
	poll   sync.Mutex
}

type steerTarget struct {
	Task, Binding string
	Ref           relayProjectRef
}

type relayQueueItem struct {
	ID, Message, State, Child string
	RequestHash               string `json:",omitempty"`
	Owner                     relaypeer.Owner
	Conversation              string
	Target                    steerTarget
	Created                   time.Time
}

const relayQueueKey = "relay_followups_v1"

var errSteerStale = errors.New("relay: stale selection")

func (rm *RelayManager) followupConversation(owner relaypeer.Owner) string {
	rm.mu.RLock()
	e := rm.engines[owner.Project]
	rm.mu.RUnlock()
	if e == nil || e.ctx.Err() != nil || !e.isAdmin(owner.User) || e.relayCommandDisabled("relay", owner.User) || e.relayCommandDisabled("bind", owner.User) {
		return ""
	}
	_, sm := e.sessionContextForKey(owner.Session)
	if sm == nil {
		return ""
	}
	s := sm.FindByID(sm.ActiveSessionID(owner.Session))
	if s == nil {
		return ""
	}
	return bindingValueSnapshot([]string{s.ID, s.GetExplicitActivatedAt().UTC().Format(time.RFC3339Nano), e.sendWorkDirForSession(owner.Session)})
}

func (rm *RelayManager) followupTarget(owner relaypeer.Owner, t *relaytask.Task) (steerTarget, bool) {
	r := t.SourceRoute
	if r.Platform != owner.Platform || r.User != owner.User || r.Session != owner.Session || t.StopRequested || t.FollowupsStopped || t.Reassigned || time.Now().After(t.Expires) || !rm.sourceStillBound(t) || rm.taskOperationAllowed(t, "submit") != nil {
		return steerTarget{}, false
	}
	dest := steerTarget{Task: t.ID, Ref: relayProjectRef{Project: t.TargetProject, Node: t.TargetNode}}
	if t.TargetNode == rm.tasks.Node {
		rm.mu.RLock()
		link, ok := rm.live.Links[relaySourceKey(owner.Project, owner.Session)][t.TargetProject]
		rm.mu.RUnlock()
		beforeAdmission := t.State == "failed_before_exec" && t.TargetRoute.Session == ""
		if !ok || link.Disabled || operationDenied(link.DeniedOperations, "submit") || link.BindingID != t.BindingID || link.Preset != t.Preset || !beforeAdmission && (link.Target.SessionKey != t.TargetRoute.Session || link.Target.UserID != t.TargetRoute.User) || link.Source != (relayInbox{SessionKey: owner.Session, Platform: owner.Platform, UserID: owner.User}) {
			return steerTarget{}, false
		}
		dest.Binding = bindingValueSnapshot(link)
	} else {
		_, b, ok := rm.findRemoteBinding(owner.Project, owner.Session, t.TargetProject+"@"+t.TargetNode)
		if !ok || b.Disabled || operationDenied(b.DeniedOperations, "submit") || b.BindingID != t.BindingID || b.Preset != t.Preset || b.Inbox != t.InboxGeneration || b.Node != t.TargetNode {
			return steerTarget{}, false
		}
		dest.Binding = bindingValueSnapshot(b)
	}
	return dest, true
}

func (rm *RelayManager) checkFollowup(owner relaypeer.Owner, conversation string, dest steerTarget) (*relaytask.Task, error) {
	if conversation == "" || rm.followupConversation(owner) != conversation {
		return nil, errSteerStale
	}
	t, err := rm.QueryTask(owner.Project, owner.Session, dest.Task)
	if err != nil {
		return nil, err
	}
	current, ok := rm.followupTarget(owner, t)
	if !ok || current != dest {
		return nil, errSteerStale
	}
	return t, nil
}

func (rm *RelayManager) loadQueueLocked() error {
	q := &rm.followups
	if q.loaded {
		return nil
	}
	var items []relayQueueItem
	if err := rm.tasks.Meta(relayQueueKey, &items); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	q.queue = items
	q.loaded = true
	return nil
}

func (rm *RelayManager) queueSnapshot() ([]relayQueueItem, error) {
	q := &rm.followups
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := rm.loadQueueLocked(); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(q.queue), func(v relayQueueItem) bool { return v.State == "removed" }), nil
}

func (rm *RelayManager) changeQueue(change func([]relayQueueItem) ([]relayQueueItem, error)) error {
	q := &rm.followups
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := rm.loadQueueLocked(); err != nil {
		return err
	}
	next, err := change(slices.Clone(q.queue))
	if err != nil {
		return err
	}
	if err := rm.tasks.SetMeta(relayQueueKey, next); err != nil {
		return err
	}
	q.queue = next
	return nil
}

func (rm *RelayManager) enqueueFollowup(owner relaypeer.Owner, conversation string, dest steerTarget, message string) error {
	item := relayQueueItem{ID: relaytask.NewID(), Target: dest, Owner: owner, Conversation: conversation, Message: message, State: "queued", Created: time.Now()}
	_, err := rm.insertFollowup(item)
	return err
}

// Deduplicate retries in the same durable mutation that grants a queue slot.
func (rm *RelayManager) insertFollowup(item relayQueueItem) (relayQueueItem, error) {
	err := rm.changeQueue(func(items []relayQueueItem) ([]relayQueueItem, error) {
		for _, v := range items {
			if v.ID == item.ID {
				if v.State == "removed" || item.RequestHash == "" || item.RequestHash != v.RequestHash || v.Owner != item.Owner || v.Target != item.Target || v.Conversation != item.Conversation {
					return nil, errSteerStale
				}
				item = v
				return items, nil
			}
		}
		items = slices.DeleteFunc(items, func(v relayQueueItem) bool {
			return time.Since(v.Created) > 7*24*time.Hour && (v.State == "finished" || v.State == "blocked" || v.State == "removed")
		})
		if len(items) >= 512 {
			return nil, errors.New("relay: queue full")
		}
		return append(items, item), nil
	})
	return item, err
}

func (rm *RelayManager) manageFollowup(owner relaypeer.Owner, id, op string) error {
	return rm.changeQueue(func(items []relayQueueItem) ([]relayQueueItem, error) {
		for i, v := range items {
			if v.ID != id || v.Owner != owner {
				continue
			}
			switch {
			case op == "pause" && v.State == "queued":
				items[i].State = "paused"
			case op == "resume" && v.State == "paused":
				items[i].State = "queued"
			case op == "remove" && (v.State == "queued" || v.State == "paused" || v.State == "blocked" || v.State == "finished" || v.State == "uncertain"):
				if v.RequestHash != "" {
					// A delayed CLI retry must not resurrect explicitly removed work.
					items[i] = relayQueueItem{ID: v.ID, State: "removed", Created: v.Created}
					return items, nil
				}
				return slices.Delete(items, i, i+1), nil
			case op == "first" && (v.State == "queued" || v.State == "paused"):
				for j := 0; j < i; j++ {
					if items[j].Owner == owner && (items[j].State == "queued" || items[j].State == "paused") {
						copy(items[j+1:i+1], items[j:i])
						items[j] = v
						break
					}
				}
			default:
				return nil, errSteerStale
			}
			return items, nil
		}
		return nil, errSteerStale
	})
}

func (rm *RelayManager) advanceFollowup(item relayQueueItem, state, child string) error {
	return rm.changeQueue(func(items []relayQueueItem) ([]relayQueueItem, error) {
		for i, v := range items {
			if v.ID != item.ID || v.State != item.State {
				continue
			}
			if state == "sending" {
				for _, other := range items[:i] {
					if other.Target.Ref == v.Target.Ref && other.State == "queued" {
						return nil, errSteerStale
					}
				}
			}
			items[i].State, items[i].Child = state, child
			if state != "sending" {
				items[i].Message = ""
			}
			return items, nil
		}
		return nil, errSteerStale
	})
}

// Claim before submission. A crash between a claim and the receipt is reconciled
// using the durable compose ID, never by submitting a second task.
func (rm *RelayManager) pollFollowups() {
	if !rm.followups.poll.TryLock() {
		return
	}
	defer rm.followups.poll.Unlock()
	items, err := rm.queueSnapshot()
	if err != nil {
		slog.Warn("relay: queue unavailable", "error", err)
		return
	}
	if len(items) == 0 {
		return
	}
	busy := map[relayProjectRef]bool{}
	for _, item := range items {
		if item.State != "sending" && item.State != "submitted" && item.State != "uncertain" {
			continue
		}
		busy[item.Target.Ref] = true
		state, child := rm.reconcileFollowup(item)
		if state != item.State || child != item.Child {
			rm.recordFollowup(item, state, child)
		}
	}
	for _, item := range items {
		if rm.taskCtx.Err() != nil || !rm.LiveEnabled() {
			return
		}
		if item.State != "queued" || busy[item.Target.Ref] {
			continue
		}
		busy[item.Target.Ref] = true
		rm.startFollowup(item)
	}
}

func (rm *RelayManager) reconcileFollowup(item relayQueueItem) (string, string) {
	if item.State == "uncertain" {
		return item.State, item.Child
	}
	if item.Child == "" {
		list, err := rm.tasks.List()
		if err != nil {
			return item.State, ""
		}
		for _, t := range list {
			if t.SourceNode == rm.tasks.Node && t.SourceRoute.ComposeID == item.ID && t.SourceRoute.ParentID == item.Target.Task {
				item.Child = t.ID
				break
			}
		}
		if item.Child == "" {
			return "uncertain", ""
		}
	}
	t, err := rm.tasks.Get(item.Child)
	if err != nil {
		return "uncertain", item.Child
	}
	if !t.Terminal() {
		return "submitted", t.ID
	}
	if t.State == "completed" && !t.StopRequested {
		return "finished", t.ID
	}
	if t.State == "unknown" {
		return "uncertain", t.ID
	}
	return "blocked", t.ID
}

func (rm *RelayManager) recordFollowup(item relayQueueItem, state, child string) {
	if err := rm.advanceFollowup(item, state, child); err != nil && !errors.Is(err, errSteerStale) {
		slog.Warn("relay: cannot save queue receipt", "error", err)
	}
}

func (rm *RelayManager) claimFollowup(item *relayQueueItem) error {
	if err := rm.advanceFollowup(*item, "sending", ""); err != nil {
		if !errors.Is(err, errSteerStale) {
			slog.Warn("relay: cannot persist queue claim", "error", err)
		}
		return err
	}
	item.State = "sending"
	return nil
}

func (rm *RelayManager) sendRemoteFollowup(ctx context.Context, req RelayRequest, item *relayQueueItem) *RelayResponse {
	ready := false
	response, err := rm.sendRemote(ctx, req, func() error {
		ready = true
		// A pause, stop or revocation can race the remote readiness checks.
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := rm.checkFollowup(item.Owner, item.Conversation, item.Target); err != nil {
			return err
		}
		return rm.claimFollowup(item)
	})
	// Only a definitive rejection before the claim blocks the queue item.
	// A failed claim leaves the persisted state (including any edits) intact.
	if !ready && !remotePreflightPending(err) {
		rm.recordFollowup(*item, "blocked", "")
	}
	return response
}

func (rm *RelayManager) startFollowup(item relayQueueItem) {
	rm.mu.RLock()
	source := rm.engines[item.Owner.Project]
	target := rm.engines[item.Target.Ref.Project]
	rm.mu.RUnlock()
	local := item.Target.Ref.Node == rm.tasks.Node
	if source == nil || local && target == nil {
		return
	}
	if !local {
		if err := rm.ensurePeers(); err != nil {
			return
		}
	}
	t, err := rm.ownedTask(item.Owner.Project, item.Owner.Session, item.Target.Task)
	if err == nil && !t.Terminal() && !t.StopRequested && time.Now().Before(t.Expires) {
		return
	}
	if err != nil || t.State != "completed" || t.StopRequested || t.FollowupsStopped || rm.authorizeManagementRoute(item.Owner) != nil {
		rm.recordFollowup(item, "blocked", "")
		return
	}
	if _, err := rm.checkFollowup(item.Owner, item.Conversation, item.Target); err != nil {
		rm.recordFollowup(item, "blocked", "")
		return
	}
	if local {
		a := target.relayActivity
		if a == nil {
			return
		}
		a.mu.Lock()
		busy := a.reserved || a.active > 0
		a.mu.Unlock()
		if busy {
			return
		}
	} else if !rm.peers.Online(t.TargetNode) {
		return
	}
	ctx, cancel := context.WithTimeout(rm.taskCtx, 15*time.Second)
	defer cancel()
	req := RelayRequest{From: item.Owner.Project, SessionKey: item.Owner.Session, To: t.TargetProject, Message: item.Message, Async: true, composeID: item.ID, parentTask: t.ID, expectedBinding: item.Target.Binding, queueWake: item.RequestHash != ""}
	var response *RelayResponse
	if local {
		if err := rm.claimFollowup(&item); err != nil {
			return
		}
		response, err = rm.sendLive(ctx, req)
	} else {
		req.To += "@" + t.TargetNode
		response = rm.sendRemoteFollowup(ctx, req, &item)
		if item.State != "sending" {
			return
		}
	}
	if response != nil {
		item.Child = response.TaskID
	}
	state, child := rm.reconcileFollowup(item)
	if err != nil && local && child == "" {
		state = "blocked"
	}
	rm.recordFollowup(item, state, child)
}
