package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func transferConfig(t *testing.T, text string) string {
	t.Helper()
	previous := ConfigPath
	ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { ConfigPath = previous })
	if err := os.WriteFile(ConfigPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return ConfigPath
}

func transferBundle(t *testing.T, providers ...ProviderConfig) []byte {
	t.Helper()
	data, err := json.Marshal(ProviderBundle{Format: providerBundleFormat, Version: 1, Providers: providers})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProviderTransferRoundTripIncludesResolvedGlobalsAndFullSettings(t *testing.T) {
	t.Setenv("TRANSFER_TEST_KEY", "fixture-complete-key")
	path := transferConfig(t, `
[[providers]]
name = "shared"
api_key = "${TRANSFER_TEST_KEY}"
base_url = "https://default.invalid"
model = "default"
models = [{model = "default-model", alias = "default-alias"}]
agent_types = ["codex"]
endpoints = {codex = "https://codex.invalid/v1", claudecode = "https://claude.invalid"}
agent_models = {codex = "chosen-model"}
agent_model_lists = {codex = [{model = "chosen-model", alias = "chosen"}]}
thinking = "enabled"
env = { EXTRA = "two  spaces\nand a newline", TOKEN = "${TRANSFER_TEST_KEY}" }
[providers.codex]
wire_api = "responses"
http_headers = { "X-Test" = "header-secret" }
[[providers]]
name = "unrelated"
api_key = "do-not-export"
agent_types = ["claudecode"]
[[projects]]
name = "source"
[projects.agent]
type = "codex"
provider_refs = ["shared", "unrelated"]
[projects.agent.options]
work_dir = "/source-only-path"
provider = "shared"
[[projects.agent.providers]]
name = "local"
api_key = "local-key"
base_url = "https://local.invalid"
[[projects]]
name = "target"
[projects.agent]
type = "codex"
[projects.agent.options]
provider = "old"
[[projects.agent.providers]]
name = "old"
api_key = "old-key"
base_url = "https://old.invalid"
`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data, count, err := ExportProjectProviders("source")
	if err != nil || count != 2 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	for _, forbidden := range []string{"source-only-path", "do-not-export", "${TRANSFER_TEST_KEY}"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("export includes nonportable/unrelated value %q", forbidden)
		}
	}
	unchanged, err := os.ReadFile(path)
	if err != nil || string(unchanged) != string(before) {
		t.Fatal("export modified source config")
	}
	var bundle ProviderBundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		t.Fatal(err)
	}
	shared := bundle.Providers[0]
	if shared.APIKey != "fixture-complete-key" || shared.BaseURL != "https://codex.invalid/v1" || shared.Model != "chosen-model" || shared.Models[0].Alias != "chosen" || shared.Env["EXTRA"] != "two  spaces\nand a newline" || shared.Codex.HTTPHeaders["X-Test"] != "header-secret" {
		t.Fatal("export lost provider fields")
	}
	result, err := ImportProjectProviders("target", [][]byte{data})
	if err != nil || len(result.Added) != 2 {
		t.Fatalf("import failed: %v", err)
	}
	cfg, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	target := cfg.Projects[1]
	if !reflect.DeepEqual(target.Agent.Providers[1:], bundle.Providers) {
		t.Fatal("saved providers did not round trip")
	}
	if target.Agent.Options["provider"] != "old" || len(cfg.Projects[0].Agent.ProviderRefs) != 2 || len(cfg.Projects[0].Agent.Providers) != 1 || cfg.Providers[0].APIKey != "${TRANSFER_TEST_KEY}" {
		t.Fatal("import modified source refs, env placeholders, or target selection")
	}
	afterExport, _, err := ExportProjectProviders("source")
	if err != nil || string(afterExport) != string(data) {
		t.Fatal("source export changed after target import")
	}
}

