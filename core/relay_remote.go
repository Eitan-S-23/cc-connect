package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type remoteBinding struct {
	DeniedOperations string
	Disabled         bool
	ChangeID         string
	ManagedID        string
	PeerGeneration   string
	BindingID        string
	Preset           string
	SourceProject    string // Stable external source alias selected when binding.
	Node             string
	Project          string
	Inbox            string
	Source           relayInbox
}
type relaySharedRoot struct {
	Node, Source, Project, Name, Path, Revision string
	Scope, ReaderGeneration, ProviderGeneration string
	ChangeID                                    string
	Revoked                                     bool
}
type remoteState struct {
	Bindings map[string]map[string]remoteBinding
	Aliases  map[string]string // external alias -> actual local project
	Shares   []relaySharedRoot
}
type remoteDescription struct {
	Node, Project, Generation, Inbox string
	HighWater                        int64
	Supervision                      bool
	Handoff                          bool
}
type relayWireRequest struct {
	SourceGeneration string            `json:"source_generation,omitempty"`
	FileIndex        int               `json:"file_index,omitempty"`
	Source           string            `json:"source"`
	Target           string            `json:"target"`
	Task             relaytask.Request `json:"task"`
	ID               string            `json:"id,omitempty"`
	File             relaytask.File    `json:"file,omitempty"`
	Offset           int64             `json:"offset,omitempty"`
	Length           *int64            `json:"length,omitempty"`
	StartLine        int               `json:"start_line,omitempty"`
	EndLine          int               `json:"end_line,omitempty"`
	Query            string            `json:"query,omitempty"`
	Paths            []string          `json:"paths,omitempty"`
	Data             []byte            `json:"data,omitempty"`
	Share            string            `json:"share,omitempty"`
	Path             string            `json:"path,omitempty"`
	Preset           string            `json:"execution_preset,omitempty"`
	BindingID        string            `json:"binding_id,omitempty"`
}

// Only public execution fields cross the wire; routes/actors stay local.
type relayWireResult struct {
	Question, QuestionID string
	StopRequested        bool
	TextBytes            int64
	TextSHA256           string
	Request              relaytask.Request
	State, Text, Error   string
	Silent               bool
	DispatchStarted      bool
	Artifacts            []relaytask.File
}

func wireResult(t *relaytask.Task) relayWireResult {
	out := relayWireResult{Request: t.Request, State: t.State, Text: t.Text, Error: t.Error, Silent: t.Silent, DispatchStarted: t.DispatchStarted, Artifacts: t.Artifacts}
	out.Question, out.QuestionID, out.StopRequested = t.Question, t.QuestionID, t.StopRequested
	if t.State == relayWaitingChildren {
		out.Text = ""
		return out
	}
	b, _ := json.Marshal(t.Text)
	if len(b) > 16<<10 {
		out.TextBytes = int64(len(t.Text))
		sum := sha256.Sum256([]byte(t.Text))
		out.TextSHA256 = hex.EncodeToString(sum[:])
		out.Text = ""
	}
	return out
}

