package core

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/providersync"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// ProviderSyncCallbacks keep credential resolution and atomic config CAS in
// the config package. Runtime publication shares the ordinary edit lock.
type ProviderSyncCallbacks struct {
	Pack    func(ProviderConfig) ([]byte, error)
	Import  func(providersync.Query, providersync.Match, []byte) (*ProviderImportResult, error)
	Prepare func(ProviderEditRequest, string) (providersync.Query, error)
	Inspect func(providersync.Query) (*providersync.Match, error)
	Apply   func(providersync.Query, providersync.Match, string) (*ProviderManageResult, error)
}

func (e *Engine) SetProviderSyncFuncs(callbacks *ProviderSyncCallbacks) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	e.providerSync = callbacks
}

type providerSyncResult struct {
	Project                  string
	Names                    []string
	State                    string
	Existing, Added, Skipped int
}

type providerSyncReceipt struct {
	ID, Origin, Generation string
	PermissionVersion      uint64
	Expires                time.Time
	Query                  providersync.Query
	Matches                []providersync.Match
	Results                []providerSyncResult
	State                  string
}

type providerSyncTarget struct {
	Node, Alias, Generation string
	SenderAlias             string `json:",omitempty"`
	State                   string
	Results                 []providerSyncResult
}

type providerSyncBatch struct {
	ID      string
	Owner   relaypeer.Owner
	Expires time.Time
	Query   providersync.Query
	Targets []providerSyncTarget
	State   string
}

type providerSyncWire struct {
	ID, Generation string
	Query          providersync.Query
	Key            string          `json:",omitempty"`
	Projects       []string        `json:",omitempty"`
	Bundle         json.RawMessage `json:",omitempty"`
	Exclude        string          `json:"-"`
}

func validProviderSyncID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 24
}

func (rm *RelayManager) providerSyncEngines() []*Engine {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	engines := make([]*Engine, 0, len(rm.engines))
	for _, e := range rm.engines {
		engines = append(engines, e)
	}
	sort.Slice(engines, func(i, j int) bool { return engines[i].name < engines[j].name })
	return engines
}

func (rm *RelayManager) prepareProviderSyncReceipt(origin, generation string, version uint64, request providerSyncWire) (providerSyncReceipt, error) {
	rm.providerSyncMu.Lock()
	defer rm.providerSyncMu.Unlock()
	var receipt providerSyncReceipt
	err := rm.tasks.Meta("provider_sync_in_"+request.ID, &receipt)
	if err == nil {
		if receipt.Origin != origin || receipt.Generation != generation || receipt.Query != request.Query {
			return receipt, errors.New("provider sync preview changed")
		}
		return receipt, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, err
	}
	receipt = providerSyncReceipt{ID: request.ID, Origin: origin, Generation: generation, PermissionVersion: version, Query: request.Query, Expires: time.Now().Add(providerManageFormTTL), State: "ready"}
	for _, e := range rm.providerSyncEngines() {
		if request.Query.IsBundle() {
			if e.name != request.Exclude {
				receipt.inspectPush(e)
			}
			continue
		}
		e.providerTransferMu.Lock()
		cb := e.providerSync
		var match *providersync.Match
		if cb != nil && cb.Inspect != nil {
			match, err = cb.Inspect(request.Query)
		} else {
			err = errors.New("provider sync callbacks missing")
		}
		e.providerTransferMu.Unlock()
		if err != nil {
			receipt.Results = append(receipt.Results, providerSyncResult{Project: e.name, State: "unsupported"})
			continue
		}
		if match == nil || len(match.Names) == 0 {
			continue
		}
		state := "ready"
		if match.Problem != "" {
			state = "unsupported"
		} else {
			receipt.Matches = append(receipt.Matches, *match)
		}
		receipt.Results = append(receipt.Results, providerSyncResult{Project: e.name, Names: match.Names, State: state})
	}
	if len(receipt.Results) == 0 {
		receipt.State = "none"
	}
	return receipt, rm.tasks.SetMeta("provider_sync_in_"+request.ID, receipt)
}

func (rm *RelayManager) applyProviderSyncReceipt(origin, generation string, version uint64, request providerSyncWire) (providerSyncReceipt, error) {
	return rm.applyProviderSyncReceiptGuarded(origin, generation, version, request, func(commit func() error) error { return commit() })
}

