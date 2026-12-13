package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (rm *RelayManager) bindingSourceSnapshot(e relayManagedEdge) string {
	if e.SourceOwner == nil {
		return ""
	}
	key := relaySourceKey(e.SourceOwner.Project, e.SourceOwner.Session)
	var binding any
	if e.Intent.Target.Node == rm.tasks.Node {
		project := rm.localProject(e.Intent.Target.Project)
		rm.mu.RLock()
		if b, ok := rm.live.Links[key][project]; ok {
			binding = b
		}
		rm.mu.RUnlock()
	} else {
		rm.peersMu.Lock()
		for _, b := range rm.remote.Bindings[key] {
			if b.Node == e.Intent.Target.Node && b.Project == e.Intent.Target.Project {
				binding = b
				break
			}
		}
		rm.peersMu.Unlock()
	}
	return bindingValueSnapshot(binding)
}

func bindingValueSnapshot(binding any) string {
	b, _ := json.Marshal(binding)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// The binding carries the intent ID, so recovery can recognize a committed
// effect even if the following management-journal write failed.
func (rm *RelayManager) recoverBindingEffect(e *relayManagedEdge) bool {
	if e.State == "preview" || managedEdgeTerminal(e.State) || e.SourceOwner == nil || e.Intent.Source.Node != rm.tasks.Node {
		return false
	}
	key := relaySourceKey(e.SourceOwner.Project, e.SourceOwner.Session)
	if e.Intent.Target.Node == rm.tasks.Node {
		project := rm.localProject(e.Intent.Target.Project)
		rm.mu.RLock()
		defer rm.mu.RUnlock()
		if rm.live.Links[key][project].BindingID != e.Intent.ID {
			return false
		}
		e.State, e.Problem = "ready", ""
		return true
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	for _, b := range rm.remote.Bindings[key] {
		if b.Node == e.Intent.Target.Node && b.Project == e.Intent.Target.Project && b.ManagedID == e.Intent.ID {
			e.State, e.Problem = "ready", ""
			e.CommitPending = b.BindingID == e.Intent.ID
			e.Next = time.Time{}
			return true
		}
	}
	return false
}

func (rm *RelayManager) cancelBindingEdge(e *relayManagedEdge, sourceConfirmed bool) {
	if managedEdgeTerminal(e.State) {
		if sourceConfirmed && e.State != "ready" && e.CancelPending && e.Intent.Target.Node == rm.tasks.Node {
			e.CancelPending, e.GrantCleanupPending, e.Problem = false, true, ""
		}
		return
	}
	if rm.recoverBindingEffect(e) {
		return
	}
	e.State, e.CancelPending, e.Next = "cancelled", e.Submitted, time.Time{}
	e.GrantCleanupPending = e.Intent.Target.Node == rm.tasks.Node && e.Intent.Source.Node != rm.tasks.Node
	if e.GrantCleanupPending {
		e.CancelPending = false
		// Every receiver must resolve a possibly committed source effect, even
		// when its grant write succeeded but TargetReady was never journaled.
		if !sourceConfirmed && (e.TargetPeerGeneration != "" || e.Submitted) {
			e.GrantCleanupPending, e.CancelPending = false, true
			e.SentNode = e.Intent.Source.Node
			if e.TargetPeerGeneration != "" {
				e.SentGeneration = e.TargetPeerGeneration
			}
		}
	}
	if e.CancelPending {
		e.Problem = "cancellation_unconfirmed"
	}
}

// Cleanup is journaled and serialized with commit/cancel transitions. It can
// retry either store after a crash without deleting another intent's binding.
func (rm *RelayManager) cleanupBindingEffects(id string) error {
	return rm.updateManagement(func(s *relayManagementState) error {
		e, ok := s.Edges[id]
		if !ok || e.State == "ready" {
			return nil
		}
		if e.GrantCleanupPending {
			if err := rm.peers.RemoveBindingGrant(e.Intent.Source.Node, e.TargetPeerGeneration, id); err != nil {
				return err
			}
			e.GrantCleanupPending, e.TargetReady = false, false
		}
		if e.SourceCleanupPending {
			if err := rm.removeManagedSourceBinding(e); err != nil {
				return err
			}
			e.SourceCleanupPending = false
		}
		s.Edges[id] = e
		return nil
	})
}

func (rm *RelayManager) removeManagedSourceBinding(e relayManagedEdge) error {
	if e.SourceOwner == nil || e.Intent.Source.Node != rm.tasks.Node {
		return nil
	}
	key := relaySourceKey(e.SourceOwner.Project, e.SourceOwner.Session)
	if e.Intent.Target.Node == rm.tasks.Node {
		return rm.updateLive(func(s *relayLiveState) error {
			for project, b := range s.Links[key] {
				if b.BindingID == e.Intent.ID {
					delete(s.Links[key], project)
				}
			}
			return nil
		})
	}
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	changed := false
	for name, b := range next.Bindings[key] {
		if b.Node == e.Intent.Target.Node && b.Project == e.Intent.Target.Project && b.ManagedID == e.Intent.ID {
			delete(next.Bindings[key], name)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return rm.saveRemoteLocked(next)
}

func (rm *RelayManager) prepareBindingSend(id string, peer relaypeer.Peer) error {
	return rm.updateManagement(func(s *relayManagementState) error {
		e, ok := s.Edges[id]
		if !ok || managedEdgeTerminal(e.State) || e.State == "preview" || !time.Now().Before(e.Intent.Expires) {
			return errors.New("relay: binding request no longer active")
		}
		if e.Submitted && (e.SentNode != peer.Node || e.SentGeneration != peer.Generation) {
			return errors.New("relay: binding destination generation changed")
		}
		current, exists := rm.peers.Peer(peer.Node)
		if !exists || current.Paused || current.Generation != peer.Generation {
			return errors.New("relay: binding connection changed")
		}
		e.Submitted, e.SentNode, e.SentGeneration = true, peer.Node, peer.Generation
		s.Edges[id] = e
		return nil
	})
}

func (rm *RelayManager) resolveManagedBinding(ctx context.Context, e relayManagedEdge, grant string) (remoteBinding, error) {
	i := e.Intent
	if e.SourceOwner == nil {
		return remoteBinding{}, errors.New("relay: source approval required")
	}
	peer, ok := rm.peers.Peer(i.Target.Node)
	if !ok || peer.Paused {
		return remoteBinding{}, errors.New("relay: direct connection required")
	}
	var desc remoteDescription
	wire := relayWireRequest{Source: i.Source.Project, Target: i.Target.Project, Preset: i.Preset, BindingID: grant}
	if err := rm.peers.Call(ctx, peer.Node, "execution_check", wire, &desc); err != nil {
		return remoteBinding{}, err
	}
	if desc.Node != i.Target.Node || desc.Project != i.Target.Project || desc.Inbox == "" {
		return remoteBinding{}, errors.New("relay: receiver identity or inbox changed")
	}
	return remoteBinding{ManagedID: i.ID, BindingID: grant, PeerGeneration: peer.Generation, SourceProject: i.Source.Project, Node: peer.Node, Project: i.Target.Project, Inbox: desc.Inbox,
		Source: relayInbox{Platform: e.SourceOwner.Platform, SessionKey: e.SourceOwner.Session, UserID: e.SourceOwner.User}, Preset: i.Preset}, nil
}

// No network call occurs while the journal mutex is held. Cancellation and
// local application share this lock; all authority is rechecked from live state.
func (rm *RelayManager) applyManagedBinding(id string, remote *remoteBinding) error {
	return rm.updateManagement(func(s *relayManagementState) error {
		e, ok := s.Edges[id]
		if !ok || e.State == "preview" || managedEdgeTerminal(e.State) {
			return nil
		}
		if rm.recoverBindingEffect(&e) {
			s.Edges[id] = e
			return nil
		}
		if !time.Now().Before(e.Intent.Expires) {
			return errors.New("relay: binding request expired")
		}
		if e.Origin != rm.tasks.Node {
			p, paired := rm.peers.Peer(e.Origin)
			if !paired || p.Paused || p.Generation != e.OriginGeneration {
				return errors.New("relay: origin connection changed")
			}
		}
		i := e.Intent
		if i.Target.Node == rm.tasks.Node {
			if e.TargetOwner == nil {
				return errors.New("relay: receiver approval required")
			}
			if err := rm.authorizeManagementRoute(*e.TargetOwner); err != nil {
				return err
			}
			rm.mu.RLock()
			target := rm.engines[e.TargetOwner.Project]
			inbox := rm.live.Inboxes[e.TargetOwner.Project]
			rm.mu.RUnlock()
			if inbox != e.TargetInbox || !slices.Contains(relayExecutionPresets(target.agent), i.Preset) {
				return errors.New("relay: receiver inbox or execution boundary changed")
			}
			if i.Source.Node != rm.tasks.Node {
				scope := relaypeer.Scope{BindingID: i.ID, Source: i.Source.Project, Target: i.Target.Project, Operations: []string{"submit", "query", "stop", "input", "artifact"}, Preset: i.Preset}
				if err := rm.peers.InstallBindingGrant(i.Source.Node, e.TargetPeerGeneration, e.TargetPermissionVersion, scope, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(*e.TargetOwner, scopes, false) }); err != nil {
					return err
				}
				e.TargetReady, e.Problem = true, ""
				s.Edges[id] = e
				return nil
			}
		}
		if e.SourceOwner == nil {
			return errors.New("relay: source approval required")
		}
		if err := rm.authorizeManagementRoute(*e.SourceOwner); err != nil {
			return err
		}
		if rm.bindingSourceSnapshot(e) != e.SourceSnapshot {
			return errors.New("relay: source binding changed; review the current selection")
		}
		source := relayInbox{Platform: e.SourceOwner.Platform, SessionKey: e.SourceOwner.Session, UserID: e.SourceOwner.User}
		if i.ReceiverOffered {
			rm.mu.RLock()
			inbox := rm.live.Inboxes[e.SourceOwner.Project]
			rm.mu.RUnlock()
			if inbox != source {
				return errors.New("relay: source inbox changed after receiver offer")
			}
		}
		if i.Target.Node == rm.tasks.Node {
			if err := rm.updateLive(func(live *relayLiveState) error {
				if live.Inboxes[e.TargetOwner.Project] != e.TargetInbox {
					return errors.New("relay: target inbox changed")
				}
				key := relaySourceKey(e.SourceOwner.Project, source.SessionKey)
				var previous any
				if current, ok := live.Links[key][e.TargetOwner.Project]; ok {
					previous = current
				}
				if bindingValueSnapshot(previous) != e.SourceSnapshot {
					return errors.New("relay: source binding changed")
				}
				if live.Links[key] == nil {
					live.Links[key] = map[string]relayLiveLink{}
				}
				old := live.Links[key][e.TargetOwner.Project]
				live.Links[key][e.TargetOwner.Project] = relayLiveLink{BindingID: i.ID, Source: source, Target: e.TargetInbox, Preset: i.Preset, Disabled: old.Disabled, DeniedOperations: old.DeniedOperations}
				return nil
			}); err != nil {
				return err
			}
		} else {
			if remote == nil || remote.ManagedID != i.ID || remote.Source != source {
				return errors.New("relay: resolved binding required")
			}
			peer, ok := rm.peers.Peer(remote.Node)
			if !ok || peer.Paused || peer.Generation != remote.PeerGeneration {
				return errors.New("relay: receiver connection changed")
			}
			rm.peersMu.Lock()
			next := rm.copyRemoteLocked()
			key := relaySourceKey(e.SourceOwner.Project, source.SessionKey)
			var previous any
			for _, current := range next.Bindings[key] {
				if current.Node == i.Target.Node && current.Project == i.Target.Project {
					previous = current
					break
				}
			}
			if bindingValueSnapshot(previous) != e.SourceSnapshot {
				rm.peersMu.Unlock()
				return errors.New("relay: source binding changed")
			}
			if next.Bindings[key] == nil {
				next.Bindings[key] = map[string]remoteBinding{}
			}
			for name, b := range next.Bindings[key] {
				if b.Node == i.Target.Node && b.Project == i.Target.Project {
					remote.Disabled, remote.DeniedOperations = b.Disabled, b.DeniedOperations
					delete(next.Bindings[key], name)
				}
			}
			next.Bindings[key][i.Target.Project+"@"+peer.Node] = *remote
			err := rm.saveRemoteLocked(next)
			rm.peersMu.Unlock()
			if err != nil {
				return err
			}
		}
		e.State, e.Problem = "ready", ""
		e.CommitPending = remote != nil && remote.BindingID != ""
		e.Next = time.Time{}
		s.Edges[id] = e
		return nil
	})
}

func (rm *RelayManager) syncBindingCommit(ctx context.Context, edge relayManagedEdge) {
	i := edge.Intent
	peer, ok := rm.peers.Peer(i.Target.Node)
	err := errors.New("relay: receiver unavailable")
	var receipt relayManagementReceipt
	if ok && !peer.Paused && peer.Generation == edge.SentGeneration {
		err = rm.peers.Call(ctx, peer.Node, "binding_commit", relayManagementWire{ID: i.ID, Generation: peer.Generation}, &receipt)
	}
	_ = rm.updateManagement(func(s *relayManagementState) error {
		e := s.Edges[i.ID]
		if !e.CommitPending {
			return nil
		}
		if err == nil && managedEdgeTerminal(receipt.State) {
			e.CommitPending = false
			e.State = receipt.State
			e.SourceCleanupPending = receipt.State != "ready"
		} else if ok && peer.Generation != edge.SentGeneration {
			e.CommitPending, e.State = false, "unpaired"
			e.SourceCleanupPending = true
		} else {
			e.Next = time.Now().Add(30 * time.Second)
		}
		s.Edges[i.ID] = e
		return nil
	})
}
