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
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const relayBatchProjectLimit = 12

type relayProjectRef struct {
	Node    string `json:"node"`
	Project string `json:"project"`
}

func (r relayProjectRef) key() string { return r.Node + "\n" + r.Project }

type relayBindingIntent struct {
	ID          string          `json:"id"`
	Batch       string          `json:"batch"`
	Coordinator string          `json:"coordinator"`
	Source      relayProjectRef `json:"source"`
	Target      relayProjectRef `json:"target"`
	Preset      string          `json:"preset"`
	Expires     time.Time       `json:"expires"`
}

type relayManagedEdge struct {
	Intent           relayBindingIntent
	Origin           string
	OriginGeneration string
	State            string
	SourceOwner      *relaypeer.Owner
	TargetOwner      *relaypeer.Owner
	TargetInbox      relayInbox
	TargetRequested  bool
	TargetGeneration string
	TargetReady      bool
	CancelPending    bool
	CancelAttempts   int
	Submitted        bool
	Notified         bool
	Attempts         int
	Next             time.Time
	Problem          string
}

type relayBindingBatch struct {
	ID      string
	Owner   relaypeer.Owner
	Members []relayProjectRef
	Edges   []string
	Mode    string
	Preset  string
	State   string
	Created time.Time
}

type relaySelectionDraft struct {
	ID       string
	Owner    relaypeer.Owner
	Revision int
	Node     string
	Page     int
	Search   string
	Selected []relayProjectRef
	Offered  []relayProjectRef
	Mode     string
	Preset   string
	Updated  time.Time
}

