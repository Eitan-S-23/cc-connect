package core

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func relayResultText(t *relaytask.Task) string {
	if t.Error != "" {
		return t.State + ": " + t.Error + "\n" + t.Text
	}
	if t.Question != "" && !t.Terminal() {
		return fmt.Sprintf("cc-connect relay answer %s %s <answer>\nQuestion: %s", t.ID, t.QuestionID, t.Question)
	}
	return t.Text
}

// Only worker CLI dispatches from a known source conversation can initiate a
// continuation. The local anchor is never part of the public wire request.
func (rm *RelayManager) pinRelaySource(r *relaytask.Route, req RelayRequest) {
	if req.composeID != "" {
		return
	}
	rm.mu.RLock()
	e := rm.engines[req.From]
	rm.mu.RUnlock()
	if e == nil {
		return
	}
	a, sm := e.sessionContextForKey(r.Session)
	s := sm.FindByID(sm.ActiveSessionID(r.Session))
	if s == nil || !s.Busy() && !req.Async {
		return
	}
	r.Project = req.From
	r.Conversation = s.ID
	r.Activation = s.GetExplicitActivatedAt().UnixNano()
	r.Thread = s.GetAgentSessionID()
	if w, ok := a.(interface{ GetWorkDir() string }); ok {
		r.WorkDir = w.GetWorkDir()
	}
	key := e.interactiveKeyForSessionKey(r.Session)
	e.interactiveMu.Lock()
	st := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if st != nil {
		st.mu.Lock()
		if st.busySession == s && s.Busy() {
			r.Depth = st.relayDepth
			if st.activeRelayTurn != nil {
				r.ParentID = st.activeRelayTurn.id
			}
		}
		st.mu.Unlock()
	}
}

func (rm *RelayManager) armRelay(id string) error {
	err := rm.tasks.Update(id, func(t *relaytask.Task) error {
		if t.SourceRoute.Conversation != "" && !t.StopRequested && !t.ToolReturned {
			t.ResumePending = true
		}
		return nil
	})
	if err == nil {
		rm.wakeTasks()
	}
	return err
}

func (rm *RelayManager) detachRelay(id string) (*RelayResponse, error) {
	if err := rm.armRelay(id); err != nil {
		return nil, err
	}
	t, err := rm.tasks.Get(id)
	if err != nil {
		return nil, err
	}
	resp := rm.taskResponse(t)
	resp.Response = "Dispatched. Do not resubmit. Query this task ID for progress."
	if t.SourceRoute.Conversation == "" {
		resp.Response += " No active conversation for automatic continuation."
	}
	return resp, nil
}

func (e *Engine) cancelRelayFollowups(key string) {
	rm := e.relayManager
	if rm == nil {
		return
	}
	rm.tasksMu.Lock()
	store := rm.tasks
	rm.tasksMu.Unlock()
	if store == nil {
		return
	}
	tasks, err := store.List()
	if err != nil {
		slog.Warn("relay: cannot list pending continuations")
		return
	}
	for _, t := range tasks {
		if t.SourceNode != store.Node || t.SourceRoute.Project != e.name || t.SourceRoute.Session != key || t.SourceRoute.Conversation == "" || t.StopRequested || t.ToolReturned || t.ModelRead || t.Continuation == "accepted" {
			continue
		}
		if err := store.Update(t.ID, func(s *relaytask.Task) error { s.StopRequested = true; s.ResumePending = false; return nil }); err != nil {
			slog.Warn("relay: cannot suppress continuation", "task", t.ID)
		}
	}
}

func needsRelayWake(t *relaytask.Task) bool {
	if !t.ResumePending || t.SourceRoute.Conversation == "" || t.SourceRoute.Depth >= 6 || t.StopRequested || t.ToolReturned || t.ModelRead || t.Reassigned || t.Continuation != "" || time.Now().After(t.Expires) {
		return false
	}
	if !t.Terminal() {
		return t.Question != "" && t.QuestionID != "" && t.QuestionNotified != t.QuestionID
	}
	return t.State != "cancelled" && t.State != "unknown" && t.State != "fenced" && (!t.Silent || t.Error != "")
}