func (rm *RelayManager) ensurePeers() error {
	if err := rm.ensureTasks(); err != nil {
		return err
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	if rm.peers != nil {
		return nil
	}
	dir := filepath.Dir(rm.livePath)
	if rm.livePath == "" {
		return errors.New("relay: network relay requires persistent data directory")
	}
	files, err := relayfiles.New(filepath.Join(dir, "relay-files"))
	if err != nil {
		return err
	}
	peers, err := relaypeer.New(rm.tasks, rm.handlePeer)
	if err != nil {
		return err
	}
	rm.remote = remoteState{Bindings: map[string]map[string]remoteBinding{}, Aliases: map[string]string{}}
	if err = rm.tasks.Meta("remote_routes", &rm.remote); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = peers.Close()
		return err
	}
	if rm.remote.Bindings == nil {
		rm.remote.Bindings = map[string]map[string]remoteBinding{}
	}
	if rm.remote.Aliases == nil {
		rm.remote.Aliases = map[string]string{}
	}
	if err = rm.tasks.Meta("pair_requests", &rm.pairRequests); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = peers.Close()
		return err
	}
	if err = rm.tasks.Meta("pair_forms", &rm.peerForms); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = peers.Close()
		return err
	}
	for id, form := range rm.peerForms {
		if form.Invite != nil {
			form.Invite.Projects, form.Invite.Instances = form.ProjectChoices, form.InstanceAllowed
			rm.peerForms[id] = form
		}
	}
	rm.files, rm.peers = files, peers
	var managed []RelayInstanceAdmin
	if err = rm.tasks.Meta("instance_administrators", &managed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = peers.Close()
		rm.peers = nil
		return err
	}
	rm.mu.Lock()
	rm.managedInstanceAdmins = managed
	rm.mu.Unlock()
	var access relayAccessState
	if err = rm.tasks.Meta("instance_access", &access); err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = peers.Close()
		rm.peers = nil
		return err
	}
	rm.mu.Lock()
	rm.access = access
	if access.Revision > 0 {
		rm.managedInstanceAdmins = access.Admins
	}
	rm.mu.Unlock()
	rm.submitLocks = map[string]*sync.Mutex{}
	peers.OnPair = rm.notifyPair
	peers.OnConnected = rm.notifyPeerConnected
	peers.ProjectList = rm.peerProjectList
	peers.InstanceAuthority = rm.instanceAuthority
	peers.OnCertificate = rm.notifyCertificate
	return nil
}

func (rm *RelayManager) saveRemoteLocked(next remoteState) error {
	if err := rm.tasks.SetMeta("remote_routes", next); err != nil {
		return err
	}
	rm.remote = next
	return nil
}
func (rm *RelayManager) copyRemoteLocked() remoteState {
	b, _ := json.Marshal(rm.remote)
	var next remoteState
	_ = json.Unmarshal(b, &next)
	return next
}
func (rm *RelayManager) localProject(alias string) string {
	rm.peersMu.Lock()
	name := rm.remote.Aliases[alias]
	rm.peersMu.Unlock()
	if name != "" {
		return name
	}
	if relaypeer.ValidAlias(alias) {
		return alias
	}
	return ""
}
func (rm *RelayManager) sourceAuthorized(project string, route relayInbox) error {
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil || route.UserID == "" || !e.isAdmin(route.UserID) || e.relayCommandDisabled("bind", route.UserID) {
		return errors.New("relay: source administrator permission required")
	}
	return nil
}

func (rm *RelayManager) bindRemote(ctx context.Context, project string, source relayInbox, target string) error {
	return rm.bindRemotePreset(ctx, project, source, target, "")
}

