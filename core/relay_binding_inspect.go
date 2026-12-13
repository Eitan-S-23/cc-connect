package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type bindingInspectionQuery struct {
	Source, Target, Preset, BindingID, Inbox string
}

type bindingInspection struct {
	Policy                                        relaypeer.ExecutionPolicy
	ReverseChecked, ReverseBound, ReverseDisabled bool
	ReversePreset, ReverseID, ReverseInbox        string
}

type bindingInspectionRequest struct {
	Generation string
	Queries    []bindingInspectionQuery
}

type bindingInspectionCache struct {
	done    chan struct{}
	checked time.Time
	results map[string]bindingInspection
}

func inspectionID(query bindingInspectionQuery) string {
	value, _ := json.Marshal(query)
	return fmt.Sprintf("%x", sha256.Sum256(value))
}

// The peer learns only effective policy and whether its own project pair has a
// reverse route. Conversation identifiers and third-party topology stay local.
func (rm *RelayManager) inspectPeerBindings(c *relaypeer.Connection, data json.RawMessage) (any, error) {
	var request bindingInspectionRequest
	if err := json.Unmarshal(data, &request); err != nil || len(request.Queries) == 0 || len(request.Queries) > 20 {
		return nil, errors.New("relay: invalid binding inspection")
	}
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || !rm.peers.Current(c) || peer.Paused || peer.Generation != request.Generation {
		return nil, errors.New("relay: binding inspection connection changed")
	}
	results := map[string]bindingInspection{}
	for _, query := range request.Queries {
		if !relaypeer.ValidAlias(query.Source) || !relaypeer.ValidAlias(query.Target) {
			return nil, errors.New("relay: invalid inspection project")
		}
		item := bindingInspection{Policy: rm.peers.ExecutionPolicy(c.Node, query.Source, query.Target, query.Preset, query.BindingID)}
		// A revoked caller gets only its denied policy, never a reverse route.
		if rm.peers.GuardBindingOperation(c, query.Source, query.Target, "submit", query.BindingID, func() error { return nil }) != nil {
			results[inspectionID(query)] = item
			continue
		}
		project := rm.localProject(query.Target)
		rm.mu.RLock()
		inbox, registered := rm.live.Inboxes[project]
		generation := rm.live.InboxGenerations[project]
		engine := rm.engines[project]
		rm.mu.RUnlock()
		authorized := registered && engine != nil && rm.LiveEnabled() && rm.sourceAuthorized(project, inbox) == nil
		if !authorized {
			item.Policy = relaypeer.ExecutionPolicy{Reason: "receiver_unavailable"}
		} else if generation != query.Inbox {
			item.Policy = relaypeer.ExecutionPolicy{Reason: "inbox_changed"}
		}
		if !authorized || generation != query.Inbox {
			results[inspectionID(query)] = item
			continue
		}
		item.ReverseChecked = true
		if query.Preset != "" && !slices.Contains(relayExecutionPresets(engine.agent), query.Preset) {
			item.Policy = relaypeer.ExecutionPolicy{Reason: "unsupported_preset"}
		}
		rm.peersMu.Lock()
		for _, binding := range rm.remote.Bindings[relaySourceKey(project, inbox.SessionKey)] {
			if binding.Node == c.Node && binding.Project == query.Source && binding.Source == inbox && binding.SourceProject == query.Target {
				if binding.PeerGeneration != peer.Generation {
					item.ReverseChecked = false
					break
				}
				item.ReverseBound = true
				item.ReverseDisabled = binding.Disabled || operationDenied(binding.DeniedOperations, "submit")
				item.ReversePreset, item.ReverseID = binding.Preset, binding.BindingID
				item.ReverseInbox = binding.Inbox
				break
			}
		}
		rm.peersMu.Unlock()
		if !rm.peers.Current(c) {
			return nil, errors.New("relay: binding inspection connection changed")
		}
		results[inspectionID(query)] = item
	}
	return results, nil
}