func TestProviderTransferDeduplicatesNamesAndCredentialsAcrossRefsAndBatch(t *testing.T) {
	t.Setenv("TRANSFER_DUP_KEY", "shared-key")
	transferConfig(t, `
[[providers]]
name = "shared"
api_key = "${TRANSFER_DUP_KEY}"
base_url = "https://shared.invalid/v1/"
[[projects]]
name = "target"
[projects.agent]
type = "codex"
provider_refs = ["shared"]
[[projects.agent.providers]]
name = "local"
api_key = "local-key"
base_url = "https://local.invalid"
`)
	data := transferBundle(t,
		ProviderConfig{Name: "shared", APIKey: "different", BaseURL: "https://different.invalid"},
		ProviderConfig{Name: "renamed-shared", APIKey: "shared-key", BaseURL: "https://shared.invalid/v1"},
		ProviderConfig{Name: "new", APIKey: "new-key", BaseURL: "https://new.invalid"},
		ProviderConfig{Name: "new", APIKey: "another-key", BaseURL: "https://another.invalid"},
		ProviderConfig{Name: "renamed-new", APIKey: "new-key", BaseURL: "https://new.invalid/"},
		ProviderConfig{Name: "same-key-other-url", APIKey: "new-key", BaseURL: "https://other.invalid"},
		ProviderConfig{Name: "same-url-other-key", APIKey: "another-key", BaseURL: "https://new.invalid"},
	)
	result, err := ImportProjectProviders("target", [][]byte{data})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Added, []string{"new", "same-key-other-url", "same-url-other-key"}) || !reflect.DeepEqual(result.SkippedName, []string{"shared", "new"}) || !reflect.DeepEqual(result.SkippedCredentials, []string{"renamed-shared", "renamed-new"}) {
		t.Fatalf("unexpected dedup counts: added=%d names=%d credentials=%d", len(result.Added), len(result.SkippedName), len(result.SkippedCredentials))
	}
	before, err := os.ReadFile(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	result, err = ImportProjectProviders("target", [][]byte{data})
	if err != nil || len(result.Added) != 0 {
		t.Fatalf("repeat import was not idempotent: %v", err)
	}
	after, err := os.ReadFile(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("all-skipped import rewrote config")
	}
}

func TestProviderTransferRejectsInvalidBatchWithoutPartialWrite(t *testing.T) {
	transferConfig(t, "[[projects]]\nname='target'\n[projects.agent]\ntype='codex'\n")
	good := transferBundle(t, ProviderConfig{Name: "valid", APIKey: "valid-key"})
	before, err := os.ReadFile(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	invalid := [][]byte{
		[]byte(`{"format":"cc-connect-providers","version":2,"providers":[]}`),
		[]byte(`{"format":"other","version":1,"providers":[]}`),
		[]byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":""}]}`),
		[]byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":"x","secret-as-unknown-key":true}]}`),
		[]byte(string(good) + " {}"),
		[]byte(`{"format":"cc-connect-providers","version":1,"providers":[`),
		make([]byte, maxProviderBundleBytes+1),
	}
	for i, bad := range invalid {
		result, err := ImportProjectProviders("target", [][]byte{good, bad})
		if err == nil || result != nil {
			t.Fatalf("case %d: invalid bundle accepted", i)
		}
		if strings.Contains(err.Error(), "secret-as-unknown-key") {
			t.Fatal("parser error exposed input")
		}
		after, err := os.ReadFile(ConfigPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Fatalf("case %d: partially wrote invalid batch", i)
		}
	}
}

func TestProviderTransferConcurrentImportsDoNotLoseEntries(t *testing.T) {
	transferConfig(t, "[[projects]]\nname='target'\n[projects.agent]\ntype='codex'\n")
	var wg sync.WaitGroup
	for _, name := range []string{"one", "two", "three"} {
		data := transferBundle(t, ProviderConfig{Name: name, APIKey: name})
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ImportProjectProviders("target", [][]byte{data}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	cfg, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Projects[0].Agent.Providers) != 3 {
		t.Fatal("concurrent import lost providers")
	}
}

func TestProviderTransferInlineOverridesGlobalAndResolvesEnvKey(t *testing.T) {
	t.Setenv("TRANSFER_CODEX_KEY", "codex-real-key")
	transferConfig(t, `
[[providers]]
name="overridden"
api_key="global-secret"
[[projects]]
name="source"
[projects.agent]
type="codex"
provider_refs=["overridden"]
[[projects.agent.providers]]
name="overridden"
base_url="https://local.invalid"
[projects.agent.providers.codex]
env_key="TRANSFER_CODEX_KEY"
wire_api="responses"
`)
	data, count, err := ExportProjectProviders("source")
	if err != nil || count != 1 || strings.Contains(string(data), "global-secret") {
		t.Fatalf("override export failed: %v", err)
	}
	var bundle ProviderBundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.Providers[0].APIKey != "codex-real-key" || bundle.Providers[0].Codex.EnvKey != "TRANSFER_CODEX_KEY" {
		t.Fatal("env-key credential was not made portable")
	}
}

func TestProviderTransferSaveFailureLeavesOriginalConfigIntact(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux /proc/self/fd")
	}
	path := transferConfig(t, "[[projects]]\nname='target'\n[projects.agent]\ntype='codex'\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	// Read through an open descriptor: loading succeeds, but atomic replacement
	// cannot create a temporary file in /proc/self/fd (even when tests run as root).
	ConfigPath = fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	result, err := ImportProjectProviders("target", [][]byte{transferBundle(t, ProviderConfig{Name: "new", APIKey: "new-key"})})
	if err == nil || result != nil {
		t.Fatal("failed save reported successful import")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("failed save modified original config")
	}
}
