package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// 每批最多新增 11 个项目（连同当前项目 12 个，全部互通时恰好 132 个方向），并按
// 实际新申请的方向计数；已勾选的旧绑定原样保留，不占名额。每个会话最多绑定 100 个其他项目。
const (
	relayBatchProjectLimit  = 12
	relayBatchEdgeLimit     = relayBatchProjectLimit * (relayBatchProjectLimit - 1)
	relayBindingMemberLimit = 101
)

type relayProjectRef struct {
	Node    string `json:"node"`
	Project string `json:"project"`
}

func (r relayProjectRef) key() string { return r.Node + "\n" + r.Project }

type relayBindingIntent struct {
	ID              string          `json:"id"`
	Batch           string          `json:"batch"`
	Coordinator     string          `json:"coordinator"`
	Source          relayProjectRef `json:"source"`
	Target          relayProjectRef `json:"target"`
	Preset          string          `json:"preset"`
	Expires         time.Time       `json:"expires"`
	ReceiverOffered bool            `json:"receiver_offered,omitempty"`
}

type relayManagedEdge struct {
	Intent                  relayBindingIntent
	Origin                  string
	OriginGeneration        string
	State                   string
	SourceOwner             *relaypeer.Owner
	SourceSnapshot          string
	TargetOwner             *relaypeer.Owner
	TargetInbox             relayInbox
	TargetRequested         bool
	TargetGeneration        string
	TargetReady             bool
	TargetPeerGeneration    string
	TargetPermissionVersion uint64
	SentNode                string
	SentGeneration          string
	CancelPending           bool
	CancelAttempts          int
	CommitPending           bool
	GrantCleanupPending     bool
	SourceCleanupPending    bool
	Submitted               bool
	Notified                bool
	Attempts                int
	Next                    time.Time
	Problem                 string
	ReuseChecked            bool
	Reused                  bool
	Requested               time.Time
}

type relayBindingBatch struct {
	FormID   string
	ID       string
	Owner    relaypeer.Owner
	Members  []relayProjectRef
	Edges    []string
	Mode     string
	Preset   string
	State    string
	Created  time.Time
	Removals []relayBindingRemoval
	Retained []relayBindingRemoval
	Toggles  []relayBindingToggle
}

type relaySelectionDraft struct {
	ReversePreset string
	ID            string
	Owner         relaypeer.Owner
	Revision      int
	Node          string
	Page          int
	Search        string
	ShowSearch    bool
	Selected      []relayProjectRef
	Initial       []relayBindingRemoval
	Capabilities  map[string][]string
	Offered       []relayProjectRef
	Mode          string
	Existing      string
	Preset        string
	Updated       time.Time
}

type relayManagementState struct {
	Sharing       map[string]relaySharingDraft
	ShareRequests map[string]relaySharingRequest
	Setups        map[string]relaySetupOperation
	Forms         map[string]relayBulkForm
	Compose       map[string]relayComposeDraft
	Version       int
	Batches       map[string]relayBindingBatch
	Edges         map[string]relayManagedEdge
	Drafts        map[string]relaySelectionDraft
	Notices       map[string]pairNoticeReceipt
}

func (rm *RelayManager) loadManagementLocked() error {
	if rm.managementLoaded {
		return rm.managementErr
	}
	rm.managementLoaded = true
	rm.managementErr = rm.tasks.Meta("relay_management", &rm.management)
	if errors.Is(rm.managementErr, sql.ErrNoRows) {
		rm.managementErr = nil
	}
	if rm.management.Version > 1 {
		rm.managementErr = errors.New("relay: newer management state requires a newer version")
	}
	if rm.management.Batches == nil {
		rm.management.Batches = map[string]relayBindingBatch{}
	}
	if rm.management.Edges == nil {
		rm.management.Edges = map[string]relayManagedEdge{}
	}
	if rm.management.Drafts == nil {
		rm.management.Drafts = map[string]relaySelectionDraft{}
	}
	if rm.management.Notices == nil {
		rm.management.Notices = map[string]pairNoticeReceipt{}
	}
	if rm.management.Compose == nil {
		rm.management.Compose = map[string]relayComposeDraft{}
	}
	if rm.management.Forms == nil {
		rm.management.Forms = map[string]relayBulkForm{}
	}
	if rm.management.Setups == nil {
		rm.management.Setups = map[string]relaySetupOperation{}
	}
	if rm.management.Sharing == nil {
		rm.management.Sharing = map[string]relaySharingDraft{}
	}
	if rm.management.ShareRequests == nil {
		rm.management.ShareRequests = map[string]relaySharingRequest{}
	}
	return rm.managementErr
}

