package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayInbox struct {
	Platform   string `json:"platform"`
	SessionKey string `json:"session_key"`
	UserID     string `json:"user_id"`
}

type relayLiveLink struct {
	DeniedOperations string     `json:"denied_operations,omitempty"`
	Disabled         bool       `json:"disabled,omitempty"`
	ChangeID         string     `json:"change_id,omitempty"`
	BindingID        string     `json:"binding_id,omitempty"`
	Source           relayInbox `json:"source"`
	Target           relayInbox `json:"target"`
	Preset           string     `json:"execution_preset,omitempty"`
}

type relayLiveState struct {
	InboxGenerations map[string]string                   `json:"inbox_generations,omitempty"`
	Enabled          *bool                               `json:"enabled,omitempty"`
	Inboxes          map[string]relayInbox               `json:"inboxes"`
	Links            map[string]map[string]relayLiveLink `json:"links"`
}

func relaySourceKey(project, sessionKey string) string { return project + "\n" + sessionKey }

func (rm *RelayManager) loadLive() {
	rm.live = relayLiveState{Inboxes: make(map[string]relayInbox), Links: make(map[string]map[string]relayLiveLink)}
	if rm.livePath == "" {
		return
	}
	data, err := os.ReadFile(rm.livePath)
	if os.IsNotExist(err) {
		return
	}
	if err == nil {
		err = json.Unmarshal(data, &rm.live)
	}
	if err != nil {
		rm.liveError = err
		slog.Error("relay: cannot load live settings; refusing changes", "error", err)
	}
}

func (rm *RelayManager) SetLiveDefault(enabled bool) {
	rm.mu.Lock()
	rm.liveDefault = enabled
	rm.mu.Unlock()
}

func (rm *RelayManager) LiveEnabled() bool {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.liveEnabledLocked()
}

func (rm *RelayManager) liveEnabledLocked() bool {
	if rm.liveError != nil {
		return false
	}
	if rm.live.Enabled != nil {
		return *rm.live.Enabled
	}
	return rm.liveDefault
}

// Copy, persist, then publish: a failed write cannot change the runtime switch
// or leave a half-updated private route. The legacy binding file is untouched.
func (rm *RelayManager) updateLive(change func(*relayLiveState) error) error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.liveError != nil {
		return rm.liveError
	}
	data, err := json.Marshal(rm.live)
	if err != nil {
		return err
	}
	var next relayLiveState
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	if next.Inboxes == nil {
		next.Inboxes = make(map[string]relayInbox)
	}
	if next.Links == nil {
		next.Links = make(map[string]map[string]relayLiveLink)
	}
	if err := change(&next); err != nil {
		return err
	}
	if rm.livePath != "" {
		data, err = json.MarshalIndent(next, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(rm.livePath), 0o700); err != nil {
			return err
		}
		if err := AtomicWriteFile(rm.livePath, data, 0o600); err != nil {
			return err
		}
	}
	rm.live = next
	// A removed and re-created link must not revive an old invitation.
	for code, offer := range rm.handoffs {
		if !rm.liveEnabledLocked() || !offer.linkedLocked(rm) {
			delete(rm.handoffs, code)
		}
	}
	return nil
}

func (rm *RelayManager) SetLiveEnabled(enabled bool) error {
	rm.admitMu.Lock()
	defer rm.admitMu.Unlock()
	return rm.updateLive(func(s *relayLiveState) error { s.Enabled = &enabled; return nil })
}

func (rm *RelayManager) registerInbox(project string, inbox relayInbox) error {
	return rm.registerInboxExpected(project, inbox, false)
}

