package feishu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/providersync"
)

func TestProviderSyncNativeFormPreviewConfirmAndCancel(t *testing.T) {
	previous := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = previous })
	var content strings.Builder
	for _, project := range []string{"a", "b"} {
		content.WriteString("[[projects]]\nname=\"" + project + "\"\n[projects.agent]\ntype=\"claudecode\"\n[[projects.agent.providers]]\nname=\"api-" + project + "\"\nbase_url=\"https://old.invalid\"\napi_key=\"old-fixture-secret\"\nmodel=\"keep-model\"\n")
	}
	if err := os.WriteFile(config.ConfigPath, []byte(content.String()), 0600); err != nil {
		t.Fatal(err)
	}
	rm := core.NewRelayManager(t.TempDir())
	t.Cleanup(func() { _ = rm.Close() })
	var f *nativeFormFixture
	for _, project := range []string{"a", "b"} {
		platform, err := New(map[string]any{"app_id": "provider-sync-" + project, "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "admin-" + project})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.privateChats = map[string]bool{"chat-" + project: true}
		agent := &providerNativeAgent{}
		e := core.NewEngine(project, agent, []core.Platform{p}, "", core.LangEnglish)
		e.SetAdminFrom("admin-" + project)
		e.SetRelayManager(rm)
		rm.RegisterEngine(project, e)
		p.handler = e.ReceiveMessage
		t.Cleanup(func() { _ = e.Stop() })
		convert := func(result *config.ProviderManageResult, err error) (*core.ProviderManageResult, error) {
			if err != nil {
				return nil, err
			}
			out := &core.ProviderManageResult{EditedName: result.EditedName}
			for _, provider := range result.Providers {
				out.Providers = append(out.Providers, core.ProviderConfig{Name: provider.Name, BaseURL: provider.BaseURL, APIKey: provider.APIKey, Model: provider.Model})
			}
			return out, nil
		}
		e.SetProviderManageFuncs(func() (*core.ProviderManageSnapshot, error) {
			snapshot, err := config.InspectProjectProviders(project)
			if err != nil {
				return nil, err
			}
			out := &core.ProviderManageSnapshot{ProjectName: project, Revision: snapshot.Revision}
			for _, item := range snapshot.Items {
				out.Items = append(out.Items, core.ProviderManageItem{Name: item.Name, BaseURL: item.BaseURL, HasAPIKey: item.HasAPIKey})
			}
			return out, nil
		}, func(req core.ProviderEditRequest) (*core.ProviderManageResult, error) {
			return convert(config.EditProjectProvider(project, config.ProviderEditRequest{Name: req.Name, BaseURL: req.BaseURL, APIKey: req.APIKey, ExpectedRevision: req.ExpectedRevision}))
		}, func(names []string, revision string) (*core.ProviderManageResult, error) {
			return convert(config.DeleteProjectProviders(project, names, revision))
		})
		e.SetProviderSyncFuncs(&core.ProviderSyncCallbacks{
			Prepare: func(req core.ProviderEditRequest, salt string) (providersync.Query, error) {
				return config.PrepareProviderSync(project, config.ProviderEditRequest{Name: req.Name, BaseURL: req.BaseURL, APIKey: req.APIKey, ExpectedRevision: req.ExpectedRevision}, salt)
			},
			Inspect: func(q providersync.Query) (*providersync.Match, error) { return config.InspectProviderSync(project, q) },
			Apply: func(q providersync.Query, match providersync.Match, key string) (*core.ProviderManageResult, error) {
				return convert(config.ApplyProviderSync(project, q, match, key))
			},
		})
		if project == "a" {
			f = &nativeFormFixture{p: p, engine: e, key: "feishu:chat-a:admin-a"}
		}
	}
	rm.SetInstanceAdmins([]core.RelayInstanceAdmin{{Project: "a", Platform: "feishu", User: "admin-a"}})
	open := func() map[string]any {
		t.Helper()
		selectCard := f.command(t, "/provider manage edit")
		selected := f.click(t, selectCard, "/provider manage edit-select", map[string]any{"provider": "0"})
		if selected.Card == nil {
			t.Fatal("selection failed", selected.Toast)
		}
		edit := nativeFormJSON(t, selected.Card.Data)
		field := nativeFormFind(edit, func(item map[string]any) bool { return item["name"] == "sync" })
		if field == nil || field["initial_option"] != "local" {
			t.Fatal("sync selector did not default to current project", field)
		}
		preview := f.click(t, edit, "/provider manage edit-submit", map[string]any{"base_url": "https://new.invalid", "api_key": "new-fixture-secret", "sync": "all"})
		if preview.Card == nil {
			t.Fatal("sync preview callback did not reach Engine", preview.Toast)
		}
		body, _ := json.Marshal(preview)
		if strings.Contains(string(body), "fixture-secret") || !strings.Contains(string(body), "api-b") {
			t.Fatal("sync preview leaked a key or omitted other project")
		}
		data, _ := os.ReadFile(config.ConfigPath)
		if strings.Contains(string(data), "new-fixture-secret") {
			t.Fatal("preview applied changes")
		}
		return nativeFormJSON(t, preview.Card.Data)
	}
	preview := open()
	f.click(t, preview, "/provider manage cancel", nil)
	preview = open()
	applied := f.click(t, preview, "/provider manage sync-confirm", nil)
	if applied.Card == nil {
		t.Fatal("sync confirmation failed", applied.Toast)
	}
	for _, project := range []string{"a", "b"} {
		snapshot, err := config.InspectProjectProviders(project)
		if err != nil || snapshot.Items[0].BaseURL != "https://new.invalid" || snapshot.Items[0].Model != "keep-model" {
			t.Fatal("callback did not synchronize matched project", project, err)
		}
	}
	before, _ := os.ReadFile(config.ConfigPath)
	duplicate := f.click(t, preview, "/provider manage sync-confirm", nil)
	after, _ := os.ReadFile(config.ConfigPath)
	if duplicate.Toast == nil || duplicate.Toast.Type != "error" || string(before) != string(after) {
		t.Fatal("duplicate confirmation wrote config")
	}
}