func (rm *RelayManager) managementSnapshot() (relayManagementState, error) {
	rm.managementMu.Lock()
	defer rm.managementMu.Unlock()
	if err := rm.loadManagementLocked(); err != nil {
		return relayManagementState{}, err
	}
	b, err := json.Marshal(rm.management)
	var state relayManagementState
	if err == nil {
		err = json.Unmarshal(b, &state)
	}
	return state, err
}

func (rm *RelayManager) updateManagement(fn func(*relayManagementState) error) error {
	rm.managementMu.Lock()
	defer rm.managementMu.Unlock()
	if err := rm.loadManagementLocked(); err != nil {
		return err
	}
	before, err := json.Marshal(rm.management)
	if err != nil {
		return err
	}
	var next relayManagementState
	if err = json.Unmarshal(before, &next); err != nil {
		return err
	}
	if err = fn(&next); err != nil {
		return err
	}
	for id, batch := range next.Batches {
		if batch.State != "pending" && batch.State != "ready" {
			continue
		}
		ready := true
		for _, edgeID := range batch.Edges {
			e := next.Edges[edgeID]
			ready = ready && e.State == "ready" && !e.CommitPending
		}
		if ready {
			batch.State = "ready"
		} else {
			batch.State = "pending"
		}
		next.Batches[id] = batch
	}
	next.Version = 1
	after, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if string(before) == string(after) {
		return nil
	}
	if err = rm.tasks.SetMeta("relay_management", next); err != nil {
		return err
	}
	rm.management = next
	return nil
}

