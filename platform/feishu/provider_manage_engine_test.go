package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

type providerNativeAgent struct {
	mu        sync.Mutex
	providers []core.ProviderConfig
	active    string
}

func (*providerNativeAgent) Name() string { return "fixture" }
func (*providerNativeAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return nil, errors.New("provider form must not start an agent")
}
func (*providerNativeAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (*providerNativeAgent) Stop() error { return nil }
func (a *providerNativeAgent) SetProviders(providers []core.ProviderConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = append([]core.ProviderConfig(nil), providers...)
}
func (a *providerNativeAgent) SetActiveProvider(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active = name
	return true
}
func (a *providerNativeAgent) GetActiveProvider() *core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, provider := range a.providers {
		if provider.Name == a.active {
			return &provider
		}
	}
	return nil
}
func (a *providerNativeAgent) ListProviders() []core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]core.ProviderConfig(nil), a.providers...)
}

func TestProviderNativeFormEngine_EditAndBatchDeletePersistWithoutLeakingKeys(t *testing.T) {
	oldPath := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = oldPath })
	const fixture = `
[[providers]]
name = "shared"
base_url = "https://shared.invalid"
api_key = "shared-fixture-secret"
[[projects]]
name = "a"
[projects.agent]
type = "claudecode"
provider_refs = ["shared"]
[projects.agent.options]
provider = "local"
[[projects.agent.providers]]
name = "local"
base_url = "https://local.invalid"
api_key = "local-fixture-secret"
[[projects.agent.providers]]
name = "keep"
base_url = "https://keep.invalid"
api_key = "keep-fixture-secret"
[[projects]]
name = "other"
[projects.agent]
type = "claudecode"
provider_refs = ["shared"]
`
	if err := os.WriteFile(config.ConfigPath, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	platform, err := New(map[string]any{"app_id": "provider-native-fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "admin-a"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat-a": true}
	agent := &providerNativeAgent{active: "local", providers: []core.ProviderConfig{
		{Name: "local", BaseURL: "https://local.invalid", APIKey: "local-fixture-secret"},
		{Name: "keep", BaseURL: "https://keep.invalid", APIKey: "keep-fixture-secret"},
		{Name: "shared", BaseURL: "https://shared.invalid", APIKey: "shared-fixture-secret"},
	}}
	e := core.NewEngine("a", agent, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
	e.SetAdminFrom("admin-a")
	p.handler = e.ReceiveMessage
	t.Cleanup(func() { _ = e.Stop() })
	toCore := func(result *config.ProviderManageResult, err error) (*core.ProviderManageResult, error) {
		if err != nil {
			return nil, err
		}
		out := &core.ProviderManageResult{ActiveProvider: result.ActiveProvider, EditedName: result.EditedName, Deleted: result.Deleted, UnlinkedShared: result.UnlinkedShared, ActiveChanged: result.ActiveChanged}
		for _, provider := range result.Providers {
			out.Providers = append(out.Providers, core.ProviderConfig{Name: provider.Name, BaseURL: provider.BaseURL, APIKey: provider.APIKey})
		}
		return out, nil
	}
	edits, deletes := 0, 0
	e.SetProviderManageFuncs(func() (*core.ProviderManageSnapshot, error) {
		snapshot, err := config.InspectProjectProviders("a")
		if err != nil {
			return nil, err
		}
		out := &core.ProviderManageSnapshot{ProjectName: "a", AgentType: snapshot.AgentType, ActiveProvider: snapshot.ActiveProvider, Revision: snapshot.Revision}
		for _, item := range snapshot.Items {
			out.Items = append(out.Items, core.ProviderManageItem{Name: item.Name, BaseURL: item.BaseURL, HasAPIKey: item.HasAPIKey, Active: item.Active, Shared: item.Shared, OtherProjects: item.OtherProjects})
		}
		return out, nil
	}, func(request core.ProviderEditRequest) (*core.ProviderManageResult, error) {
		edits++
		return toCore(config.EditProjectProvider("a", config.ProviderEditRequest{Name: request.Name, BaseURL: request.BaseURL, APIKey: request.APIKey, ExpectedRevision: request.ExpectedRevision}))
	}, func(names []string, revision string) (*core.ProviderManageResult, error) {
		deletes++
		return toCore(config.DeleteProjectProviders("a", names, revision))
	})
	f := &nativeFormFixture{p: p, engine: e, key: "feishu:chat-a:admin-a"}
	assertNoSecret := func(value any) {
		t.Helper()
		b, _ := json.Marshal(value)
		if strings.Contains(string(b), "fixture-secret") {
			t.Fatal("native Provider card echoed a stored or submitted key")
		}
	}
	option := func(card map[string]any, field, name string) string {
		t.Helper()
		selectField := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == field })
		if selectField == nil {
			t.Fatal("missing provider selector")
		}
		for _, item := range selectField["options"].([]any) {
			entry := item.(map[string]any)
			label := entry["text"].(map[string]any)["content"].(string)
			if strings.HasPrefix(label, name+" ") || label == name {
				return entry["value"].(string)
			}
		}
		t.Fatal("missing provider option", name)
		return ""
	}
	menu := f.command(t, "/provider")
	manage := f.click(t, menu, "/provider manage", nil)
	selectResponse := f.click(t, nativeFormJSON(t, manage.Card.Data), "/provider manage edit", nil)
	selectCard := nativeFormJSON(t, selectResponse.Card.Data)
	editResponse := f.click(t, selectCard, "/provider manage edit-select", map[string]any{"provider": option(selectCard, "provider", "local")})
	editCard := nativeFormJSON(t, editResponse.Card.Data)
	assertNoSecret(editCard)
	saved := f.click(t, editCard, "/provider manage edit-submit", map[string]any{"base_url": "https://changed.invalid/v1", "api_key": ""})
	assertNoSecret(saved)
	if edits != 1 || agent.GetActiveProvider().APIKey != "local-fixture-secret" || agent.GetActiveProvider().BaseURL != "https://changed.invalid/v1" {
		t.Fatal("native edit failed to retain the blank key and publish the URL")
	}
	duplicate := f.click(t, editCard, "/provider manage edit-submit", map[string]any{"base_url": "https://wrong.invalid", "api_key": "duplicate-fixture-secret"})
	assertNoSecret(duplicate)
	if edits != 1 || duplicate.Toast == nil || duplicate.Toast.Type != "error" {
		t.Fatal("old edit form executed twice")
	}
	deleteCard := f.command(t, "/provider manage delete")
	preview := f.click(t, deleteCard, "/provider manage delete-preview", map[string]any{"providers": []any{option(deleteCard, "providers", "local"), option(deleteCard, "providers", "shared")}})
	if deletes != 0 {
		t.Fatal("preview deleted a provider before confirmation")
	}
	confirmCard := nativeFormJSON(t, preview.Card.Data)
	assertNoSecret(confirmCard)
	result := f.click(t, confirmCard, "/provider manage delete-confirm", nil)
	assertNoSecret(result)
	f.click(t, confirmCard, "/provider manage delete-confirm", nil)
	if deletes != 1 || len(agent.ListProviders()) != 1 || agent.GetActiveProvider().Name != "keep" {
		t.Fatal("batch delete failed or ran twice")
	}
	other, err := config.InspectProjectProviders("other")
	if err != nil || len(other.Items) != 1 || other.Items[0].Name != "shared" {
		t.Fatal("batch delete modified another project's shared provider", err)
	}
	data, err := os.ReadFile(config.ConfigPath)
	if err != nil || !strings.Contains(string(data), "shared-fixture-secret") || strings.Contains(string(data), "local-fixture-secret") {
		t.Fatal("persisted delete did not preserve shared scope", err)
	}
}
