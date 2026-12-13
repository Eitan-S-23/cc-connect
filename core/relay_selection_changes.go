package core

import (
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayBindingRemoval struct {
	Target  relayProjectRef
	Key     string
	Local   *relayLiveLink
	Remote  *remoteBinding
	Applied bool
}

func (rm *RelayManager) selectionBindings(owner relaypeer.Owner) []relayBindingRemoval {
	key := relaySourceKey(owner.Project, owner.Session)
	var result []relayBindingRemoval
	rm.mu.RLock()
	for name, binding := range rm.live.Links[key] {
		copy := binding
		result = append(result, relayBindingRemoval{Key: name, Local: &copy, Target: relayProjectRef{Node: rm.tasks.Node, Project: name}})
	}
	rm.mu.RUnlock()
	for i := range result {
		if alias, err := rm.externalProject(result[i].Key); err == nil {
			result[i].Target.Project = alias
		}
	}
	rm.peersMu.Lock()
	for name, binding := range rm.remote.Bindings[key] {
		copy := binding
		result = append(result, relayBindingRemoval{Key: name, Remote: &copy, Target: relayProjectRef{Node: binding.Node, Project: binding.Project}})
	}
	rm.peersMu.Unlock()
	sort.Slice(result, func(i, j int) bool { return result[i].Target.key() < result[j].Target.key() })
	return result
}

func (rm *RelayManager) selectionPresets(d relaySelectionDraft) []string {
	presets := []string{RelayReadOnly, RelayWorkspace, RelayFullAccess}
	selected := d.Selected
	if len(selected) == 0 {
		return presets
	}
	self, err := rm.externalProject(d.Owner.Project)
	if err != nil {
		return nil
	}
	owner := relayProjectRef{Node: rm.tasks.Node, Project: self}
	edges, err := relayBindingEdges(append([]relayProjectRef{owner}, selected...), d.Mode)
	if err != nil {
		return nil
	}
	for _, pair := range selectionNewEdges(selectionRequestedEdges(d, owner, edges), owner, d.Initial) {
		ref := pair[1]
		supported := d.Capabilities[ref.key()]
		if ref.Node == rm.tasks.Node {
			project := rm.localProject(ref.Project)
			rm.mu.RLock()
			e := rm.engines[project]
			rm.mu.RUnlock()
			if e != nil {
				supported = relayExecutionPresets(e.agent)
			}
		}
		if d.Mode == "both" && ref == owner && d.ReversePreset != "" {
			if !slices.Contains(supported, d.ReversePreset) {
				return nil
			}
			continue
		}
		presets = slices.DeleteFunc(presets, func(preset string) bool { return !slices.Contains(supported, preset) })
	}
	return presets
}

func selectionRequestedEdges(d relaySelectionDraft, owner relayProjectRef, edges [][2]relayProjectRef) [][2]relayProjectRef {
	if d.Existing == "complete" {
		return edges
	}
	oldMember := func(ref relayProjectRef) bool {
		return ref == owner || slices.ContainsFunc(d.Initial, func(old relayBindingRemoval) bool { return old.Target == ref })
	}
	return slices.DeleteFunc(edges, func(pair [2]relayProjectRef) bool { return oldMember(pair[0]) && oldMember(pair[1]) })
}

// Only the owner's existing outgoing relationships can be retained here. In a
// mesh, reverse and third-party relationships still require their own approval.
func selectionNewEdges(edges [][2]relayProjectRef, owner relayProjectRef, retained []relayBindingRemoval) [][2]relayProjectRef {
	return slices.DeleteFunc(edges, func(pair [2]relayProjectRef) bool {
		return pair[0] == owner && slices.ContainsFunc(retained, func(item relayBindingRemoval) bool { return item.Target == pair[1] })
	})
}

func (rm *RelayManager) validateRetainedBindings(batch relayBindingBatch) error {
	current := rm.selectionBindings(batch.Owner)
	for _, item := range batch.Retained {
		if !slices.ContainsFunc(current, func(now relayBindingRemoval) bool {
			return now.Key == item.Key && now.Target == item.Target &&
				(now.Local != nil && item.Local != nil && *now.Local == *item.Local ||
					now.Remote != nil && item.Remote != nil && *now.Remote == *item.Remote)
		}) {
			return errors.New("relay: retained binding changed; reopen project selection")
		}
	}
	return nil
}

func (rm *RelayManager) createSelectionBatch(d relaySelectionDraft) (relayBindingBatch, error) {
	if err := rm.authorizeManagementRoute(d.Owner); err != nil {
		return relayBindingBatch{}, err
	}
	var removals, retained []relayBindingRemoval
	for _, initial := range d.Initial {
		if !slices.Contains(d.Selected, initial.Target) || d.Preset == "blocked" && slices.Contains(d.Selected, initial.Target) {
			removals = append(removals, initial)
		} else {
			retained = append(retained, initial)
		}
	}
	var batch relayBindingBatch
	var err error
	if len(d.Selected) > 0 && d.Preset != "blocked" {
		presets := rm.selectionPresets(d)
		if d.Preset == "auto" && len(presets) > 0 {
			d.Preset = presets[0]
		}
		if !slices.Contains(presets, d.Preset) {
			return batch, errors.New("relay: selected execution preset is unavailable")
		}
		return rm.createBindingBatchRetaining(d.Owner, d.Selected, d.Mode, d.Preset, retained, removals, &d)
	} else {
		if len(removals) == 0 {
			return batch, errors.New("relay: no binding changes selected")
		}
		batch = relayBindingBatch{ID: relaytask.NewID(), Owner: d.Owner, Mode: d.Mode, Preset: d.Preset, State: "preview", Created: time.Now()}
	}
	batch.Removals = removals
	err = rm.updateManagement(func(s *relayManagementState) error {
		if len(s.Batches) >= 256 {
			return errors.New("relay: management history limit reached")
		}
		if err := consumeSelectionDraft(s, &d); err != nil {
			return err
		}
		s.Batches[batch.ID] = batch
		return nil
	})
	return batch, err
}

// A preview is the durable successor to its draft. Retiring it in the same
// transaction prevents replay and lets the next /bind reflect current bindings.
func consumeSelectionDraft(state *relayManagementState, draft *relaySelectionDraft) error {
	if draft == nil {
		return nil
	}
	current, exists := state.Drafts[draft.ID]
	if !exists || current.Owner != draft.Owner || current.Revision != draft.Revision {
		return errors.New("relay: selection already submitted or changed; reopen project selection")
	}
	delete(state.Drafts, draft.ID)
	return nil
}

// Only the initiating chat's binding is removed. Receiver authorization belongs
// to its separate permissions page and is deliberately untouched here.
func (rm *RelayManager) applyBindingRemovals(b *relayBindingBatch) error {
	key := relaySourceKey(b.Owner.Project, b.Owner.Session)
	for i, item := range b.Removals {
		if item.Applied {
			continue
		}
		if item.Local != nil {
			if err := rm.updateLive(func(live *relayLiveState) error {
				current, ok := live.Links[key][item.Key]
				if !ok {
					return nil
				}
				if current != *item.Local {
					return errors.New("relay: binding changed after preview; refresh selection")
				}
				delete(live.Links[key], item.Key)
				return nil
			}); err != nil {
				return err
			}
		} else if item.Remote != nil {
			rm.peersMu.Lock()
			next := rm.copyRemoteLocked()
			current, ok := next.Bindings[key][item.Key]
			if ok && current != *item.Remote {
				rm.peersMu.Unlock()
				return errors.New("relay: binding changed after preview; refresh selection")
			}
			delete(next.Bindings[key], item.Key)
			err := rm.saveRemoteLocked(next)
			rm.peersMu.Unlock()
			if err != nil {
				return err
			}
		}
		b.Removals[i].Applied = true
	}
	return nil
}