// One request per peer contains the visible page. Concurrent cards share the
// same bounded call; failed/old peers remain explicitly unverified.
func (rm *RelayManager) bindingInspectionPage(ctx context.Context, bindings []relayBindingRemoval, refresh bool) map[string]bindingInspection {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	requests := map[string]bindingInspectionRequest{}
	for _, binding := range bindings {
		if binding.Remote == nil || rm.peers == nil {
			continue
		}
		b := binding.Remote
		peer, ok := rm.peers.Peer(b.Node)
		if !ok || peer.Paused || !rm.peers.Online(b.Node) || peer.Generation != b.PeerGeneration {
			continue
		}
		request := requests[b.Node]
		if len(request.Queries) >= 20 {
			continue
		}
		request.Generation = peer.Generation
		request.Queries = append(request.Queries, bindingQuery(*b))
		requests[b.Node] = request
	}
	type response struct{ results map[string]bindingInspection }
	replies := make(chan response, len(requests))
	for node, request := range requests {
		go func() {
			results := rm.cachedBindingInspection(ctx, node, request, refresh)
			replies <- response{results}
		}()
	}
	results := map[string]bindingInspection{}
	for range len(requests) {
		select {
		case reply := <-replies:
			for key, result := range reply.results {
				results[key] = result
			}
		case <-ctx.Done():
			for node, request := range requests {
				for _, q := range request.Queries {
					key := bindingInspectionKey(node, q)
					if _, ok := results[key]; !ok {
						results[key] = bindingInspection{Policy: relaypeer.ExecutionPolicy{Reason: "inspect_timeout"}}
					}
				}
			}
			return results
		}
	}
	return results
}

func bindingQuery(b remoteBinding) bindingInspectionQuery {
	return bindingInspectionQuery{b.SourceProject, b.Project, b.Preset, b.BindingID, b.Inbox}
}

func bindingInspectionKey(node string, query bindingInspectionQuery) string {
	return node + ":" + inspectionID(query)
}

func (rm *RelayManager) cachedBindingInspection(ctx context.Context, node string, request bindingInspectionRequest, refresh bool) map[string]bindingInspection {
	// The page may still read the original order when its deadline expires.
	request.Queries = slices.Clone(request.Queries)
	sort.Slice(request.Queries, func(i, j int) bool { return inspectionID(request.Queries[i]) < inspectionID(request.Queries[j]) })
	peer, _ := rm.peers.Peer(node)
	encoded, _ := json.Marshal(struct {
		Node, Generation string
		Version          uint64
		Request          bindingInspectionRequest
	}{node, peer.Generation, peer.PermissionVersion, request})
	key := fmt.Sprintf("%x", sha256.Sum256(encoded))
	rm.bindingInspectionMu.Lock()
	if rm.bindingInspections == nil {
		rm.bindingInspections = map[string]*bindingInspectionCache{}
	}
	entry := rm.bindingInspections[key]
	if entry != nil && (entry.checked.IsZero() || !refresh && time.Since(entry.checked) < 15*time.Second) {
		rm.bindingInspectionMu.Unlock()
		select {
		case <-entry.done:
			return entry.results
		case <-ctx.Done():
			return nil
		}
	}
	for key, old := range rm.bindingInspections {
		if !old.checked.IsZero() && time.Since(old.checked) > time.Minute {
			delete(rm.bindingInspections, key)
		}
	}
	if len(rm.bindingInspections) >= 256 && entry == nil {
		rm.bindingInspectionMu.Unlock()
		return nil
	}
	entry = &bindingInspectionCache{done: make(chan struct{})}
	rm.bindingInspections[key] = entry
	rm.bindingInspectionMu.Unlock()
	var results map[string]bindingInspection
	if err := rm.peers.Call(ctx, node, "binding_inspect", request, &results); err != nil {
		results = map[string]bindingInspection{}
		reason := ""
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			reason = "inspect_timeout"
		case err.Error() == "relay: unsupported operation" || err.Error() == "relay: unknown operation":
			reason = "inspect_unsupported"
		}
		if reason != "" {
			for _, q := range request.Queries {
				results[inspectionID(q)] = bindingInspection{Policy: relaypeer.ExecutionPolicy{Reason: reason}}
			}
		}
	}
	// Accept only requested entries, namespaced by authenticated peer identity.
	filtered := make(map[string]bindingInspection, len(request.Queries))
	for _, query := range request.Queries {
		if result, ok := results[inspectionID(query)]; ok {
			filtered[bindingInspectionKey(node, query)] = result
		}
	}
	rm.bindingInspectionMu.Lock()
	entry.results, entry.checked = filtered, time.Now()
	close(entry.done)
	rm.bindingInspectionMu.Unlock()
	return filtered
}