func (rm *RelayManager) registerInboxExpected(project string, inbox relayInbox, onlyMissing bool) error {
	rm.admitMu.Lock()
	defer rm.admitMu.Unlock()
	return rm.updateLive(func(s *relayLiveState) error {
		if old, ok := s.Inboxes[project]; ok && old != inbox {
			if onlyMissing {
				return fmt.Errorf("relay: receiving chat already changed; reopen collaboration")
			}
			// Moving B's inbox requires A to bind again; never silently redirect
			// already authorized work into a different person's conversation.
			for _, links := range s.Links {
				delete(links, project)
			}
		}
		if s.InboxGenerations == nil {
			s.InboxGenerations = map[string]string{}
		}
		if s.Inboxes[project] != inbox || s.InboxGenerations[project] == "" {
			s.InboxGenerations[project] = relaytask.NewID()
		}
		s.Inboxes[project] = inbox
		return nil
	})
}

func (rm *RelayManager) bindLive(project string, source relayInbox, target string) error {
	return rm.updateLive(func(s *relayLiveState) error {
		inbox, ok := s.Inboxes[target]
		if !ok {
			return fmt.Errorf("target inbox missing")
		}
		key := relaySourceKey(project, source.SessionKey)
		if s.Links[key] == nil {
			s.Links[key] = make(map[string]relayLiveLink)
		}
		s.Links[key][target] = relayLiveLink{Source: source, Target: inbox}
		return nil
	})
}

