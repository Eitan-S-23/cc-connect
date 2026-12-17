package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/internal/providersync"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type pushPrivatePlatform struct{ *providerFormPlatform }

func (*pushPrivatePlatform) IsPrivateChat(any) bool { return true }

func runProviderPushJourney(t *testing.T) {
	e, _, menu := providerFormEngine(t)
	p := &pushPrivatePlatform{menu}
	e.platforms = []Platform{p}
	target, _, _ := providerFormEngine(t)
	target.name = "second"
	rm := NewRelayManager(t.TempDir())
	defer func() {
		if err := rm.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, a := range []*Engine{e, target} {
		a.SetRelayManager(rm)
		rm.RegisterEngine(a.name, a)
		a.SetProviderManageFuncs(func() (*ProviderManageSnapshot, error) {
			return &ProviderManageSnapshot{ProjectName: a.name, AgentType: "demo", Revision: "fixed"}, nil
		}, func(ProviderEditRequest) (*ProviderManageResult, error) { return nil, nil }, func([]string, string) (*ProviderManageResult, error) { return nil, nil })
	}
	rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: e.name, Platform: "test", User: "owner"}})
	created, writes := 0, 0
	e.SetProviderAddSaveFunc(func(ProviderConfig) error { created++; return nil })
	e.SetProviderSyncFuncs(&ProviderSyncCallbacks{Pack: func(prov ProviderConfig) ([]byte, error) { return json.Marshal(prov) }})
	target.SetProviderSyncFuncs(&ProviderSyncCallbacks{Import: func(q providersync.Query, m providersync.Match, b []byte) (*ProviderImportResult, error) {
		writes++
		return &ProviderImportResult{Added: []string{"my-api"}}, nil
	}})
	e.ReceiveMessage(p, transferMessage("owner", "/provider new", nil))
	next := func(v map[string]string) {
		t.Helper()
		n := len(p.repliedCards)
		if n == 0 {
			t.Fatal("missing card")
		}
		form := providerFormFromCard(t, p.repliedCards[n-1])
		msg := transferMessage("owner", strings.TrimPrefix(form.Submit.Value, "cmd:"), nil)
		msg.Form = &CardFormSubmission{ID: form.ID, Values: v}
		e.ReceiveMessage(p, msg)
		if len(p.repliedCards) != n+1 {
			t.Fatal("missing next card", p.getSent())
		}
	}
	values := validProviderFormValues()
	values["sync"] = "pick"
	next(values)
	next(map[string]string{"projects": "0"})
	preview := p.repliedCards[len(p.repliedCards)-1].RenderText()
	if !strings.Contains(preview, "second") || strings.Contains(preview, values["api_key"]) || created != 0 || writes != 0 {
		t.Fatal("unsafe preview")
	}
	next(nil)
	if !strings.Contains(p.repliedCards[len(p.repliedCards)-1].RenderText(), "1/1") || created != 1 || writes != 1 {
		t.Fatal("missing receipt")
	}
}