func (rm *RelayManager) bindRemotePreset(ctx context.Context, project string, source relayInbox, target, preset string) error {
	if err := rm.ensurePeers(); err != nil {
		return err
	}
	parts := strings.Split(target, "@")
	if len(parts) != 2 || !relaypeer.ValidAlias(parts[0]) || !relaypeer.ValidAlias(parts[1]) {
		return errors.New("relay: use project@node")
	}
	if err := rm.sourceAuthorized(project, source); err != nil {
		return err
	}
	p, ok := rm.peers.Peer(parts[1])
	if !ok {
		return errors.New("relay: instance is not paired")
	}
	if p.Paused {
		return errors.New("relay: peer paused")
	}
	sourceAlias, err := rm.externalProject(project)
	if err != nil {
		return err
	}
	var desc remoteDescription
	if err := rm.peers.Call(ctx, p.Node, "describe", relayWireRequest{Source: sourceAlias, Target: parts[0]}, &desc); err != nil {
		return err
	}
	if preset != "" {
		var presets []string
		if err := rm.peers.Call(ctx, p.Node, "execution_presets", relayWireRequest{Source: sourceAlias, Target: parts[0]}, &presets); err != nil || !slices.Contains(presets, preset) {
			return errors.New("relay: receiver does not support this execution preset")
		}
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	key := relaySourceKey(project, source.SessionKey)
	if next.Bindings[key] == nil {
		next.Bindings[key] = map[string]remoteBinding{}
	}
	for name, binding := range next.Bindings[key] {
		if binding.Node == p.Node && binding.Project == parts[0] {
			delete(next.Bindings[key], name)
		}
	}
	next.Bindings[key][parts[0]+"@"+p.Node] = remoteBinding{SourceProject: sourceAlias, Node: p.Node, PeerGeneration: p.Generation, Project: parts[0], Inbox: desc.Inbox, Source: source, Preset: preset}
	return rm.saveRemoteLocked(next)
}

// Resolve the current display alias to a stable peer before consulting stored
// bindings. A renamed alias must never select another peer's old map entry.
func (rm *RelayManager) findRemoteBinding(project, session, target string) (string, remoteBinding, bool) {
	parts := strings.Split(target, "@")
	if len(parts) != 2 {
		return "", remoteBinding{}, false
	}
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return "", remoteBinding{}, false
	}
	peer, ok := peers.Peer(parts[1])
	if !ok {
		return "", remoteBinding{}, false
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	for key, binding := range rm.remote.Bindings[relaySourceKey(project, session)] {
		if binding.Node == peer.Node && binding.Project == parts[0] {
			return key, binding, true
		}
	}
	return "", remoteBinding{}, false
}

var errRemoteSubmitBusy = errors.New("relay: confirming a previous submission; try again shortly")

// Only safe to retry before allocating a new task. A disconnect during submit
// must be reconciled against that task's durable ID instead.
func remotePreflightPending(err error) bool {
	return errors.Is(err, errRemoteSubmitBusy) || errors.Is(err, relaypeer.ErrOffline) ||
		errors.Is(err, relaypeer.ErrDisconnected) || errors.Is(err, relaypeer.ErrCallLimit) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (rm *RelayManager) sendRemote(ctx context.Context, req RelayRequest, beforeAllocate func() error) (*RelayResponse, error) {
	if b, _ := json.Marshal(req.Message); len(b) > 32<<10 {
		return nil, errors.New("relay: message exceeds 32 KiB")
	}
	if !rm.LiveEnabled() {
		return nil, errors.New("relay: live relay must be enabled")
	}
	if err := rm.ensurePeers(); err != nil {
		return nil, err
	}
	_, binding, ok := rm.findRemoteBinding(req.From, req.SessionKey, req.To)
	if req.expectedBinding != "" && bindingValueSnapshot(binding) != req.expectedBinding {
		return nil, errors.New("relay: stale selection")
	}
	if binding.Disabled || operationDenied(binding.DeniedOperations, "submit") {
		return nil, errors.New("relay: outgoing collaboration is blocked for this binding")
	}
	if !ok {
		return nil, errors.New("relay: remote target is not bound in this chat")
	}
	if len(req.InputPaths) > 0 && operationDenied(binding.DeniedOperations, "input") {
		return nil, errors.New("relay: input upload is blocked for this binding")
	}
	rm.peersMu.Lock()
	lockKey := binding.Node + "\n" + binding.Project
	lock := rm.submitLocks[lockKey]
	if lock == nil {
		lock = &sync.Mutex{}
		rm.submitLocks[lockKey] = lock
	}
	rm.peersMu.Unlock()
	if err := rm.sourceAuthorized(req.From, binding.Source); err != nil {
		return nil, err
	}
	if peer, paired := rm.peers.Peer(binding.Node); !paired || peer.Paused || binding.ManagedID != "" && peer.Generation != binding.PeerGeneration {
		return nil, errors.New("relay: peer paused or unpaired")
	}
	if !lock.TryLock() {
		return nil, errRemoteSubmitBusy
	}
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	// Fence unresolved submissions before a newer sequence can move the HWM.
	if err := rm.reconcileRemote(ctx, binding.Node, binding.Project); err != nil {
		return nil, err
	}
	var desc remoteDescription
	wire := relayWireRequest{Source: binding.SourceProject, Target: binding.Project}
	if err := rm.peers.Call(ctx, binding.Node, "describe", wire, &desc); err != nil {
		return nil, err
	}
	if binding.Inbox != desc.Inbox {
		return nil, errors.New("relay: inbox changed; bind the target again")
	}
	if binding.Preset != "" {
		var presets []string
		if err := rm.peers.Call(ctx, binding.Node, "execution_presets", wire, &presets); err != nil {
			if remotePreflightPending(err) {
				return nil, err
			}
			return nil, errors.New("relay: receiver must support execution presets; upgrade before using this binding")
		}
		if !slices.Contains(presets, binding.Preset) {
			return nil, errors.New("relay: receiver does not support the selected execution preset")
		}
	}
	if !desc.Supervision {
		return nil, errors.New("relay: receiver must be upgraded for supervised delegation")
	}
	route := taskRoute(binding.Source)
	route.Project = req.From
	route.ComposeID = req.composeID
	route.ParentID = req.parentTask
	rm.pinRelaySource(&route, req)
	ceiling, err := rm.delegationLimit(req, &route, binding.Preset)
	if err != nil {
		return nil, err
	}
	inputs, err := rm.uploadInputs(ctx, binding, req)
	if err != nil {
		return nil, err
	}
	if beforeAllocate != nil {
		if err := beforeAllocate(); err != nil {
			return nil, err
		}
	}
	task, err := rm.tasks.Allocate(relaytask.Request{SourceProject: binding.SourceProject, TargetProject: binding.Project, TargetNode: binding.Node, Generation: desc.Generation, InboxGeneration: binding.Inbox, Message: req.Message, Inputs: inputs, Preset: binding.Preset, BindingID: binding.BindingID, Ceiling: ceiling}, route, desc.HighWater)
	if err != nil {
		return nil, err
	}
	if err = rm.captureTaskToolConsent(task.ID); err != nil {
		return nil, err
	}
	if err = rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.SendStarted = true; t.State = "submitting"; return nil }); err != nil {
		return nil, err
	}
	wire.Task = task.Request
	var result relayWireResult
	callErr := rm.peers.Call(ctx, binding.Node, "submit", wire, &result)
	if callErr == nil {
		err = rm.receiveRemoteComplete(ctx, result)
		if err != nil {
			return nil, err
		}
	}
	lock.Unlock()
	locked = false
	rm.wakeTasks()
	if req.Async && callErr == nil {
		return rm.detachRelay(task.ID)
	}
	waitCtx, cancel := rm.relayContext(ctx)
	defer cancel()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		saved, err := rm.tasks.Get(task.ID)
		if err != nil {
			return nil, err
		}
		if saved.Terminal() {
			if err := rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.ToolReturned = true; return nil }); err != nil {
				return nil, err
			}
			saved.ToolReturned = true
			return rm.taskResponse(saved), nil
		}
		if saved.Question != "" || saved.ReviewID != "" {
			return rm.detachRelay(task.ID)
		}
		if callErr != nil {
			if err := rm.armRelay(task.ID); err != nil {
				return nil, err
			}
			response := rm.taskResponse(saved)
			response.Response = "Submission unconfirmed; do not repeat. Query task " + task.ID
			return response, nil
		}
		select {
		case <-tick.C:
		case <-waitCtx.Done():
			if err := rm.armRelay(task.ID); err != nil {
				return nil, err
			}
			response := rm.taskResponse(saved)
			response.Response = "Task " + task.ID + " accepted; result pending. Query this ID."
			return response, nil
		}
	}
}

