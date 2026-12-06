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
	var targets []string
	if d.Mode != "forward" {
		targets = append(targets, d.Owner.Project)
	}
	if d.Mode != "reverse" {
		for _, ref := range d.Selected {
			if ref.Node == rm.tasks.Node {
				targets = append(targets, rm.localProject(ref.Project))
			} else if supported, known := d.Capabilities[ref.key()]; known {
				presets = slices.DeleteFunc(presets, func(preset string) bool { return !slices.Contains(supported, preset) })
			}
		}
	}
	for _, project := range targets {
		rm.mu.RLock()
		e := rm.engines[project]
		rm.mu.RUnlock()
		var supported []string
		if e != nil {
			supported = relayExecutionPresets(e.agent)
		}
		presets = slices.DeleteFunc(presets, func(preset string) bool { return !slices.Contains(supported, preset) })
	}
	return presets
}

func (rm *RelayManager) createSelectionBatch(d relaySelectionDraft) (relayBindingBatch, error) {
	if err := rm.authorizeManagementRoute(d.Owner); err != nil {
		return relayBindingBatch{}, err
	}
	var removals []relayBindingRemoval
	for _, initial := range d.Initial {
		if !slices.Contains(d.Selected, initial.Target) || d.Preset == "blocked" && slices.Contains(d.Selected, initial.Target) {
			removals = append(removals, initial)
		}
	}
	var batch relayBindingBatch
	var err error
	if len(d.Selected) > 0 && d.Preset != "blocked" {
		if !slices.Contains(rm.selectionPresets(d), d.Preset) {
			return batch, errors.New("relay: selected execution preset is unavailable")
		}
		return rm.createBindingBatch(d.Owner, d.Selected, d.Mode, d.Preset, removals...)
	} else {
		if len(removals) == 0 {
			return batch, errors.New("relay: no binding changes selected")
		}
		batch = relayBindingBatch{ID: relaytask.NewID(), Owner: d.Owner, Mode: d.Mode, Preset: d.Preset, State: "preview", Created: time.Now()}
	}
	batch.Removals = removals
	err = rm.updateManagement(func(s *relayManagementState) error { s.Batches[batch.ID] = batch; return nil })
	return batch, err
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