func (rm *RelayManager) applyProviderSyncReceiptGuarded(origin, generation string, version uint64, request providerSyncWire, guard func(func() error) error) (providerSyncReceipt, error) {
	rm.providerSyncMu.Lock()
	defer rm.providerSyncMu.Unlock()
	var receipt providerSyncReceipt
	if err := rm.tasks.Meta("provider_sync_in_"+request.ID, &receipt); err != nil {
		return receipt, err
	}
	if receipt.Origin != origin || receipt.Generation != generation || receipt.PermissionVersion != version || receipt.Query != request.Query {
		return receipt, errors.New("provider sync authority or preview changed")
	}
	if receipt.State != "ready" {
		return receipt, nil
	}
	if time.Now().After(receipt.Expires) || receipt.Query.ChangeKey != (request.Key != "") {
		return receipt, errors.New("provider sync preview expired or invalid")
	}
	if receipt.Query.Mode != "" {
		if err := receipt.limitPush(request); err != nil {
			return receipt, err
		}
	}
	// Persist unknown outcomes before touching config. A replay or restart may
	// query these receipts but cannot blindly apply the operation a second time.
	receipt.State = "unknown"
	for i := range receipt.Results {
		if receipt.Results[i].State == "ready" {
			receipt.Results[i].State = "unknown"
		}
	}
	if err := rm.tasks.SetMeta("provider_sync_in_"+request.ID, receipt); err != nil {
		return receipt, err
	}
	for _, match := range receipt.Matches {
		state := "failed"
		var added, skipped int
		rm.mu.RLock()
		e := rm.engines[match.Project]
		rm.mu.RUnlock()
		if e != nil {
			e.providerTransferMu.Lock()
			if receipt.Query.IsBundle() {
				state, added, skipped = e.applyPush(request, match, guard)
			} else if cb := e.providerSync; cb != nil && cb.Apply != nil {
				var result *ProviderManageResult
				err := guard(func() error {
					var applyErr error
					result, applyErr = cb.Apply(receipt.Query, match, request.Key)
					return applyErr
				})
				if err == nil && result != nil {
					// Process teardown can wait for an agent. Keep it outside
					// the peer lock so unrelated Relay traffic stays responsive.
					e.publishManagedProviders(result, match.Names)
					added = len(match.Names)
					state = "applied"
				} else if isProviderManageStaleError(err) {
					state = "stale"
				}
			}
			e.providerTransferMu.Unlock()
		}
		for i := range receipt.Results {
			if receipt.Results[i].Project == match.Project {
				receipt.Results[i].State = state
				receipt.Results[i].Added, receipt.Results[i].Skipped = added, skipped
			}
		}
		if err := rm.tasks.SetMeta("provider_sync_in_"+request.ID, receipt); err != nil {
			return receipt, err
		}
	}
	receipt.State = "complete"
	return receipt, rm.tasks.SetMeta("provider_sync_in_"+request.ID, receipt)
}

type providerSyncCapabilities struct {
	SenderAlias string `json:"sender_alias,omitempty"`
	Paused      bool   `json:"paused,omitempty"`
	Version     int    `json:"version"`
	Authorized  bool   `json:"authorized"`
	Push        bool   `json:"push"`
}

func providerSyncPreviewFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || strings.HasPrefix(err.Error(), "relay: disconnected") {
		return "offline"
	}
	switch err.Error() {
	case "provider sync permission unavailable":
		return "permission_required"
	case "provider sync connection changed":
		return "stale"
	case "invalid provider sync operation":
		return "version_unsupported"
	case "provider sync unavailable; check permission, version or preview", "invalid provider sync preview":
		return "preview_failed"
	default:
		return "unverified"
	}
}

func (rm *RelayManager) handleProviderSync(c *relaypeer.Connection, operation string, data json.RawMessage) (any, error) {
	var request providerSyncWire
	if json.Unmarshal(data, &request) != nil || !validProviderSyncID(request.ID) || !slices.Contains([]string{"provider_sync_capabilities", "provider_sync_prepare", "provider_sync_apply", "provider_sync_status"}, operation) {
		return nil, errors.New("invalid provider sync operation")
	}
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || peer.Generation != request.Generation {
		return nil, errors.New("provider sync connection changed")
	}
	guard := func(commit func() error) error {
		if request.Query.IsBundle() {
			return rm.peers.GuardProviderPush(c, peer.Generation, peer.PermissionVersion, commit)
		}
		return rm.peers.GuardProviderSync(c, peer.Generation, peer.PermissionVersion, commit)
	}
	check := func() error { return nil }
	if operation == "provider_sync_capabilities" {
		return providerSyncCapabilities{Version: 3, SenderAlias: peer.Alias, Paused: peer.Paused, Authorized: rm.peers.GuardProviderSync(c, peer.Generation, peer.PermissionVersion, check) == nil,
			Push: rm.peers.GuardProviderPush(c, peer.Generation, peer.PermissionVersion, check) == nil}, nil
	}
	if err := guard(check); err != nil {
		return nil, errors.New("provider sync permission unavailable")
	}
	var receipt providerSyncReceipt
	var err error
	switch operation {
	case "provider_sync_prepare":
		if request.Query.Validate() != nil || request.Key != "" || len(request.Bundle) > 0 || len(request.Projects) > 0 {
			return nil, errors.New("invalid provider sync preview")
		}
		receipt, err = rm.prepareProviderSyncReceipt(c.Node, peer.Generation, peer.PermissionVersion, request)
	case "provider_sync_apply":
		receipt, err = rm.applyProviderSyncReceiptGuarded(c.Node, peer.Generation, peer.PermissionVersion, request, guard)
	default:
		err = rm.tasks.Meta("provider_sync_in_"+request.ID, &receipt)
		if err == nil && (receipt.Origin != c.Node || receipt.Generation != peer.Generation || receipt.Query.Mode != request.Query.Mode) {
			err = errors.New("provider sync receipt owner mismatch")
		}
	}
	if err == nil {
		err = guard(check)
	}
	if err != nil {
		// Config parsers and callbacks can include secrets in errors.
		return nil, errors.New("provider sync unavailable; check permission, version or preview")
	}
	// Revisions and credential proofs stay at the receiving instance.
	return providerSyncTarget{State: receipt.State, Results: receipt.Results}, nil
}