func (rm *RelayManager) sourceStillBound(t *relaytask.Task) bool {
	r := t.SourceRoute
	if r.Project == "" {
		r.Project = t.SourceProject
	}
	if !rm.LiveEnabled() || t.SourceNode != rm.tasks.Node || rm.taskOperationAllowed(t, "query") != nil {
		return false
	}
	key := relaySourceKey(r.Project, r.Session)
	src := relayInbox{Platform: r.Platform, SessionKey: r.Session, UserID: r.User}
	if rm.sourceAuthorized(r.Project, src) != nil {
		return false
	}
	if t.TargetNode == rm.tasks.Node {
		rm.mu.RLock()
		defer rm.mu.RUnlock()
		link, ok := rm.live.Links[key][t.TargetProject]
		if !ok || link.Disabled || link.Source != src || link.BindingID != t.BindingID || link.Preset != t.Preset || rm.live.Inboxes[t.TargetProject] != link.Target {
			return false
		}
		if t.State == "failed_before_exec" && t.TargetRoute.Session == "" {
			return true
		}
		return link.Target.SessionKey == t.TargetRoute.Session && link.Target.UserID == t.TargetRoute.User && link.Target.Platform == t.TargetRoute.Platform
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	if rm.peers == nil {
		return false
	}
	for _, b := range rm.remote.Bindings[key] {
		if b.Node == t.TargetNode && b.Project == t.TargetProject && b.BindingID == t.BindingID && b.Source == src && b.Inbox == t.InboxGeneration && !b.Disabled {
			peer, ok := rm.peers.Peer(b.Node)
			return ok && !peer.Paused && (b.PeerGeneration == "" || peer.Generation == b.PeerGeneration)
		}
	}
	return false
}

func (rm *RelayManager) resumeRelaySources(tasks []relaytask.Task) {
	groups := map[relaytask.Route][]relaytask.Task{}
	for _, t := range tasks {
		if !needsRelayWake(&t) || t.Terminal() && time.Since(t.Updated) < 250*time.Millisecond || t.SourceNode != rm.tasks.Node {
			continue
		}
		if len(groups[t.SourceRoute]) < 8 {
			groups[t.SourceRoute] = append(groups[t.SourceRoute], t)
		}
	}
	for r, group := range groups {
		rm.mu.RLock()
		e := rm.engines[r.Project]
		rm.mu.RUnlock()
		if e != nil && e.ctx.Err() == nil {
			e.resumeRelayBatch(r, group)
		}
	}
}

func (e *Engine) resumeRelayBatch(r relaytask.Route, group []relaytask.Task) {
	rm := e.relayManager
	if rm == nil || !e.isAdmin(r.User) || e.relayCommandDisabled("relay", r.User) {
		return
	}
	p := e.platformForName(r.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return
	}
	e.platformLifecycleMu.Lock()
	ready := e.platformReady[p] && !e.stopping
	e.platformLifecycleMu.Unlock()
	if !ready {
		return
	}
	ctx, err := rc.ReconstructReplyCtx(r.Session)
	if err != nil {
		return
	}
	agent, sm := e.sessionContextForKey(r.Session)
	s := sm.FindByID(r.Conversation)
	current := func() bool {
		if s == nil || sm.ActiveSessionID(r.Session) != r.Conversation || s.GetExplicitActivatedAt().UnixNano() != r.Activation || r.Thread != "" && s.GetAgentSessionID() != r.Thread {
			return false
		}
		if w, ok := agent.(interface{ GetWorkDir() string }); ok && w.GetWorkDir() != r.WorkDir {
			return false
		}
		return true
	}
	if !current() || s.Busy() {
		return
	}
	key := e.interactiveKeyForSessionKey(r.Session)
	e.interactiveMu.Lock()
	st := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if st != nil {
		st.mu.Lock()
		busy := st.pending != nil || st.pendingUserInput != nil || st.compacting || len(st.pendingMessages) > 0
		st.mu.Unlock()
		if busy {
			return
		}
	}
	gen, ok := s.TryLock()
	if !ok {
		return
	}
	var claimed []relaytask.Task
	var prompts []string
	for _, t := range group {
		if !rm.sourceStillBound(&t) || !current() {
			continue
		}
		err := rm.tasks.Update(t.ID, func(fresh *relaytask.Task) error {
			if !needsRelayWake(fresh) || fresh.State != t.State || fresh.QuestionID != t.QuestionID || fresh.SourceRoute != r {
				return errors.New("relay: continuation already claimed")
			}
			if fresh.Terminal() {
				fresh.Continuation = "requested"
			} else {
				fresh.QuestionNotified = t.QuestionID
			}
			return nil
		})
		if err != nil {
			continue
		}
		claimed = append(claimed, t)
		body := truncateRelay(relayResultText(&t), 12000/len(group))
		if !t.Terminal() {
			prompts = append(prompts, e.i18n.Tf("relay_question_prompt", body))
		} else {
			prompts = append(prompts, e.i18n.Tf("relay_continue_prompt", t.ID, body))
		}
	}
	if len(claimed) == 0 {
		s.UnlockWithoutUpdate(gen)
		return
	}
	msg := &Message{Platform: r.Platform, SessionKey: r.Session, UserID: r.User, ReplyCtx: ctx, Content: strings.Join(prompts, "\n\n"), relayDepth: r.Depth + 1}
	msg.relayFollowup = func() bool {
		if !current() || !s.ownsTurn(gen) {
			return false
		}
		for _, t := range claimed {
			if !rm.sourceStillBound(&t) {
				return false
			}
			if err := rm.tasks.Update(t.ID, func(v *relaytask.Task) error {
				if v.StopRequested || v.ModelRead || v.State != t.State || v.QuestionID != t.QuestionID {
					return errors.New("relay: follow-up no longer valid")
				}
				if t.Terminal() {
					v.Continuation = "accepted"
					v.ResumePending = false
				}
				return nil
			}); err != nil {
				return false
			}
		}
		return true
	}
	e.ensureInteractiveStateForQueueing(key, p, ctx)
	go e.processInteractiveMessageWith(p, msg, s, agent, sm, key, r.WorkDir, r.Session, gen)
}