func bindingIntentID(i relayBindingIntent) string {
	i.ID = ""
	b, _ := json.Marshal(i)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func relayBindingEdges(members []relayProjectRef, mode string) ([][2]relayProjectRef, error) {
	if len(members) < 2 || len(members) > relayBindingMemberLimit {
		return nil, errors.New("relay: select 1-100 other projects")
	}
	seen := map[string]bool{}
	for _, m := range members {
		if m.Node == "" || !relaypeer.ValidAlias(m.Project) || seen[m.key()] {
			return nil, errors.New("relay: invalid or duplicate project identity")
		}
		seen[m.key()] = true
	}
	var edges [][2]relayProjectRef
	for i, src := range members {
		for j, dst := range members {
			if i == j {
				continue
			}
			include := false
			switch mode {
			case "forward":
				include = i == 0
			case "reverse":
				include = j == 0
			case "both":
				include = i == 0 || j == 0
			case "all":
				include = true
			default:
				return nil, errors.New("relay: invalid binding direction")
			}
			if include {
				edges = append(edges, [2]relayProjectRef{src, dst})
			}
		}
	}
	return edges, nil
}

func (rm *RelayManager) createBindingBatch(owner relaypeer.Owner, selected []relayProjectRef, mode, preset string, removals ...relayBindingRemoval) (relayBindingBatch, error) {
	return rm.createBindingBatchRetaining(owner, selected, mode, preset, nil, removals, nil)
}

func (rm *RelayManager) createBindingBatchRetaining(owner relaypeer.Owner, selected []relayProjectRef, mode, preset string, retained, removals []relayBindingRemoval, draft *relaySelectionDraft, forms ...relayBulkForm) (relayBindingBatch, error) {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return relayBindingBatch{}, err
	}
	project, err := rm.externalProject(owner.Project)
	if err != nil {
		return relayBindingBatch{}, err
	}
	members := append([]relayProjectRef{{Node: rm.tasks.Node, Project: project}}, selected...)
	edges, err := relayBindingEdges(members, mode)
	if len(selected) == 0 && (len(removals) > 0 || len(retained) > 0 || len(forms) > 0) {
		edges, err = nil, nil
	}
	if err != nil {
		return relayBindingBatch{}, err
	}
	if draft != nil {
		edges = selectionRequestedEdges(*draft, members[0], edges)
	}
	edges = selectionNewEdges(edges, members[0], retained)
	if len(edges) > relayBatchEdgeLimit {
		return relayBindingBatch{}, errors.New("relay: too many new directions in one batch")
	}
	if len(edges) > 0 && preset != RelayReadOnly && preset != RelayWorkspace && preset != RelayFullAccess {
		return relayBindingBatch{}, errors.New("relay: choose an execution preset")
	}
	batch := relayBindingBatch{ID: relaytask.NewID(), Owner: owner, Members: members, Mode: mode, Preset: preset, State: "preview", Created: time.Now()}
	batch.Removals = removals
	batch.Retained = retained
	err = rm.updateManagement(func(s *relayManagementState) error {
		if len(forms) > 0 {
			f := forms[0]
			current, ok := s.Forms[f.ID]
			if !ok || current.Owner != owner || current.Revision != f.Revision || current.State != "preview" {
				return errors.New("relay: stale management form")
			}
			for _, previous := range s.Batches {
				if previous.FormID == f.ID && previous.Owner == owner {
					batch = previous
					return nil
				}
			}
			batch.FormID = f.ID
			batch.Toggles = f.Toggles
			current.State, current.Result = "applied", batch.ID
			s.Forms[f.ID] = current
		}
		if len(s.Batches) >= 256 || len(s.Edges)+len(edges) > 2048 {
			return errors.New("relay: management history limit reached")
		}
		if err := consumeSelectionDraft(s, draft); err != nil {
			return err
		}
		for _, pair := range edges {
			i := relayBindingIntent{Batch: batch.ID, Coordinator: rm.tasks.Node, Source: pair[0], Target: pair[1], Preset: preset, Expires: batch.Created.Add(24 * time.Hour)}
			if draft != nil && mode == "both" && pair[1] == members[0] && draft.ReversePreset != "" {
				i.Preset = draft.ReversePreset
			}
			i.ReceiverOffered = pair[1] == members[0]
			i.ID = bindingIntentID(i)
			batch.Edges = append(batch.Edges, i.ID)
			edge := relayManagedEdge{Intent: i, Origin: rm.tasks.Node, State: "preview"}
			if len(forms) > 0 {
				for _, item := range forms[0].Items {
					if item.Binding != nil && item.Binding.Target == pair[1] && slices.Contains(forms[0].Selected, item.ID) {
						if item.Binding.Local != nil {
							edge.SourceSnapshot = bindingValueSnapshot(*item.Binding.Local)
						} else {
							edge.SourceSnapshot = bindingValueSnapshot(*item.Binding.Remote)
						}
					}
				}
			}
			s.Edges[i.ID] = edge
		}
		s.Batches[batch.ID] = batch
		return nil
	})
	return batch, err
}

func managedEdgeTerminal(state string) bool {
	return state == "ready" || state == "cancelled" || state == "rejected" || state == "expired" || state == "unpaired"
}

func (rm *RelayManager) confirmBindingBatch(id string, owner relaypeer.Owner, cancel bool) error {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	var consent map[string]relayManagedEdge
	if !cancel {
		state, err := rm.managementSnapshot()
		if err != nil {
			return err
		}
		batch, ok := state.Batches[id]
		if !ok || batch.Owner != owner {
			return errors.New("relay: batch owner mismatch")
		}
		consent = map[string]relayManagedEdge{}
		for _, edgeID := range batch.Edges {
			edge := state.Edges[edgeID]
			if edge.State == "preview" && edge.Intent.ReceiverOffered {
				if err := rm.prepareBindingTarget(&edge, owner); err != nil {
					return err
				}
				consent[edgeID] = edge
			}
		}
	}
	return rm.updateManagement(func(s *relayManagementState) error {
		b, ok := s.Batches[id]
		if !ok || b.Owner != owner {
			return errors.New("relay: batch owner mismatch")
		}
		if b.State == "cancelled" || b.State == "ready" {
			return nil
		}
		if cancel {
			b.State = "cancelled"
		} else {
			if err := rm.applyBindingToggles(&b); err != nil {
				return err
			}
			if err := rm.validateRetainedBindings(b); err != nil {
				return err
			}
			if err := rm.applyBindingRemovals(&b); err != nil {
				return err
			}
			b.State = "pending"
			if len(b.Edges) == 0 {
				b.State = "ready"
			}
		}
		for _, id := range b.Edges {
			e := s.Edges[id]
			if rm.recoverBindingEffect(&e) {
				s.Edges[id] = e
			}
			if managedEdgeTerminal(e.State) {
				continue
			}
			if cancel {
				rm.cancelBindingEdge(&e, false)
			} else if e.State == "preview" {
				e.State = "source_approval"
				e.Requested = time.Now()
				if approved, ok := consent[id]; ok {
					e.TargetOwner, e.TargetInbox = approved.TargetOwner, approved.TargetInbox
					e.TargetPeerGeneration, e.TargetPermissionVersion = approved.TargetPeerGeneration, approved.TargetPermissionVersion
				}
				if e.Intent.Source.Node == rm.tasks.Node && rm.localProject(e.Intent.Source.Project) == owner.Project {
					copy := owner
					e.SourceOwner = &copy
					current := rm.bindingSourceSnapshot(e)
					if e.SourceSnapshot != "" && e.SourceSnapshot != current {
						return errors.New("relay: binding changed after permission preview")
					}
					e.SourceSnapshot = current
				}
			}
			s.Edges[id] = e
		}
		s.Batches[id] = b
		return nil
	})
}

