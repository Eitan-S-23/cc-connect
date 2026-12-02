package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

type transferPlatform struct {
	messages []string
	files    []core.FileAttachment
}

func (*transferPlatform) Name() string                    { return "fixture" }
func (*transferPlatform) Start(core.MessageHandler) error { return nil }
func (*transferPlatform) Stop() error                     { return nil }
func (p *transferPlatform) Reply(_ context.Context, _ any, text string) error {
	p.messages = append(p.messages, text)
	return nil
}
func (p *transferPlatform) Send(ctx context.Context, r any, text string) error {
	return p.Reply(ctx, r, text)
}
func (p *transferPlatform) SendFile(_ context.Context, _ any, file core.FileAttachment) error {
	p.files = append(p.files, file)
	return nil
}

func TestProviderTransferRealConfigCallbacksRoundTrip(t *testing.T) {
	oldPath := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = oldPath })
	text := `[[providers]]
name="shared"
api_key="shared-key"
base_url="https://shared.invalid/v1"
models=[{model="model-a",alias="a"}]
[providers.codex]
wire_api="responses"
http_headers={"X-Test"="custom-header"}
[[projects]]
name="source"
[projects.agent]
type="codex"
provider_refs=["shared"]
[[projects]]
name="target"
[projects.agent]
type="codex"
[projects.agent.options]
provider="old"
[[projects.agent.providers]]
name="old"
api_key="old-key"
`
	if err := os.WriteFile(config.ConfigPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	makeEngine := func(name string) (*core.Engine, *stubProviderRefreshAgent, *transferPlatform) {
		a := &stubProviderRefreshAgent{activateOK: true, activeName: "old", providers: []core.ProviderConfig{{Name: "old", APIKey: "old-key"}}}
		p := &transferPlatform{}
		e := core.NewEngine(name, a, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
		e.SetAdminFrom("owner")
		wireProviderTransfer(e, name)
		t.Cleanup(func() { _ = e.Stop() })
		return e, a, p
	}
	source, _, sourceP := makeEngine("source")
	source.ReceiveMessage(sourceP, &core.Message{SessionKey: "fixture:source:owner", Platform: "fixture", UserID: "owner", Content: "/provider export"})
	if len(sourceP.files) != 1 {
		t.Fatal("no export delivered")
	}
	target, a, p := makeEngine("target")
	forward := func() {
		target.ReceiveMessage(p, &core.Message{SessionKey: "fixture:target:owner", Platform: "fixture", UserID: "owner", Files: sourceP.files})
	}
	forward()
	if !strings.Contains(strings.Join(p.messages, "\n"), "1 added, 0 skipped") {
		t.Fatal("real callback did not report import")
	}
	if len(a.providers) != 2 || a.providers[1].CodexWireAPI != "responses" || a.providers[1].Models[0].Alias != "a" || a.providers[1].CodexHTTPHeaders["X-Test"] != "custom-header" || a.activeName != "old" {
		t.Fatal("runtime settings did not round trip")
	}
	reloaded, _, err := config.GetProjectProviders("target")
	if err != nil || len(reloaded) != 2 || reloaded[1].APIKey != "shared-key" {
		t.Fatalf("persistent import missing: %v", err)
	}
	forward()
	if !strings.Contains(strings.Join(p.messages, "\n"), "0 added, 1 skipped") {
		t.Fatal("repeat forwarding was not idempotent")
	}
}

func TestProviderForceTransferRealConfigCallbacksReplaceAndPersist(t *testing.T) {
	oldPath := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = oldPath })
	text := `[[providers]]
name="shared"
api_key="shared-key"
base_url="https://shared.invalid/v1"
[providers.codex]
wire_api="responses"
http_headers={"X-Test"="custom-header"}
[[projects]]
name="source"
[projects.agent]
type="codex"
provider_refs=["shared"]
[[projects]]
name="target"
[projects.agent]
type="codex"
provider_refs=["shared"]
[projects.agent.options]
provider="old"
[[projects.agent.providers]]
name="old"
api_key="old-key"
`
	if err := os.WriteFile(config.ConfigPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	data, _, err := config.ExportProjectProviders("source")
	if err != nil {
		t.Fatal(err)
	}
	a := &stubProviderRefreshAgent{activateOK: true, activeName: "old", providers: []core.ProviderConfig{{Name: "old", APIKey: "old-key"}}}
	p := &transferPlatform{}
	e := core.NewEngine("target", a, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
	e.SetAdminFrom("owner")
	wireProviderTransfer(e, "target")
	t.Cleanup(func() { _ = e.Stop() })
	e.ReceiveMessage(p, &core.Message{SessionKey: "fixture:target:owner", Platform: "fixture", UserID: "owner", Content: "/provider import --force"})
	e.ReceiveMessage(p, &core.Message{SessionKey: "fixture:target:owner", Platform: "fixture", UserID: "owner", Files: []core.FileAttachment{{FileName: core.ProviderBundleFileName, Data: data}}})
	if !strings.Contains(strings.Join(p.messages, "\n"), "Force import complete") || len(a.providers) != 1 || a.activeName != "shared" || a.providers[0].CodexHTTPHeaders["X-Test"] != "custom-header" {
		t.Fatal("wired force import did not refresh runtime")
	}
	providers, active, err := config.GetProjectProviders("target")
	if err != nil || len(providers) != 1 || active != "shared" || providers[0].APIKey != "shared-key" {
		t.Fatalf("replacement not persisted: %v", err)
	}
}