func (rm *RelayManager) receiveRemoteResult(result relayWireResult) error {
	return rm.tasks.Update(result.Request.ID, func(t *relaytask.Task) error {
		if t.Digest != result.Request.Digest() {
			return relaytask.ErrConflict
		}
		if t.Terminal() {
			return nil
		}
		t.State = result.State
		t.Question, t.QuestionID = result.Question, result.QuestionID
		t.StopRequested = t.StopRequested || result.StopRequested
		t.Text = result.Text
		t.Error = result.Error
		t.Silent = result.Silent
		t.DispatchStarted = result.DispatchStarted
		t.Artifacts = result.Artifacts
		if t.Terminal() {
			t.SourceReceived = true
		}
		return nil
	})
}

func (rm *RelayManager) reconcileRemote(ctx context.Context, node, target string) error {
	tasks, err := rm.tasks.List()
	if err != nil {
		return err
	}
	processed := 0
	for _, t := range tasks {
		if t.TargetNode != node || t.TargetProject != target || t.State != "submitting" {
			continue
		}
		if processed >= 16 {
			return errRemoteSubmitBusy
		}
		var result relayWireResult
		err = rm.peers.Call(ctx, node, "fence_query", relayWireRequest{Source: t.SourceProject, Target: target, Task: t.Request}, &result)
		if err != nil {
			if remotePreflightPending(err) {
				return errRemoteSubmitBusy
			}
			return errors.New("relay: earlier submission remains unknown; reconnect before new submissions")
		}
		if err = rm.receiveRemoteComplete(ctx, result); err != nil {
			return err
		}
		processed++
	}
	return nil
}