func (rm *RelayManager) approveBindingEdge(id string, owner relaypeer.Owner, approve bool) error {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return err
	}
	edge, ok := state.Edges[id]
	if !ok {
		return errors.New("relay: request unavailable")
	}
	isSource := edge.Intent.Source.Node == rm.tasks.Node && rm.localProject(edge.Intent.Source.Project) == owner.Project
	isTarget := edge.Intent.Target.Node == rm.tasks.Node && rm.localProject(edge.Intent.Target.Project) == owner.Project
	if !isSource && !isTarget {
		return errors.New("relay: approval belongs to another project")
	}
	if managedEdgeTerminal(edge.State) {
		return nil
	}
	if edge.State == "preview" {
		return errors.New("relay: confirm the batch preview before approval")
	}
	var inbox relayInbox
	var targetPeer relaypeer.Peer
	if approve && isTarget {
		rm.mu.RLock()
		e := rm.engines[owner.Project]
		inbox = rm.live.Inboxes[owner.Project]
		rm.mu.RUnlock()
		if e == nil || !slices.Contains(relayExecutionPresets(e.agent), edge.Intent.Preset) {
			return errors.New("relay: target cannot enforce the requested execution preset")
		}
		if inbox.UserID == "" {
			inbox = relayInbox{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User}
			if err := rm.registerInbox(owner.Project, inbox); err != nil {
				return err
			}
		}
		if !e.isAdmin(inbox.UserID) {
			return errors.New("relay: receiver inbox authority changed")
		}
		if edge.Intent.Source.Node != rm.tasks.Node {
			var paired bool
			targetPeer, paired = rm.peers.Peer(edge.Intent.Source.Node)
			if !paired || targetPeer.Paused {
				return errors.New("relay: direct connection required before approval")
			}
		}
	}
	return rm.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[id]
		if e.State == "preview" {
			return errors.New("relay: confirm the batch preview before approval")
		}
		if managedEdgeTerminal(e.State) {
			return nil
		}
		if rm.recoverBindingEffect(&e) {
			s.Edges[id] = e
			return nil
		}
		if !approve {
			rm.cancelBindingEdge(&e, false)
			if e.State != "ready" {
				e.State = "rejected"
			}
		} else {
			copy := owner
			if isSource {
				if e.SourceOwner != nil && *e.SourceOwner != owner {
					return errors.New("relay: source session already confirmed")
				}
				e.SourceOwner = &copy
				e.SourceSnapshot = rm.bindingSourceSnapshot(e)
			}
			if isTarget {
				e.TargetOwner = &copy
				e.TargetInbox = inbox
				e.TargetPeerGeneration = targetPeer.Generation
				e.TargetPermissionVersion = targetPeer.PermissionVersion
			}
			e.State = "pending"
			e.Next = time.Time{}
		}
		s.Edges[id] = e
		return nil
	})
}

type relayManagementWire struct {
	Generation string             `json:"generation"`
	Intent     relayBindingIntent `json:"intent"`
	ID         string             `json:"id"`
}