type relayManagementState struct {
	Version int
	Batches map[string]relayBindingBatch
	Edges   map[string]relayManagedEdge
	Drafts  map[string]relaySelectionDraft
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
	if len(members) < 2 || len(members) > relayBatchProjectLimit {
		return nil, errors.New("relay: select 2-12 projects including the current project")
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

func (rm *RelayManager) createBindingBatch(owner relaypeer.Owner, selected []relayProjectRef, mode, preset string) (relayBindingBatch, error) {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return relayBindingBatch{}, err
	}
	if preset != RelayReadOnly && preset != RelayWorkspace && preset != RelayFullAccess {
		return relayBindingBatch{}, errors.New("relay: choose an execution preset")
	}
	project, err := rm.externalProject(owner.Project)
	if err != nil {
		return relayBindingBatch{}, err
	}
	members := append([]relayProjectRef{{Node: rm.tasks.Node, Project: project}}, selected...)
	edges, err := relayBindingEdges(members, mode)
	if err != nil {
		return relayBindingBatch{}, err
	}
	batch := relayBindingBatch{ID: relaytask.NewID(), Owner: owner, Members: members, Mode: mode, Preset: preset, State: "preview", Created: time.Now()}
	err = rm.updateManagement(func(s *relayManagementState) error {
		if len(s.Batches) >= 256 || len(s.Edges)+len(edges) > 2048 {
			return errors.New("relay: management history limit reached")
		}
		for _, pair := range edges {
			i := relayBindingIntent{Batch: batch.ID, Coordinator: rm.tasks.Node, Source: pair[0], Target: pair[1], Preset: preset, Expires: batch.Created.Add(24 * time.Hour)}
			i.ID = bindingIntentID(i)
			batch.Edges = append(batch.Edges, i.ID)
			s.Edges[i.ID] = relayManagedEdge{Intent: i, Origin: rm.tasks.Node, State: "preview"}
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
			b.State = "pending"
		}
		for _, id := range b.Edges {
			e := s.Edges[id]
			if managedEdgeTerminal(e.State) {
				continue
			}
			if cancel {
				e.State = "cancelled"
				e.CancelPending = e.Submitted
				e.Next = time.Time{}
			} else if e.State == "preview" {
				e.State = "source_approval"
				if e.Intent.Source.Node == rm.tasks.Node && rm.localProject(e.Intent.Source.Project) == owner.Project {
					copy := owner
					e.SourceOwner = &copy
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
	var inbox relayInbox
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
	}
	return rm.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[id]
		if managedEdgeTerminal(e.State) {
			return nil
		}
		if !approve {
			e.State = "rejected"
		} else {
			copy := owner
			if isSource {
				e.SourceOwner = &copy
			}
			if isTarget {
				e.TargetOwner = &copy
				e.TargetInbox = inbox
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
		if op == "binding_propose" {
			i := req.Intent
			if i.ID != bindingIntentID(i) || i.Source == i.Target || !relaypeer.ValidAlias(i.Source.Project) || !relaypeer.ValidAlias(i.Target.Project) || !time.Now().Before(i.Expires) || i.Expires.After(time.Now().Add(25*time.Hour)) || !slices.Contains([]string{RelayReadOnly, RelayWorkspace, RelayFullAccess}, i.Preset) {
				return errors.New("relay: invalid binding proposal")
			}
			fromCoordinator := i.Coordinator == c.Node && i.Source.Node == rm.tasks.Node
			fromSource := i.Source.Node == c.Node && i.Target.Node == rm.tasks.Node
			if !fromCoordinator && !fromSource {
				return errors.New("relay: binding proposal is outside this direct connection")
			}
			req.ID = i.ID
			if old, exists := s.Edges[i.ID]; exists {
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
			s.Edges[i.ID] = relayManagedEdge{Intent: i, Origin: c.Node, OriginGeneration: req.Generation, State: "pending"}
			return nil
		}
		e, exists := s.Edges[req.ID]
		targetCaller := e.TargetRequested && e.Intent.Source.Node == c.Node && e.Intent.Target.Node == rm.tasks.Node && e.TargetGeneration == req.Generation
		if !exists || !targetCaller && (e.Origin != c.Node || e.OriginGeneration != req.Generation) {
			return errors.New("relay: request unavailable")
		}
		if op == "binding_cancel" && !managedEdgeTerminal(e.State) {
			e.State = "cancelled"
			e.CancelPending = e.Submitted && !targetCaller
			e.Next = time.Time{}
			s.Edges[req.ID] = e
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
	if edge.TargetRequested && edge.Intent.Source.Node == c.Node && edge.Intent.Target.Node == rm.tasks.Node && edge.TargetReady {
		visible = "ready"
	}
	if edge.Intent.Source.Node == rm.tasks.Node && edge.SourceOwner == nil && !managedEdgeTerminal(visible) {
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
		s.Edges[id] = e
		return nil
	})
}

func (rm *RelayManager) pollBindingEdges() {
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
		if e.CancelPending && time.Now().After(e.Next) {
			rm.syncBindingCancellation(ctx, e)
			continue
		}
		if e.State == "preview" || managedEdgeTerminal(e.State) || time.Now().Before(e.Next) {
			continue
		}
		if !time.Now().Before(e.Intent.Expires) {
			_ = rm.updateManagedEdge(id, func(e *relayManagedEdge) { e.State = "expired" })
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
				e.Next = time.Now().Add(time.Second * time.Duration(1<<min(e.Attempts, 6)))
			})
		}
	}
}

func (rm *RelayManager) advanceBindingEdge(ctx context.Context, e relayManagedEdge) error {
	i := e.Intent
	if e.Origin != rm.tasks.Node {
		peer, ok := rm.peers.Peer(e.Origin)
		if !ok || peer.Generation != e.OriginGeneration {
			return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) { e.State = "cancelled" })
		}
	}
	if i.Source.Node != rm.tasks.Node && i.Target.Node == rm.tasks.Node && (e.Origin != rm.tasks.Node || e.TargetRequested && !e.TargetReady) {
		if e.TargetOwner == nil {
			return nil
		}
		if err := rm.authorizeLocalProject(e.TargetOwner.Platform, e.TargetOwner.User, e.TargetOwner.Project); err != nil {
			return err
		}
		scope := relaypeer.Scope{Source: i.Source.Project, Target: i.Target.Project, Operations: []string{"submit", "query", "stop", "input", "artifact"}, Preset: i.Preset}
		if err := rm.peers.EditGrants(i.Source.Node, []relaypeer.Scope{scope}, false, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(*e.TargetOwner, scopes, false) }); err != nil {
			return err
		}
		if err := rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) {
			e.TargetReady = true
			if e.Origin != rm.tasks.Node {
				e.State = "ready"
			}
			e.Problem = ""
		}); err != nil {
			return err
		}
		if e.Origin != rm.tasks.Node {
			return nil
		}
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
	source := relayInbox{Platform: e.SourceOwner.Platform, SessionKey: e.SourceOwner.Session, UserID: e.SourceOwner.User}
	if i.Target.Node == rm.tasks.Node {
		if e.TargetOwner == nil {
			return nil
		}
		if err := rm.authorizeLocalProject(e.TargetOwner.Platform, e.TargetOwner.User, e.TargetOwner.Project); err != nil {
			return err
		}
		err := rm.updateLive(func(s *relayLiveState) error {
			if s.Inboxes[e.TargetOwner.Project] != e.TargetInbox {
				return errors.New("relay: target inbox changed")
			}
			key := relaySourceKey(e.SourceOwner.Project, source.SessionKey)
			if s.Links[key] == nil {
				s.Links[key] = map[string]relayLiveLink{}
			}
			s.Links[key][e.TargetOwner.Project] = relayLiveLink{Source: source, Target: e.TargetInbox, Preset: i.Preset}
			return nil
		})
		if err != nil {
			return err
		}
		return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) { e.State = "ready"; e.Problem = "" })
	}
	peer, ok := rm.peers.Peer(i.Target.Node)
	if !ok || peer.Paused {
		return errors.New("relay: direct connection required")
	}
	address := i.Target.Project + "@" + peer.Alias
	if !e.Submitted {
		if err := rm.bindRemotePreset(ctx, e.SourceOwner.Project, source, address, i.Preset); err == nil {
			return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) { e.State = "ready"; e.Problem = "" })
		}
	}
	var receipt relayManagementReceipt
	wire := relayManagementWire{Generation: peer.Generation, ID: i.ID, Intent: i}
	op := "binding_status"
	if !e.Submitted {
		op = "binding_propose"
	}
	if err := rm.peers.Call(ctx, peer.Node, op, wire, &receipt); err != nil {
		return err
	}
	if receipt.State == "ready" {
		if err := rm.bindRemotePreset(ctx, e.SourceOwner.Project, source, address, i.Preset); err != nil {
			return err
		}
	}
	return rm.updateManagedEdge(i.ID, func(e *relayManagedEdge) {
		e.Submitted = true
		e.Problem = ""
		e.Next = time.Now().Add(3 * time.Second)
		if managedEdgeTerminal(receipt.State) {
			e.State = receipt.State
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
	op := "binding_status"
	if !e.Submitted {
		op = "binding_propose"
	}
	wire := relayManagementWire{Generation: peer.Generation, ID: e.Intent.ID, Intent: e.Intent}
	if err := rm.peers.Call(ctx, node, op, wire, &receipt); err != nil {
		return err
	}
	return rm.updateManagedEdge(e.Intent.ID, func(e *relayManagedEdge) {
		e.Submitted = true
		e.Problem = ""
		e.Next = time.Now().Add(3 * time.Second)
		if managedEdgeTerminal(receipt.State) {
			e.State = receipt.State
		} else {
			e.State = "pending"
		}
	})
}

func (rm *RelayManager) syncBindingCancellation(ctx context.Context, e relayManagedEdge) {
	node := e.Intent.Source.Node
	if node == rm.tasks.Node {
		node = e.Intent.Target.Node
	}
	peer, ok := rm.peers.Peer(node)
	var err error
	if ok && node != rm.tasks.Node {
		err = rm.peers.Call(ctx, node, "binding_cancel", relayManagementWire{Generation: peer.Generation, ID: e.Intent.ID}, nil)
	}
	_ = rm.updateManagement(func(s *relayManagementState) error {
		current, ok := s.Edges[e.Intent.ID]
		if !ok || !current.CancelPending {
			return nil
		}
		current.CancelAttempts++
		current.CancelPending = err != nil && current.CancelAttempts < 4
		current.Next = time.Now().Add(time.Duration(1<<current.CancelAttempts) * time.Second)
		s.Edges[e.Intent.ID] = current
		return nil
	})
}

func (r relayProjectRef) String() string { return fmt.Sprintf("%s@%s", r.Project, r.Node) }