func (rm *RelayManager) handlePeer(ctx context.Context, c *relaypeer.Connection, op string, data json.RawMessage) (any, error) {
	if strings.HasPrefix(op, "handoff_") {
		return rm.handlePeerHandoff(ctx, c, op, data)
	}
	if op == "task_review" {
		var request relayReviewRequest
		if json.Unmarshal(data, &request) != nil || !rm.peers.Current(c) {
			return nil, errors.New("relay: invalid review request")
		}
		return rm.pollReview(c.Node, request)
	}
	if op == "binding_inspect" {
		return rm.inspectPeerBindings(c, data)
	}
	if strings.HasPrefix(op, "sharing_") {
		return rm.handleSharingControl(c, op, data)
	}
	if strings.HasPrefix(op, "provider_sync_") {
		return rm.handleProviderSync(c, op, data)
	}
	if op == "binding_propose" || op == "binding_status" || op == "binding_cancel" || op == "binding_commit" {
		return rm.handleBindingControl(c, op, data)
	}
	var req relayWireRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, errors.New("relay: invalid request")
	}
	if op == "catalog" {
		return rm.visiblePeerCatalog(c, req.Source), nil
	}
	if op == "projects" {
		rm.mu.RLock()
		var candidates []string
		for name, inbox := range rm.live.Inboxes {
			e := rm.engines[name]
			if e != nil && e.isAdmin(inbox.UserID) && !e.relayCommandDisabled("bind", inbox.UserID) {
				candidates = append(candidates, name)
			}
		}
		rm.mu.RUnlock()
		var allowed []string
		for _, name := range candidates {
			external, err := rm.externalProject(name)
			if err == nil && rm.peers.Guard(c, req.Source, external, "submit", func() error { return nil }) == nil {
				allowed = append(allowed, external)
			}
		}
		sort.Strings(allowed)
		return allowed, nil
	}
	name := rm.localProject(req.Target)
	rm.mu.RLock()
	e := rm.engines[name]
	inbox, registered := rm.live.Inboxes[name]
	gen := rm.live.InboxGenerations[name]
	rm.mu.RUnlock()
	if e == nil || !registered || !e.isAdmin(inbox.UserID) || e.relayCommandDisabled("bind", inbox.UserID) {
		return nil, errors.New("relay: target unavailable or authority revoked")
	}
	permission := op
	switch op {
	case "describe", "fence_query", "execution_presets", "execution_check", "answer", "steer":
		permission = "submit"
	case "result_ack", "result_text":
		permission = "query"
	case "file_begin", "file_chunk", "file_seal", "file_abort":
		permission = "input"
	case "file_read":
		permission = "artifact"
	case "share_list", "share_stat", "share_open", "share_read", "share_info", "share_lines", "share_grep", "share_search", "share_manifest", "share_manifest_get", "share_discover", "share_capabilities":
		permission = "read"
	}
	guard := func(fn func() error) error { return rm.peers.Guard(c, req.Source, req.Target, permission, fn) }
	boundOperation, bindingID := false, req.BindingID
	switch op {
	case "file_begin", "file_chunk", "file_seal", "file_abort":
		boundOperation = true
	case "query", "stop", "result_ack", "result_text", "file_read", "answer", "steer":
		id := req.ID
		if op == "file_read" {
			id = req.Task.ID
		}
		task, err := rm.tasks.Get(id)
		if err != nil || task.SourceNode != c.Node || task.SourceProject != req.Source || task.TargetProject != req.Target {
			return nil, errors.New("relay: task unavailable for this owner")
		}
		boundOperation, bindingID = true, task.BindingID
	}
	if boundOperation {
		guard = func(fn func() error) error {
			return rm.peers.GuardBindingOperation(c, req.Source, req.Target, permission, bindingID, fn)
		}
	}
	if op == "answer" || op == "steer" {
		if err := guard(func() error { return nil }); err != nil {
			return nil, err
		}
		return rm.sendToWorker(op, req.ID, req.Query, string(req.Data))
	}
	if permission == "input" || permission == "artifact" || permission == "read" {
		if err := guard(func() error { return nil }); err != nil {
			return nil, err
		}
		if strings.HasPrefix(op, "share_") {
			return rm.handlePeerShare(ctx, c, op, req)
		}
		return rm.handlePeerFiles(c, op, req)
	}
	peerLabel := rm.peerDisplayName(c.Node)
	switch op {
	case "submit", "fence_query":
		guard = func(fn func() error) error {
			return rm.peers.GuardBindingExecution(c, req.Source, req.Target, req.Task.Preset, req.Task.BindingID, fn)
		}
	case "execution_check":
		guard = func(fn func() error) error {
			return rm.peers.GuardBindingExecution(c, req.Source, req.Target, req.Preset, req.BindingID, fn)
		}
	}
	var result any
	err := guard(func() error {
		switch op {
		case "execution_presets":
			result = relayExecutionPresets(e.agent)
			return nil
		case "describe", "execution_check":
			if op == "execution_check" && !slices.Contains(relayExecutionPresets(e.agent), req.Preset) {
				return errors.New("relay: unsupported execution preset")
			}
			if !rm.LiveEnabled() {
				return errors.New("relay: target live relay is off")
			}
			h, err := rm.tasks.HighWater(relaytask.Request{Generation: rm.tasks.Generation, SourceNode: c.Node, TargetProject: req.Target})
			if err != nil {
				return err
			}
			result = remoteDescription{Node: rm.tasks.Node, Project: req.Target, Generation: rm.tasks.Generation, Inbox: gen, HighWater: h, Supervision: true, Handoff: true}
			return nil
		case "submit":
			if err := validateRemoteRequest(req); err != nil {
				return err
			}
			if req.Task.Ceiling == "" {
				return errors.New("relay: source must be upgraded for supervised delegation")
			}
			if !rm.LiveEnabled() {
				return errors.New("relay: target live relay is off")
			}
			if req.Task.SourceNode != c.Node || req.Task.TargetNode != rm.tasks.Node || req.Task.SourceProject != req.Source || req.Task.TargetProject != req.Target {
				return errors.New("relay: task identity mismatch")
			}
			if req.Task.InboxGeneration != gen {
				return errors.New("relay: inbox changed; bind again")
			}
			if t, err := rm.tasks.Get(req.Task.ID); err == nil {
				if t.Digest != req.Task.Digest() {
					return relaytask.ErrConflict
				}
				result = wireResult(t)
				return nil
			}
			owner := relayfiles.Owner{Node: c.Node, Source: req.Source, Target: req.Target}
			paths, err := rm.files.Pin(owner, req.Task.ID, req.Task.Inputs)
			if err != nil {
				return err
			}
			prompt := req.Task.Message
			for i, path := range paths {
				prompt += fmt.Sprintf("\nInput %s: %s", req.Task.Inputs[i].Name, path)
			}
			turn := &relayTurn{id: req.Task.ID, request: req.Task, rm: rm, done: make(chan relayOutcome, 1), engine: e}
			turn.authorize = func() error {
				return rm.peers.CheckBindingExecution(c.Node, req.Source, req.Target, req.Task.Preset, req.Task.BindingID)
			}
			rm.tasksMu.Lock()
			rm.turns[turn.id] = turn
			rm.tasksMu.Unlock()
			_, err = e.startLiveRelay(req.Source+"@"+peerLabel, prompt, inbox, turn)
			if err != nil {
				rm.tasksMu.Lock()
				delete(rm.turns, turn.id)
				rm.tasksMu.Unlock()
				t, _, saveErr := rm.tasks.Admit(req.Task, false, func(t *relaytask.Task) error { t.State = "rejected"; t.Error = err.Error(); return nil })
				if saveErr != nil {
					return saveErr
				}
				result = wireResult(t)
				return nil
			}
			t, err := rm.tasks.Get(turn.id)
			if err != nil {
				return err
			}
			result = wireResult(t)
			return nil
		case "fence_query":
			if err := validateRemoteRequest(req); err != nil {
				return err
			}
			if req.Task.SourceNode != c.Node || req.Task.TargetNode != rm.tasks.Node || req.Task.SourceProject != req.Source || req.Task.TargetProject != req.Target {
				return errors.New("relay: task identity mismatch")
			}
			rm.admitMu.Lock()
			t, _, err := rm.tasks.Admit(req.Task, true, nil)
			rm.admitMu.Unlock()
			if errors.Is(err, relaytask.ErrReplay) || errors.Is(err, relaytask.ErrGeneration) {
				result = relayWireResult{Request: req.Task, State: "unknown", Error: "task unknown or expired; execution must not be repeated"}
				return nil
			}
			if err != nil {
				return err
			}
			result = wireResult(t)
			return nil
		case "query", "stop", "result_ack", "result_text":
			t, err := rm.tasks.Get(req.ID)
			if err != nil {
				return err
			}
			if t.SourceNode != c.Node || t.SourceProject != req.Source || t.TargetProject != req.Target {
				return errors.New("relay: wrong task owner")
			}
			if op == "result_text" {
				if !t.Terminal() || req.Offset < 0 || req.Offset > int64(len(t.Text)) {
					return errors.New("relay: result unavailable")
				}
				result = []byte(t.Text[req.Offset:min(int(req.Offset)+(48<<10), len(t.Text))])
				return nil
			}
			if op == "stop" && req.Query == "cascade" {
				go rm.stopDescendants(req.ID)
			}
			if op == "stop" && !t.Terminal() {
				rm.tasksMu.Lock()
				turn := rm.turns[t.ID]
				rm.tasksMu.Unlock()
				if turn != nil {
					turn.mu.Lock()
					key := turn.key
					turn.mu.Unlock()
					if !e.stopInteractiveSessionTask(key, false, turn) {
						turn.requestStop()
					}
				} else if t.State == relayWaitingChildren {
					if err := rm.stopWaitingParent(t.ID); err != nil {
						return err
					}
				}
				t, err = rm.tasks.Get(t.ID)
				if err != nil {
					return err
				}
			}
			if op == "result_ack" {
				if err := rm.tasks.Update(t.ID, func(t *relaytask.Task) error { t.SourceReceived = true; return nil }); err != nil {
					return err
				}
			}
			result = wireResult(t)
			return nil
		default:
			var err error
			result, err = rm.handlePeerFiles(c, op, req)
			return err
		}
	})
	return result, err
}

