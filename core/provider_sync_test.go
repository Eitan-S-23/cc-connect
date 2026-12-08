package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/providersync"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type providerSyncRuntimeAgent struct {
	stubProviderAgent
	publish func()
}

func (a *providerSyncRuntimeAgent) SetProviders(providers []ProviderConfig) {
	a.publish()
	a.stubProviderAgent.SetProviders(providers)
}

func TestProviderSyncPairedInstancesRequireSeparateGrantAndDoNotReplay(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	owner := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}
	var writes [2]atomic.Int32
	query := providersync.Query{Salt: strings.Repeat("a", 48), URL: "https://old.invalid", NewURL: "https://new.invalid", ChangeKey: true}
	query.Digest = providersync.Digest(query.Salt, query.URL, "old-fixture-secret")
	for i, f := range fixtures {
		f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
		for _, e := range []*Engine{f.a, f.b} {
			project := e.name
			if i == 1 {
				e.agent = &providerSyncRuntimeAgent{publish: func() {
					done := make(chan struct{})
					go func() { _ = f.rm.peers.Alias(); close(done) }()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Error("Provider runtime publication held the peer lock and blocked unrelated Relay state")
					}
				}}
			}
			e.SetProviderSyncFuncs(&ProviderSyncCallbacks{
				Inspect: func(q providersync.Query) (*providersync.Match, error) {
					return &providersync.Match{Project: project, Names: []string{"api-" + project}, Revision: "revision"}, nil
				},
				Apply: func(q providersync.Query, match providersync.Match, key string) (*ProviderManageResult, error) {
					if q != query || key != "new-fixture-secret" || match.Project != project {
						return nil, ErrProviderManageStale
					}
					writes[i].Add(1)
					return &ProviderManageResult{Providers: []ProviderConfig{{Name: match.Names[0], BaseURL: q.NewURL, APIKey: key}}}, nil
				},
			})
		}
	}
	left, right := fixtures[0].rm, fixtures[1].rm
	unprivileged := owner
	unprivileged.Project = "a"
	if _, err := left.prepareProviderSync(context.Background(), unprivileged, query); err == nil {
		t.Fatal("project admin gained instance-wide provider control")
	}
	directory := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, Operations: []string{"request"}}
	if _, err := right.ManagePeer(context.Background(), PeerManagementRequest{Operation: "grant", Owner: owner, Node: left.tasks.Node, Scopes: []relaypeer.Scope{directory}}); err != nil {
		t.Fatal(err)
	}
	blocked, err := left.prepareProviderSync(context.Background(), owner, query)
	if err != nil || blocked.Targets[1].State != "permission_required" || len(blocked.Targets[1].Results) != 0 {
		t.Fatal("pairing/directory granted provider discovery", err)
	}
	card := fixtures[0].b.providerSyncCard(blocked, "", 0)
	if !strings.Contains(card.RenderText(), "Provider sync permission missing") || !strings.Contains(card.RenderText(), "Ask the administrator on") {
		t.Fatal("missing actionable authority explanation", card.RenderText())
	}
	permission := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, BindingID: "provider-sync", Operations: []string{"provider_sync"}}
	grant := func(op string) {
		t.Helper()
		if _, err := right.ManagePeer(context.Background(), PeerManagementRequest{Operation: op, Owner: owner, Node: left.tasks.Node, Scopes: []relaypeer.Scope{permission}}); err != nil {
			t.Fatal(err)
		}
	}
	grant("grant")
	peer, _ := right.peers.Peer(left.tasks.Node)
	if len(peer.Grants) != 3 {
		t.Fatal("provider grant replaced existing task/directory permissions")
	}
	preview, err := left.prepareProviderSync(context.Background(), owner, query)
	if err != nil || preview.Targets[1].State != "ready" || writes[0].Load()+writes[1].Load() != 0 {
		t.Fatal("preview failed or changed provider settings", err)
	}
	grant("revoke")
	grant("grant")
	if _, err := left.commitProviderSync(context.Background(), preview.ID, owner, "new-fixture-secret"); err != nil {
		t.Fatal(err)
	}
	if writes[1].Load() != 0 {
		t.Fatal("revoked/regranted authority accepted an old preview")
	}
	preview, err = left.prepareProviderSync(context.Background(), owner, query)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := left.commitProviderSync(context.Background(), preview.ID, owner, "new-fixture-secret")
	if err != nil || writes[1].Load() != 2 {
		t.Fatal("authorized sync did not update both target projects", err)
	}
	for _, target := range complete.Targets {
		for _, result := range target.Results {
			if result.State != "applied" {
				t.Fatal("successful sync misreported", result)
			}
		}
	}
	if _, err := left.commitProviderSync(context.Background(), preview.ID, owner, "different-replay-secret"); err != nil || writes[1].Load() != 2 {
		t.Fatal("repeated confirmation was not idempotent", err)
	}
	var receipt providerSyncReceipt
	if err := right.tasks.Meta("provider_sync_in_"+preview.ID, &receipt); err != nil {
		t.Fatal(err)
	}
	saved, _ := json.Marshal(receipt)
	if strings.Contains(string(saved), "fixture-secret") {
		t.Fatal("receipt persisted a plaintext credential")
	}
	if _, err := left.refreshProviderSync(context.Background(), preview.ID, unprivileged); err == nil {
		t.Fatal("another project read a private sync receipt")
	}
}

func TestProviderSyncPreviewDistinguishesLegacyPermissionVersionAndTransport(t *testing.T) {
	for message, want := range map[string]string{
		"provider sync permission unavailable":                            "permission_required",
		"provider sync connection changed":                                "stale",
		"invalid provider sync operation":                                 "version_unsupported",
		"provider sync unavailable; check permission, version or preview": "preview_failed",
		"relay: disconnected; query the original task ID":                 "offline",
		"unknown private transport error":                                 "unverified",
	} {
		if got := providerSyncPreviewFailure(errors.New(message)); got != want {
			t.Fatal(message, got, want)
		}
	}
	if got := providerSyncPreviewFailure(context.DeadlineExceeded); got != "offline" {
		t.Fatal(got)
	}
}

func TestProviderSyncPermissionCannotBeHiddenInProjectGrant(t *testing.T) {
	for _, scope := range []relaypeer.Scope{
		{Source: "a", Target: "b", Operations: []string{"provider_sync"}},
		{Source: "*", Target: "*", Instance: true, Future: true, Operations: []string{"provider_sync"}},
		{Source: "*", Target: "*", Instance: true, Future: true, BindingID: "provider-sync", Operations: []string{"request"}},
	} {
		if relaypeer.ValidateScopes([]relaypeer.Scope{scope}) == nil {
			t.Fatal("ordinary grant could impersonate dedicated provider sync permission")
		}
	}
}