func TestProviderPushSelectionAndSeparateAuthority(t *testing.T) {
	fixtures, _ := newBatchNetwork(t, 2)
	owner := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}
	ctx := context.Background()
	var writes [2]atomic.Int32
	for i, f := range fixtures {
		f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
		for _, e := range []*Engine{f.a, f.b} {
			e.agent = &stubProviderAgent{}
			e.SetProviderManageFuncs(func() (*ProviderManageSnapshot, error) {
				kind := "test"
				if i == 1 && e.name == "a" {
					kind = "other"
				}
				return &ProviderManageSnapshot{AgentType: kind, Revision: "fixed"}, nil
			}, nil, nil)
			e.SetProviderSyncFuncs(&ProviderSyncCallbacks{Import: func(q providersync.Query, m providersync.Match, data []byte) (*ProviderImportResult, error) {
				writes[i].Add(1)
				if e.name != "b" || m.Project != "b" || m.Revision != "fixed" || !strings.Contains(string(data), "fixture-key") {
					return nil, ErrProviderManageStale
				}
				return &ProviderImportResult{Added: []string{"example"}, Providers: []ProviderConfig{{Name: "example"}}}, nil
			}})
		}
	}
	left, right := fixtures[0].rm, fixtures[1].rm
	grant := func(op, binding, permission string) {
		_, err := right.ManagePeer(ctx, PeerManagementRequest{Operation: op, Owner: owner, Node: left.tasks.Node, Scopes: []relaypeer.Scope{{Source: "*", Target: "*", Instance: true, Future: true, BindingID: binding, Operations: []string{permission}}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	grant("grant", "provider-sync", "provider_sync")
	data := json.RawMessage(`{"key":"fixture-key"}`)
	q := providersync.Query{Salt: relaytask.NewID(), AgentType: "test", Mode: providersync.Merge, Count: 1}
	q.Digest = pushDigest(q, data)
	preview := func() providerSyncBatch {
		b, err := left.prepareProviderSync(ctx, owner, q)
		if err != nil || len(b.Targets) != 2 {
			t.Fatal(err)
		}
		return b
	}
	b := preview()
	if b.Targets[1].State != "permission_required" || len(b.Targets[0].Results) != 1 || b.Targets[0].Results[0].Project != "a" {
		t.Fatal("scope leak", b.Targets)
	}
	grant("grant", "provider-push", "provider_push")
	b = preview()
	if len(b.Targets[1].Results) != 1 || b.Targets[1].Results[0].Project != "b" {
		t.Fatal("wrong project type", b.Targets)
	}
	commit := &providerPushCommit{data: data, selected: map[pushDestination]bool{{right.tasks.Node, "b"}: true}}
	grant("revoke", "provider-push", "provider_push")
	grant("grant", "provider-push", "provider_push")
	_, _ = left.commitProviderBatch(ctx, b.ID, owner, "", commit)
	if writes[1].Load() != 0 {
		t.Fatal("permission generation changed")
	}
	b = preview()
	for range 2 {
		got, err := left.commitProviderBatch(ctx, b.ID, owner, "", commit)
		if err != nil || len(got.Targets) != 1 || got.Targets[0].Results[0].Added != 1 {
			t.Fatal(err, got.Targets)
		}
	}
	if writes[0].Load() != 0 || writes[1].Load() != 1 {
		t.Fatal("replayed or wrong destination")
	}
	var receipt providerSyncReceipt
	if err := right.tasks.Meta("provider_sync_in_"+b.ID, &receipt); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(receipt)
	if strings.Contains(string(encoded), "fixture-key") {
		t.Fatal("credential in receipt")
	}
}

func TestProviderPushRetainsSelectionsAcrossPages(t *testing.T) {
	f := providerPushForm{selected: map[pushDestination]bool{}}
	for i := 0; i < 18; i++ {
		f.rows = append(f.rows, pushRow{dest: pushDestination{string(rune('a' + i)), "same"}})
	}
	if !f.update("push-next", "0,2") || f.update("push-preview", "1") || !f.update("push-preview", "17") || len(f.selected) != 3 {
		t.Fatal("selection was broadened or lost")
	}
	if !f.update("push-clear", "") || f.update("push-preview", "") {
		t.Fatal("empty selection accepted")
	}
}

func TestProviderPushRefreshKeepsOnlyConfirmedTargets(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	rm := f.rm
	if err := rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", User: "admin", Session: f.request().SessionKey}
	rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	id := relaytask.NewID()
	b := providerSyncBatch{ID: id, Owner: owner, State: "complete", Query: providersync.Query{Mode: providersync.Merge},
		Targets: []providerSyncTarget{{Node: rm.tasks.Node, State: "unknown", Results: []providerSyncResult{{Project: "b", State: "unknown"}}}}}
	if err := rm.tasks.SetMeta("provider_sync_out_"+id, b); err != nil {
		t.Fatal(err)
	}
	// A timeout can leave the receiver with just its unfiltered preview.
	in := providerSyncReceipt{ID: id, State: "ready", Query: b.Query, Results: []providerSyncResult{{Project: "b", State: "ready"}, {Project: "unselected", State: "ready"}}}
	if err := rm.tasks.SetMeta("provider_sync_in_"+id, in); err != nil {
		t.Fatal(err)
	}
	got, err := rm.refreshProviderSync(context.Background(), id, owner)
	if err != nil || len(got.Targets) != 1 || len(got.Targets[0].Results) != 1 || got.Targets[0].Results[0].Project != "b" || got.Targets[0].Results[0].State != "unknown" {
		t.Fatal("refresh expanded the selection or reported an unconfirmed result", got.Targets, err)
	}
}