func (rm *RelayManager) pollRemote() {
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	tasks, err := rm.tasks.List()
	if err != nil {
		return
	}
	count := 0
	for n := 0; n < len(tasks); n++ {
		t := tasks[rm.remotePollCursor%len(tasks)]
		rm.remotePollCursor++
		if count >= 16 {
			return
		}
		select {
		case <-rm.taskStop:
			return
		default:
		}
		if t.SourceNode != rm.tasks.Node || t.TargetNode == rm.tasks.Node || t.Terminal() && t.ResultAcked || !t.SendStarted || !peers.Online(t.TargetNode) {
			continue
		}
		var submission *sync.Mutex
		if t.State == "submitting" {
			// Recovery must not race a live sender between SendStarted and
			// submit/ACK. Otherwise it can fence work that is still on its way.
			rm.peersMu.Lock()
			key := t.TargetNode + "\n" + t.TargetProject
			submission = rm.submitLocks[key]
			if submission == nil {
				submission = &sync.Mutex{}
				rm.submitLocks[key] = submission
			}
			rm.peersMu.Unlock()
			if !submission.TryLock() {
				continue
			}
		}
		count++
		ctx, cancel := context.WithTimeout(rm.taskCtx, 3*time.Second)
		var result relayWireResult
		op := "query"
		req := relayWireRequest{Source: t.SourceProject, Target: t.TargetProject, ID: t.ID}
		switch t.State {
		case "submitting":
			op = "fence_query"
			req.Task = t.Request
		case "stop_requested":
			op = "stop"
		}
		err := peers.Call(ctx, t.TargetNode, op, req, &result)
		if err != nil && strings.Contains(err.Error(), "task unknown or expired") {
			req.Task = t.Request
			err = peers.Call(ctx, t.TargetNode, "fence_query", req, &result)
		}
		cancel()
		if err == nil {
			err = rm.receiveRemoteComplete(rm.taskCtx, result)
		}
		if err == nil && result.State != "" {
			saved, _ := rm.tasks.Get(t.ID)
			if saved != nil && saved.Terminal() {
				ackCtx, ackCancel := context.WithTimeout(rm.taskCtx, 3*time.Second)
				if peers.Call(ackCtx, t.TargetNode, "result_ack", req, nil) == nil {
					_ = rm.tasks.Update(t.ID, func(t *relaytask.Task) error { t.ResultAcked = true; return nil })
				}
				ackCancel()
			}
		}
		if submission != nil {
			submission.Unlock()
		}
	}
}