func (rm *RelayManager) prepareProviderSync(ctx context.Context, owner relaypeer.Owner, query providersync.Query) (providerSyncBatch, error) {
	var batch providerSyncBatch
	if err := rm.ensurePeers(); err != nil {
		return batch, err
	}
	if !rm.instanceAuthority(owner) || query.Validate() != nil {
		return batch, errors.New("provider sync requires instance authority")
	}
	batch = providerSyncBatch{ID: relaytask.NewID(), Owner: owner, Query: query, Expires: time.Now().Add(providerManageFormTTL), State: "preview"}
	local, err := rm.prepareProviderSyncReceipt(rm.tasks.Node, "", 0, providerSyncWire{ID: batch.ID, Query: query, Exclude: owner.Project})
	if err != nil {
		return batch, err
	}
	batch.Targets = append(batch.Targets, providerSyncTarget{Node: rm.tasks.Node, Alias: rm.peers.Alias(), State: local.State, Results: local.Results})
	for _, peer := range rm.peers.Peers() {
		batch.Targets = append(batch.Targets, providerSyncTarget{Node: peer.Node, Generation: peer.Generation, Alias: peer.Alias, State: "offline"})
	}
	var wg sync.WaitGroup
	workers := make(chan struct{}, 8)
	for i := 1; i < len(batch.Targets); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case workers <- struct{}{}:
				defer func() { <-workers }()
			case <-ctx.Done():
				return
			}
			target := &batch.Targets[i]
			peer, ok := rm.peers.Peer(target.Node)
			if peer.Paused {
				target.State = "paused"
				return
			}
			if !ok || !rm.peers.Online(target.Node) {
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			var reply providerSyncTarget
			var capability providerSyncCapabilities
			capabilityErr := rm.peers.Call(callCtx, target.Node, "provider_sync_capabilities", providerSyncWire{ID: batch.ID, Generation: target.Generation}, &capability)
			if capabilityErr == nil {
				if relaypeer.ValidAlias(capability.SenderAlias) {
					target.SenderAlias = capability.SenderAlias
				}
				if capability.Paused {
					target.State = "paused"
					return
				}
			}
			if query.Mode != "" {
				if capabilityErr != nil {
					target.State = providerSyncPreviewFailure(capabilityErr)
					return
				}
				if capability.Version < 2 {
					target.State = "version_unsupported"
					return
				}
				if query.IsBundle() && !capability.Push || query.Mode == providersync.Edit && !capability.Authorized {
					target.State = "permission_required"
					return
				}
			} else if capabilityErr == nil {
				if capability.Version < 1 {
					target.State = "version_unsupported"
					return
				}
				if !capability.Authorized {
					target.State = "permission_required"
					return
				}
			}
			// Older peers support Provider sync but not the status-only probe.
			// Their explicit prepare error can still distinguish permission denial.
			if err := rm.peers.Call(callCtx, target.Node, "provider_sync_prepare", providerSyncWire{ID: batch.ID, Generation: target.Generation, Query: query}, &reply); err != nil {
				target.State = providerSyncPreviewFailure(err)
				return
			}
			target.State, target.Results = reply.State, reply.Results
		}(i)
	}
	wg.Wait()
	return batch, rm.tasks.SetMeta("provider_sync_out_"+batch.ID, batch)
}

func (rm *RelayManager) loadProviderSync(id string, owner relaypeer.Owner) (providerSyncBatch, error) {
	var batch providerSyncBatch
	if !validProviderSyncID(id) || !rm.instanceAuthority(owner) {
		return batch, errors.New("provider sync authority required")
	}
	err := rm.tasks.Meta("provider_sync_out_"+id, &batch)
	if err == nil && batch.Owner != owner {
		err = errors.New("provider sync owner mismatch")
	}
	return batch, err
}

