package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/internal/providersync"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Credentials travel only in the apply request to a selected, authorized peer.
// The journal contains a salted proof and project revisions, never the bundle.
type providerPushCommit struct {
	data     json.RawMessage
	selected map[pushDestination]bool
}

type pushDestination struct{ node, project string }

func compactProviderBundle(data []byte) (json.RawMessage, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, data); err != nil {
		return nil, err
	}
	if b.Len() > relaypeer.MaxFrame-16384 {
		return nil, errors.New("provider bundle exceeds peer limit")
	}
	return b.Bytes(), nil
}

func pushDigest(q providersync.Query, data json.RawMessage) string {
	return providersync.Digest(q.Salt, q.Mode+"/"+q.AgentType, string(data))
}

func (r *providerSyncReceipt) inspectPush(e *Engine) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	if e.providerManage == nil || e.providerManage.inspect == nil {
		return
	}
	snap, err := e.providerManage.inspect()
	if err != nil || snap == nil {
		if strings.EqualFold(e.agent.Name(), r.Query.AgentType) {
			r.Results = append(r.Results, providerSyncResult{Project: e.name, State: "unsupported"})
		}
		return
	}
	if !strings.EqualFold(snap.AgentType, r.Query.AgentType) {
		return
	}
	row := providerSyncResult{Project: e.name, State: "unsupported", Existing: len(snap.Items)}
	if _, ok := e.agent.(ProviderSwitcher); ok && snap.Revision != "" && e.providerSync != nil && e.providerSync.Import != nil {
		row.State = "ready"
		r.Matches = append(r.Matches, providersync.Match{Project: e.name, Revision: snap.Revision})
	}
	r.Results = append(r.Results, row)
}

// Restrict the batch before any network call. Identical project names on
// different instances are distinct destinations. Empty never means all.
func (p *providerPushCommit) restrict(b *providerSyncBatch) bool {
	if len(p.selected) == 0 || b.Query.IsBundle() && pushDigest(b.Query, p.data) != b.Query.Digest {
		return false
	}
	hits := 0
	b.Targets = slices.DeleteFunc(b.Targets, func(t providerSyncTarget) bool { return t.State != "ready" })
	for i := range b.Targets {
		t := &b.Targets[i]
		t.Results = slices.DeleteFunc(t.Results, func(r providerSyncResult) bool {
			return r.State != "ready" || !p.selected[pushDestination{t.Node, r.Project}]
		})
		hits += len(t.Results)
	}
	b.Targets = slices.DeleteFunc(b.Targets, func(t providerSyncTarget) bool { return len(t.Results) == 0 })
	return hits == len(p.selected)
}

func (r *providerSyncReceipt) limitPush(req providerSyncWire) error {
	if len(req.Projects) == 0 || r.Query.IsBundle() && pushDigest(r.Query, req.Bundle) != r.Query.Digest {
		return errors.New("provider bundle changed")
	}
	selected := make(map[string]bool)
	for _, name := range req.Projects {
		selected[name] = true
	}
	r.Matches = slices.DeleteFunc(r.Matches, func(m providersync.Match) bool { return !selected[m.Project] })
	r.Results = slices.DeleteFunc(r.Results, func(row providerSyncResult) bool { return !selected[row.Project] })
	if len(r.Matches) != len(req.Projects) || len(r.Results) != len(req.Projects) {
		return errors.New("unknown provider destination")
	}
	return nil
}

func (e *Engine) applyPush(req providerSyncWire, match providersync.Match, guard func(func() error) error) (string, int, int) {
	if e.providerSync == nil || e.providerSync.Import == nil {
		return "unsupported", 0, 0
	}
	var out *ProviderImportResult
	err := guard(func() error {
		var err error
		out, err = e.providerSync.Import(req.Query, match, req.Bundle)
		return err
	})
	if isProviderManageStaleError(err) {
		return "stale", 0, 0
	}
	if err != nil || out == nil {
		return "failed", 0, 0
	}
	if req.Query.Mode == providersync.Replace {
		e.publishReplacedProviders(out)
		return "applied", len(out.Providers), 0
	}
	if len(out.Added) > 0 {
		e.publishImportedProviders(out.Providers)
	}
	return "applied", len(out.Added), len(out.SkippedName) + len(out.SkippedCredentials)
}