func (rm *RelayManager) peerDisplayName(node string) string {
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers != nil {
		if peer, ok := peers.Peer(node); ok && peer.Alias != "" {
			return peer.Alias
		}
	}
	return node
}

func (rm *RelayManager) externalProject(project string) (string, error) {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	for alias, name := range rm.remote.Aliases {
		if name == project {
			return alias, nil
		}
	}
	if relaypeer.ValidAlias(project) {
		return project, nil
	}
	return "", errors.New("relay: assign an external alias to this project first")
}
func (rm *RelayManager) setProjectAlias(alias, project string) error {
	if !relaypeer.ValidAlias(alias) {
		return errors.New("relay: invalid project alias")
	}
	rm.mu.RLock()
	collision := rm.engines[alias] != nil && alias != project
	rm.mu.RUnlock()
	if collision {
		return errors.New("relay: alias conflicts with an existing project")
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	if old := next.Aliases[alias]; old != "" && old != project {
		return errors.New("relay: alias already assigned")
	}
	for a, p := range next.Aliases {
		if p == project && a != alias {
			return errors.New("relay: project already has an external alias")
		}
	}
	next.Aliases[alias] = project
	return rm.saveRemoteLocked(next)
}
func (rm *RelayManager) removeRemoteBinding(project, session, target string) error {
	if err := rm.ensurePeers(); err != nil {
		return err
	}
	stored, expected, found := rm.findRemoteBinding(project, session, strings.TrimPrefix(target, "-"))
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	key := relaySourceKey(project, session)
	if target == "remove" {
		delete(next.Bindings, key)
	} else if found {
		if current, ok := next.Bindings[key][stored]; ok && current == expected {
			delete(next.Bindings[key], stored)
		}
	}
	return rm.saveRemoteLocked(next)
}