type relayManagementReceipt struct {
	State          string `json:"state"`
	SourceApproved bool   `json:"source_approved"`
}

func (rm *RelayManager) handleBindingControl(c *relaypeer.Connection, op string, data json.RawMessage) (any, error) {
	var req relayManagementWire
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, errors.New("relay: invalid management request")
	}
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || peer.Paused || !rm.peers.Current(c) || peer.Generation != req.Generation {
		return nil, errors.New("relay: stale management connection")
	}
	err := rm.updateManagement(func(s *relayManagementState) error {
		if op == "binding_propose" || op == "binding_cancel" && req.Intent.ID != "" {
			i := req.Intent
			if i.ReceiverOffered && i.Coordinator != i.Target.Node {
				return errors.New("relay: only the receiver can offer its own permission")
			}
			if i.ID != bindingIntentID(i) || i.Source == i.Target || !relaypeer.ValidAlias(i.Source.Project) || !relaypeer.ValidAlias(i.Target.Project) || op != "binding_cancel" && !time.Now().Before(i.Expires) || i.Expires.After(time.Now().Add(25*time.Hour)) || !slices.Contains([]string{RelayReadOnly, RelayWorkspace, RelayFullAccess}, i.Preset) {
				return errors.New("relay: invalid binding proposal")
			}
			fromCoordinator := i.Coordinator == c.Node && i.Source.Node == rm.tasks.Node
			fromSource := i.Source.Node == c.Node && i.Target.Node == rm.tasks.Node
			old, exists := s.Edges[i.ID]
			fromReceiver := op == "binding_cancel" && exists && i.Source.Node == rm.tasks.Node && i.Target.Node == c.Node && old.Submitted && old.SentNode == c.Node && old.SentGeneration == req.Generation
			if !fromCoordinator && !fromSource && !fromReceiver {
				return errors.New("relay: binding proposal is outside this direct connection")
			}
			req.ID = i.ID
			if exists {
				if op == "binding_cancel" {
					targetCaller := old.TargetRequested && fromSource && old.TargetGeneration == req.Generation
					if !fromReceiver && !targetCaller && (old.Origin != c.Node || old.OriginGeneration != req.Generation) {
						return errors.New("relay: conflicting request origin")
					}
					rm.cancelBindingEdge(&old, fromSource)
					if fromReceiver && old.State != "ready" {
						old.CancelPending = false
					}
					if old.CancelPending {
						old.CancelAttempts, old.Next = 0, time.Time{}
					}
					s.Edges[i.ID] = old
					return nil
				}
				if old.Origin == rm.tasks.Node && i.Coordinator == rm.tasks.Node && i.Target.Node == rm.tasks.Node && i.Source.Node == c.Node {
					if old.TargetGeneration != "" && old.TargetGeneration != req.Generation {
						return errors.New("relay: stale target request")
					}
					old.TargetRequested = true
					old.TargetGeneration = req.Generation
					s.Edges[i.ID] = old
					return nil
				}
				if old.Origin != c.Node || old.OriginGeneration != req.Generation {
					return errors.New("relay: conflicting request origin")
				}
				return nil
			}
			count := 0
			for _, e := range s.Edges {
				if e.Origin == c.Node && !managedEdgeTerminal(e.State) {
					count++
				}
			}
			if count >= 132 || len(s.Edges) >= 2048 {
				return errors.New("relay: pending request limit reached")
			}
			status := "pending"
			if op == "binding_cancel" {
				status = "cancelled"
			}
			s.Edges[i.ID] = relayManagedEdge{Intent: i, Origin: c.Node, OriginGeneration: req.Generation, State: status, Requested: time.Now()}
			return nil
		}
		e, exists := s.Edges[req.ID]
		targetCaller := e.TargetRequested && e.Intent.Source.Node == c.Node && e.Intent.Target.Node == rm.tasks.Node && e.TargetGeneration == req.Generation
		if !exists || !targetCaller && (e.Origin != c.Node || e.OriginGeneration != req.Generation) {
			return errors.New("relay: request unavailable")
		}
		if op == "binding_cancel" && !managedEdgeTerminal(e.State) {
			rm.cancelBindingEdge(&e, e.Intent.Source.Node == c.Node)
			s.Edges[req.ID] = e
		}
		if op == "binding_commit" && e.Intent.Source.Node == c.Node && e.Intent.Target.Node == rm.tasks.Node {
			mayFinish := !managedEdgeTerminal(e.State) || e.CancelPending && !e.GrantCleanupPending
			if mayFinish && rm.peers.CheckBindingExecution(c.Node, e.Intent.Source.Project, e.Intent.Target.Project, e.Intent.Preset, e.Intent.ID) == nil {
				e.State, e.TargetReady, e.CancelPending, e.Problem = "ready", true, false, ""
				s.Edges[req.ID] = e
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	edge := state.Edges[req.ID]
	visible := edge.State
	if op != "binding_cancel" && op != "binding_commit" && edge.Intent.Source.Node == c.Node && edge.Intent.Target.Node == rm.tasks.Node && edge.TargetReady && (visible == "ready" || !managedEdgeTerminal(visible)) {
		visible = "target_ready"
	}
	if edge.Intent.Source.Node == rm.tasks.Node && edge.SourceOwner == nil && !managedEdgeTerminal(visible) {
		visible = "pending"
	}
	if op != "binding_cancel" && op != "binding_commit" && edge.Intent.Source.Node == rm.tasks.Node && edge.CommitPending {
		visible = "pending"
	}
	return relayManagementReceipt{State: visible, SourceApproved: edge.SourceOwner != nil}, nil
}

func (rm *RelayManager) updateManagedEdge(id string, change func(*relayManagedEdge)) error {
	return rm.updateManagement(func(s *relayManagementState) error {
		e, ok := s.Edges[id]
		if !ok || managedEdgeTerminal(e.State) {
			return nil
		}
		change(&e)
		if managedEdgeTerminal(e.State) && e.State != "ready" {
			e.SourceCleanupPending = e.Intent.Source.Node == rm.tasks.Node
		}
		s.Edges[id] = e
		return nil
	})
}

func (rm *RelayManager) pollBindingEdges() {
	if !rm.managementPollMu.TryLock() {
		return
	}
	defer rm.managementPollMu.Unlock()
	rm.peersMu.Lock()
	ready := rm.peers != nil
	rm.peersMu.Unlock()
	if !ready {
		return
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	var ids []string
	for id := range state.Edges {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ctx, cancel := context.WithTimeout(rm.taskCtx, 8*time.Second)
	defer cancel()
	count := 0
	for _, id := range ids {
		e := state.Edges[id]
		if count >= 16 || ctx.Err() != nil {
			return
		}
		if e.GrantCleanupPending || e.SourceCleanupPending {
			count++
			_ = rm.cleanupBindingEffects(id)
			continue
		}
		if e.CommitPending && time.Now().After(e.Next) {
			count++
			rm.syncBindingCommit(ctx, e)
			continue
		}
		if e.CancelPending && e.CancelAttempts < 4 && time.Now().After(e.Next) {
			count++
			rm.syncBindingCancellation(ctx, e)
			continue
		}
		if e.State == "preview" || managedEdgeTerminal(e.State) {
			continue
		}
		if rm.recoverBindingEffect(&e) {
			count++
			_ = rm.applyManagedBinding(id, nil)
			continue
		}
		if !time.Now().Before(e.Intent.Expires) {
			_ = rm.updateManagedEdge(id, func(e *relayManagedEdge) {
				rm.cancelBindingEdge(e, false)
				if e.State != "ready" {
					e.State = "expired"
				}
			})
			continue
		}
		if time.Now().Before(e.Next) {
			continue
		}
		if count >= 16 || ctx.Err() != nil {
			return
		}
		count++
		problem := rm.advanceBindingEdge(ctx, e)
		if problem != nil {
			_ = rm.updateManagedEdge(id, func(e *relayManagedEdge) {
				e.Attempts++
				e.Problem = "waiting_for_authority_or_connection"
				if strings.Contains(problem.Error(), "direct") && strings.Contains(problem.Error(), "connection") {
					e.Problem = "needs_pairing"
				}
				e.Next = time.Now().Add(time.Second * time.Duration(1<<min(e.Attempts, 6)))
			})
		}
	}
}

func (rm *RelayManager) advanceBindingEdge(ctx context.Context, e relayManagedEdge) error {
	state, err := rm.managementSnapshot()
	if err != nil {
		return err
	}
	current, exists := state.Edges[e.Intent.ID]
	if !exists || current.State == "preview" || managedEdgeTerminal(current.State) {
		return nil
	}
	e = current
	i := e.Intent
	if e.Origin != rm.tasks.Node {
		peer, ok := rm.peers.Peer(e.Origin)
		if !ok || peer.Generation != e.OriginGeneration {
			return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) { rm.cancelBindingEdge(e, false) })
		}
	}
	// Older versions marked reuse checked even when the source workspace had
	// no active conversation. Revisit those pending offers after an upgrade.
	retryOffer := i.ReceiverOffered && i.Target.Node == rm.tasks.Node && e.SourceOwner == nil && e.Problem == "waiting_for_authority_or_connection"
	if i.Source.Node == rm.tasks.Node && (!e.ReuseChecked || retryOffer) {
		reused, reuseErr := rm.tryReuseBinding(ctx, e)
		if reuseErr != nil {
			return reuseErr
		}
		if reused {
			return nil
		}
	}
	if i.Source.Node == rm.tasks.Node && i.ReceiverOffered && e.SourceOwner == nil {
		if err := rm.acceptOfferedBindingSource(&e); err != nil {
			return err
		}
	}
	if i.Source.Node == rm.tasks.Node && e.SourceOwner != nil && rm.bindingSourceSnapshot(e) != e.SourceSnapshot {
		// An equivalent intent may have completed after this request's initial
		// reuse check. Reconcile it instead of asking both sides again.
		reused, err := rm.tryReuseBinding(ctx, e)
		if err != nil {
			return err
		}
		if reused {
			return nil
		}
	}
	if i.Source.Node != rm.tasks.Node && i.Target.Node == rm.tasks.Node && !e.TargetReady && (e.Origin != rm.tasks.Node || e.TargetRequested) {
		if e.TargetOwner == nil {
			return nil
		}
		if err := rm.applyManagedBinding(i.ID, nil); err != nil {
			return err
		}
		if e.Origin != rm.tasks.Node {
			return nil
		}
	}
	if i.Target.Node == rm.tasks.Node && i.Source.Node != rm.tasks.Node && e.Origin != rm.tasks.Node {
		return nil
	}
	if i.Source.Node != rm.tasks.Node {
		return rm.advanceRemoteBinding(ctx, e, i.Source.Node)
	}
	if e.SourceOwner == nil {
		return nil
	}
	if err := rm.authorizeManagementRoute(*e.SourceOwner); err != nil {
		return err
	}
	if i.Target.Node == rm.tasks.Node {
		if e.TargetOwner == nil {
			return nil
		}
		return rm.applyManagedBinding(i.ID, nil)
	}
	peer, ok := rm.peers.Peer(i.Target.Node)
	if !ok || peer.Paused {
		return errors.New("relay: direct connection required")
	}
	if !e.Submitted {
		binding, err := rm.resolveManagedBinding(ctx, e, "")
		if err == nil {
			return rm.applyManagedBinding(i.ID, &binding)
		}
	}
	var receipt relayManagementReceipt
	wire := relayManagementWire{Generation: peer.Generation, ID: i.ID, Intent: i}
	op := "binding_propose"
	if err := rm.prepareBindingSend(i.ID, peer); err != nil {
		return err
	}
	if err := rm.peers.Call(ctx, peer.Node, op, wire, &receipt); err != nil {
		return err
	}
	if receipt.State == "target_ready" {
		binding, err := rm.resolveManagedBinding(ctx, e, i.ID)
		if err != nil {
			return err
		}
		return rm.applyManagedBinding(i.ID, &binding)
	}
	return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) {
		e.Submitted = true
		e.Problem = ""
		e.Next = time.Now().Add(3 * time.Second)
		if managedEdgeTerminal(receipt.State) {
			if receipt.State != "ready" {
				rm.cancelBindingEdge(e, false)
			}
			if e.State != "ready" || receipt.State == "ready" {
				e.State = receipt.State
			}
		} else {
			e.State = "target_approval"
		}
	})
}

func (rm *RelayManager) advanceRemoteBinding(ctx context.Context, e relayManagedEdge, node string) error {
	peer, ok := rm.peers.Peer(node)
	if !ok || peer.Paused {
		return errors.New("relay: direct source connection required")
	}
	var receipt relayManagementReceipt
	op := "binding_propose"
	wire := relayManagementWire{Generation: peer.Generation, ID: e.Intent.ID, Intent: e.Intent}
	if err := rm.prepareBindingSend(e.Intent.ID, peer); err != nil {
		return err
	}
	if err := rm.peers.Call(ctx, node, op, wire, &receipt); err != nil {
		return err
	}
	return rm.updateManagedEdge(e.Intent.ID, func(e *relayManagedEdge) {
		e.Submitted = true
		e.Problem = ""
		e.Next = time.Now().Add(3 * time.Second)
		if managedEdgeTerminal(receipt.State) {
			if receipt.State != "ready" {
				rm.cancelBindingEdge(e, false)
			}
			if e.State != "ready" || receipt.State == "ready" {
				e.State = receipt.State
			}
		} else {
			e.State = "pending"
		}
	})
}

func (rm *RelayManager) syncBindingCancellation(ctx context.Context, e relayManagedEdge) {
	node := e.SentNode
	peer, ok := rm.peers.Peer(node)
	var receipt relayManagementReceipt
	err := errors.New("relay: cancellation destination unavailable")
	if ok && peer.Generation != e.SentGeneration {
		err = nil // Old connection cannot mutate a later pairing generation.
	} else if ok && !peer.Paused && node != rm.tasks.Node {
		err = rm.peers.Call(ctx, node, "binding_cancel", relayManagementWire{Generation: e.SentGeneration, ID: e.Intent.ID, Intent: e.Intent}, &receipt)
	}
	_ = rm.updateManagement(func(s *relayManagementState) error {
		current, ok := s.Edges[e.Intent.ID]
		if !ok || !current.CancelPending {
			return nil
		}
		current.CancelAttempts++
		confirmed := err == nil && (managedEdgeTerminal(receipt.State) || ok && peer.Generation != e.SentGeneration)
		current.CancelPending = !confirmed
		if confirmed && receipt.State == "ready" {
			if current.Intent.Target.Node == rm.tasks.Node && rm.peers.CheckBindingExecution(current.Intent.Source.Node, current.Intent.Source.Project, current.Intent.Target.Project, current.Intent.Preset, current.Intent.ID) != nil {
				// A receiver which already lost its grant cannot acknowledge ready.
				s.Edges[e.Intent.ID] = current
				return nil
			}
			current.State = "ready"
			current.GrantCleanupPending = false
		} else if confirmed {
			current.GrantCleanupPending = current.Intent.Target.Node == rm.tasks.Node && current.Intent.Source.Node != rm.tasks.Node
		}
		if !confirmed {
			current.Problem = "cancellation_unconfirmed"
		} else {
			current.Problem = ""
		}
		current.Next = time.Now().Add(time.Duration(1<<min(current.CancelAttempts, 6)) * time.Second)
		s.Edges[e.Intent.ID] = current
		return nil
	})
}

// A fresh authenticated connection starts another bounded reconciliation round.
// Exhausted offline attempts remain durable; they never imply cancellation.
func (rm *RelayManager) resumeBindingReconciliation(node string) error {
	return rm.updateManagement(func(s *relayManagementState) error {
		for id, e := range s.Edges {
			if e.SentNode == node && (e.CancelPending || e.CommitPending) {
				e.CancelAttempts, e.Next = 0, time.Time{}
				s.Edges[id] = e
			}
		}
		return nil
	})
}

func (rm *RelayManager) retryBindingBatch(id string, owner relaypeer.Owner) error {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	return rm.updateManagement(func(s *relayManagementState) error {
		batch, ok := s.Batches[id]
		if !ok || batch.Owner != owner {
			return errors.New("relay: batch owner mismatch")
		}
		for _, edgeID := range batch.Edges {
			e := s.Edges[edgeID]
			if e.CancelPending || e.CommitPending || e.GrantCleanupPending || e.SourceCleanupPending {
				e.CancelAttempts, e.Next = 0, time.Time{}
				s.Edges[edgeID] = e
			}
		}
		return nil
	})
}

func (r relayProjectRef) String() string { return fmt.Sprintf("%s@%s", r.Project, r.Node) }