func (rm *RelayManager) liveTargets(project, sessionKey string) []string {
	rm.mu.RLock()
	var names []string
	for name, binding := range rm.live.Links[relaySourceKey(project, sessionKey)] {
		if !binding.Disabled {
			names = append(names, name)
		}
	}
	rm.mu.RUnlock()
	rm.peersMu.Lock()
	var remote []remoteBinding
	for _, binding := range rm.remote.Bindings[relaySourceKey(project, sessionKey)] {
		remote = append(remote, binding)
	}
	rm.peersMu.Unlock()
	for _, binding := range remote {
		if !binding.Disabled {
			names = append(names, binding.Project+"@"+rm.peerDisplayName(binding.Node))
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}

func (rm *RelayManager) sendLive(ctx context.Context, req RelayRequest) (*RelayResponse, error) {
	rm.mu.RLock()
	source, target := rm.engines[req.From], rm.engines[req.To]
	link, bound := rm.live.Links[relaySourceKey(req.From, req.SessionKey)][req.To]
	inbox, registered := rm.live.Inboxes[req.To]
	rm.mu.RUnlock()
	if source == nil {
		return nil, fmt.Errorf("relay: source project is unavailable")
	}
	if req.expectedBinding != "" && (bindingValueSnapshot(link) != req.expectedBinding || !rm.LiveEnabled()) {
		return nil, fmt.Errorf("relay: stale selection")
	}
	if !bound || link.Disabled || operationDenied(link.DeniedOperations, "submit") || !registered || inbox != link.Target || req.From == req.To {
		return nil, fmt.Errorf("%s", source.i18n.Tf(MsgRelayLiveNotBound, strings.Join(rm.liveTargets(req.From, req.SessionKey), ", ")))
	}
	if target == nil || target.ctx.Err() != nil {
		return nil, fmt.Errorf("%s", source.i18n.T(MsgRelayNotAvailable))
	}
	if link.Source.UserID == "" || link.Target.UserID == "" ||
		!source.isAdmin(link.Source.UserID) || !target.isAdmin(link.Target.UserID) ||
		source.relayCommandDisabled("bind", link.Source.UserID) || target.relayCommandDisabled("bind", link.Target.UserID) {
		return nil, fmt.Errorf("%s", source.i18n.Tf(MsgAdminRequired, "/bind"))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := rm.ensureTasks(); err != nil {
		return nil, err
	}
	route := taskRoute(link.Source)
	route.Project = req.From
	route.ComposeID = req.composeID
	route.ParentID = req.parentTask
	rm.pinRelaySource(&route, req)
	ceiling, err := rm.delegationLimit(req, &route, link.Preset)
	if err != nil {
		return nil, err
	}
	task, err := rm.tasks.Allocate(relaytask.Request{TargetNode: rm.tasks.Node, TargetProject: req.To, SourceProject: req.From, Generation: rm.tasks.Generation, Message: req.Message, Workspace: req.Workspace, Preset: link.Preset, BindingID: link.BindingID, Ceiling: ceiling}, route, 0)
	if err != nil {
		return nil, err
	}
	turn := &relayTurn{id: task.ID, request: task.Request, rm: rm, done: make(chan relayOutcome, 1), engine: target, question: make(chan struct{}, 1)}
	turn.authorize = func() error {
		rm.mu.RLock()
		defer rm.mu.RUnlock()
		current, ok := rm.live.Links[relaySourceKey(req.From, req.SessionKey)][req.To]
		if !ok || !sameLiveExecutionLink(current, link) || !target.isAdmin(link.Target.UserID) || !source.isAdmin(link.Source.UserID) || target.relayCommandDisabled("bind", link.Target.UserID) || source.relayCommandDisabled("bind", link.Source.UserID) {
			return fmt.Errorf("relay: execution authorization changed")
		}
		return nil
	}
	rm.tasksMu.Lock()
	rm.turns[task.ID] = turn
	rm.tasksMu.Unlock()
	result, err := target.startLiveRelay(req.From, req.Message, link.Target, turn)
	if err != nil {
		_ = turn.finish("", err, false)
		return nil, err
	}
	if req.Async {
		return rm.detachRelay(task.ID)
	}
	waitCtx, cancel := rm.relayContext(ctx)
	defer cancel()
	select {
	case outcome := <-result:
		if saved, err := rm.tasks.Get(task.ID); err == nil && saved.State == relayWaitingChildren {
			return rm.detachRelay(task.ID)
		}
		_ = rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.ToolReturned = true; t.SourceReceived = true; return nil })
		saved, err := rm.tasks.Get(task.ID)
		if err != nil {
			return nil, err
		}
		response := rm.taskResponse(saved)
		return response, outcome.err
	case <-turn.question:
		return rm.detachRelay(task.ID)
	case <-waitCtx.Done():
		if err := rm.armRelay(task.ID); err != nil {
			return nil, err
		}
		saved, err := rm.tasks.Get(task.ID)
		if err != nil {
			return nil, err
		}
		response := rm.taskResponse(saved)
		response.Response = source.i18n.Tf(MsgRelayLiveWaiting, req.To) + "\n" + source.i18n.Tf(MsgRelayTaskQuery, task.ID)
		return response, nil
	}
}

type relayOutcome struct {
	text string
	err  error
}

func (e *Engine) startLiveRelay(from, prompt string, inbox relayInbox, turn *relayTurn) (<-chan relayOutcome, error) {
	if !e.relayActivity.reserve() {
		return nil, fmt.Errorf("%s", e.i18n.T(MsgRelayLiveBusy))
	}
	reservationOwned := true
	defer func() {
		if reservationOwned {
			e.relayActivity.release()
		}
	}()
	e.closingMu.Lock()
	unsafe := len(e.closingSessions) != 0 || len(e.unsafeResume) != 0
	e.closingMu.Unlock()
	if unsafe {
		return nil, fmt.Errorf("%s", e.i18n.T(MsgRelayLiveBusy))
	}
	p := e.platformForName(inbox.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return nil, fmt.Errorf("%s", e.i18n.T(MsgRelayNotAvailable))
	}
	e.platformLifecycleMu.Lock()
	ready := e.platformReady[p] && !e.stopping
	e.platformLifecycleMu.Unlock()
	if !ready {
		return nil, fmt.Errorf("%s", e.i18n.T(MsgRelayNotAvailable))
	}
	replyCtx, err := rc.ReconstructReplyCtx(inbox.SessionKey)
	if err != nil {
		return nil, fmt.Errorf("relay: reconstruct target inbox: %w", err)
	}
	msg := &Message{SessionKey: inbox.SessionKey, Platform: inbox.Platform,
		UserID: inbox.UserID, UserName: from, Content: prompt, ReplyCtx: replyCtx}
	if e.multiWorkspace {
		workspace, _, resolveErr := e.resolveWorkspace(p, effectiveChannelID(msg))
		if resolveErr != nil {
			return nil, resolveErr
		}
		if workspace == "" {
			return nil, fmt.Errorf("relay: target chat has no workspace binding")
		}
	}
	agent, sessions, key, workspace, err := e.commandContextWithWorkspace(p, msg)
	if err != nil {
		return nil, err
	}
	if forced := e.sendWorkDirForSession(inbox.SessionKey); forced != "" {
		agent, sessions, err = e.getOrCreateWorkspaceAgent(forced)
		if err != nil {
			return nil, err
		}
		workspace, key = forced, forced+":"+inbox.SessionKey
	}
	if turn.request.Workspace != "" {
		if workspace == "" {
			if provider, ok := agent.(interface{ GetWorkDir() string }); ok {
				workspace = provider.GetWorkDir()
			}
			if workspace == "" {
				workspace = e.configuredWorkDir()
			}
		}
		boundary, boundaryErr := relayBoundary(agent, turn.request)
		if boundaryErr != nil {
			return nil, boundaryErr
		}
		if boundary == RelayFullAccess {
			return nil, fmt.Errorf("relay: target workspace selection requires readonly or workspace execution access")
		}
		if capable, ok := agent.(RelayExecutionAgent); ok && !slices.Contains(capable.RelayExecutionPresets(), boundary) {
			return nil, fmt.Errorf("relay: execution preset is not supported by this agent")
		}
		selected, resolveErr := resolveRelayTaskWorkspace(workspace, turn.request.Workspace)
		if resolveErr != nil {
			return nil, resolveErr
		}
		agent, sessions, err = e.getOrCreateWorkspaceAgent(selected)
		if err != nil {
			return nil, err
		}
		workspace, key = selected, selected+":"+inbox.SessionKey
	}
	cleanupAgent := false
	defer func() {
		if cleanupAgent {
			if err := agent.Stop(); err != nil {
				slog.Warn("relay: failed admission cleanup", "error", err)
			}
		}
	}()
	boundary, err := relayBoundary(agent, turn.request)
	if err != nil {
		return nil, err
	}
	if turn.request.Workspace != "" && boundary == RelayFullAccess {
		return nil, fmt.Errorf("relay: target workspace selection requires readonly or workspace execution access")
	}
	turn.mu.Lock()
	turn.boundary = boundary
	turn.mu.Unlock()
	isolated := boundary != RelayFullAccess
	if isolated {
		agent, err = relayExecutionAgent(agent, boundary)
		if err != nil {
			return nil, err
		}
		cleanupAgent = true
		sessions = NewSessionManager("", e.relayActivity)
		key = "relay-execution:" + turn.id
	}
	executionWorkDir := workspace
	if executionWorkDir == "" {
		if provider, ok := agent.(interface{ GetWorkDir() string }); ok {
			executionWorkDir = provider.GetWorkDir()
		}
	}
	if executionWorkDir == "" {
		executionWorkDir = e.currentSendWorkDir()
	}
	rm := turn.rm
	rm.admitMu.Lock()
	rm.mu.RLock()
	current := rm.live.Inboxes[e.name]
	rm.mu.RUnlock()
	if (turn.request.InboxGeneration != "" && rm.inboxGeneration(e.name) != turn.request.InboxGeneration) || current != inbox || !rm.LiveEnabled() || !e.isAdmin(inbox.UserID) || e.relayCommandDisabled("bind", inbox.UserID) {
		rm.admitMu.Unlock()
		return nil, fmt.Errorf("relay: target authorization or inbox changed")
	}
	_, created, err := rm.tasks.Admit(turn.request, false, func(t *relaytask.Task) error {
		t.TargetRoute = taskRoute(inbox)
		t.TargetRoute.Project = e.name
		t.ExecutionWorkDir, t.ExecutionBoundary = executionWorkDir, boundary
		return nil
	})
	rm.admitMu.Unlock()
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, fmt.Errorf("relay: task already admitted; query its existing status")
	}
	if err := rm.captureTaskToolConsent(turn.id); err != nil {
		return nil, err
	}
	turn.mu.Lock()
	turn.key = key
	turn.workspace = executionWorkDir
	turn.mu.Unlock()
	msg.relayTurn = turn
	msg.Content = e.i18n.Tf(MsgRelayTaskContext, turn.id) + "\n" + prompt
	if !isolated {
		msg.Content += "\n" + e.i18n.Tf("relay_ask_hint", turn.id)
	}
	pathHint := ""
	if turn.request.SourceNode != turn.request.TargetNode && hasRelaySourcePath(turn.request.Message) {
		pathHint = e.i18n.T("relay_source_path_hint")
		msg.Content += "\n\n" + pathHint
	}
	// Admission is durable before returning. The slow platform operation holds
	// only the project reservation, never a session lock or admission mutex.
	reservationOwned = false
	cleanupAgent = false
	go func() {
		if isolated {
			defer func() {
				e.stopInteractiveSessionTask(key, false, nil, true)
				if !e.awaitSessionClose(key) {
					slog.Warn("relay: isolated execution teardown remains unconfirmed")
					return
				}
				e.closingMu.Lock()
				unsafe := len(e.unsafeResume[key]) != 0
				e.closingMu.Unlock()
				if unsafe {
					slog.Warn("relay: retaining isolated task configuration after unconfirmed process stop")
					return
				}
				if err := agent.Stop(); err != nil {
					slog.Warn("relay: isolated agent cleanup failed", "error", err)
				}
			}()
		}
		ownsReservation := true
		defer func() {
			if ownsReservation {
				e.relayActivity.release()
			}
		}()
		defer func() { _ = turn.finish("", fmt.Errorf("%s", e.i18n.T(MsgRelayLiveInterrupted)), false) }()
		sendCtx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
		notice := e.i18n.Tf(MsgRelayLiveReceived, from, truncateRelay(prompt, 1500))
		if pathHint != "" {
			notice += "\n" + pathHint
		}
		if len([]rune(prompt)) > 1500 {
			notice += "\n" + e.i18n.Tf("relay_full_task_notice", turn.id)
		}
		err := p.Send(sendCtx, replyCtx, notice)
		if err == nil && len([]rune(prompt)) > 1500 {
			if sender, ok := p.(FileSender); ok {
				err = sender.SendFile(sendCtx, replyCtx, FileAttachment{FileName: "relay-" + turn.id + ".txt", Data: []byte(turn.request.Message)})
			}
		}
		cancel()
		if err != nil {
			_ = turn.finish("", fmt.Errorf("relay: target delivery failed: %w", err), false)
			return
		}
		if !turn.active() {
			return
		}
		session := sessions.GetOrCreateActive(inbox.SessionKey)
		lockGen, locked := session.tryLock(true)
		if !locked {
			return
		}
		ownsReservation = false
		turn.mu.Lock()
		turn.session = session
		turn.lockGen = lockGen
		turn.mu.Unlock()
		e.ensureInteractiveStateForQueueing(key, p, replyCtx)
		ccKey := inbox.SessionKey
		if isolated {
			ccKey = key
		}
		e.processInteractiveMessageWith(p, msg, session, agent, sessions, key, workspace, ccKey, lockGen)
	}()
	return turn.done, nil
}

func resolveRelayTaskWorkspace(root, requested string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("relay: target project has no configured workspace")
	}
	if filepath.IsAbs(requested) || filepath.VolumeName(requested) != "" {
		return "", fmt.Errorf("relay: target workspace must be relative to the configured project root")
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("relay: resolve configured project workspace: %w", err)
	}
	selected, err := filepath.EvalSymlinks(filepath.Join(base, filepath.Clean(requested)))
	if err != nil {
		return "", fmt.Errorf("relay: resolve target workspace: %w", err)
	}
	rel, err := filepath.Rel(base, selected)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("relay: target workspace escapes the configured project root")
	}
	info, err := os.Stat(selected)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("relay: target workspace is not an accessible directory")
	}
	return selected, nil
}

func (rm *RelayManager) inboxGeneration(project string) string {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.live.InboxGenerations[project]
}