func (rm *RelayManager) commitProviderSync(ctx context.Context, id string, owner relaypeer.Owner, key string) (providerSyncBatch, error) {
	return rm.commitProviderBatch(ctx, id, owner, key, nil)
}

func (rm *RelayManager) commitProviderBatch(ctx context.Context, id string, owner relaypeer.Owner, key string, push *providerPushCommit) (providerSyncBatch, error) {
	rm.providerSyncMu.Lock()
	batch, err := rm.loadProviderSync(id, owner)
	if err != nil || batch.State != "preview" {
		rm.providerSyncMu.Unlock()
		return batch, err
	}
	if time.Now().After(batch.Expires) {
		rm.providerSyncMu.Unlock()
		return batch, errors.New("provider sync preview expired")
	}
	if (push == nil) != (batch.Query.Mode == "") || push != nil && !push.restrict(&batch) {
		rm.providerSyncMu.Unlock()
		return batch, errors.New("provider distribution selection changed")
	}
	batch.State = "unknown"
	err = rm.tasks.SetMeta("provider_sync_out_"+id, batch)
	rm.providerSyncMu.Unlock()
	if err != nil {
		return batch, err
	}
	var wg sync.WaitGroup
	workers := make(chan struct{}, 8)
	for i := range batch.Targets {
		if batch.Targets[i].State != "ready" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			workers <- struct{}{}
			defer func() { <-workers }()
			rm.applyProviderSyncTarget(ctx, &batch.Targets[i], batch, key, push)
		}(i)
	}
	wg.Wait()
	batch.State = "complete"
	return batch, rm.tasks.SetMeta("provider_sync_out_"+id, batch)
}

func (rm *RelayManager) applyProviderSyncTarget(ctx context.Context, target *providerSyncTarget, batch providerSyncBatch, key string, push *providerPushCommit) {
	defer func() {
		if target.State == "unknown" || target.State == "blocked" {
			for i := range target.Results {
				if target.Results[i].State == "ready" {
					target.Results[i].State = target.State
				}
			}
		}
	}()
	if target.State != "ready" {
		return
	}
	request := providerSyncWire{ID: batch.ID, Generation: target.Generation, Query: batch.Query, Key: key}
	if push != nil {
		request.Bundle = push.data
		for _, result := range target.Results {
			request.Projects = append(request.Projects, result.Project)
		}
	}
	if !rm.instanceAuthority(batch.Owner) || ctx.Err() != nil {
		target.State = "blocked"
		return
	}
	if target.Node == rm.tasks.Node {
		receipt, err := rm.applyProviderSyncReceipt(rm.tasks.Node, "", 0, request)
		if err == nil {
			target.State, target.Results = receipt.State, receipt.Results
		} else {
			target.State = "unknown"
		}
	} else {
		peer, ok := rm.peers.Peer(target.Node)
		if !ok || peer.Generation != target.Generation || peer.Paused {
			target.State = "blocked"
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var reply providerSyncTarget
		err := rm.peers.Call(callCtx, target.Node, "provider_sync_apply", request, &reply)
		cancel()
		if err != nil {
			target.State = "unknown"
		} else {
			target.State, target.Results = reply.State, reply.Results
		}
	}
}

func (rm *RelayManager) refreshProviderSync(ctx context.Context, id string, owner relaypeer.Owner) (providerSyncBatch, error) {
	batch, err := rm.loadProviderSync(id, owner)
	if err != nil {
		return batch, err
	}
	for i := range batch.Targets {
		target := &batch.Targets[i]
		if target.State != "unknown" && (batch.State != "unknown" || target.State != "ready") {
			continue
		}
		if target.Node == rm.tasks.Node {
			var receipt providerSyncReceipt
			if rm.tasks.Meta("provider_sync_in_"+id, &receipt) == nil {
				target.refreshResults(receipt.State, receipt.Results)
			}
		} else {
			var reply providerSyncTarget
			callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := rm.peers.Call(callCtx, target.Node, "provider_sync_status", providerSyncWire{ID: id, Generation: target.Generation, Query: providersync.Query{Mode: batch.Query.Mode}}, &reply)
			cancel()
			if err == nil {
				target.refreshResults(reply.State, reply.Results)
			}
		}
	}
	return batch, nil
}

func (t *providerSyncTarget) refreshResults(state string, results []providerSyncResult) {
	// Before apply, the receiver still has the entire preview. Only a receipt
	// for the confirmed projects can resolve an ambiguous delivery.
	if state == "ready" || len(results) != len(t.Results) {
		return
	}
	for i, row := range results {
		if row.Project != t.Results[i].Project {
			return
		}
	}
	t.State, t.Results = state, results
}
