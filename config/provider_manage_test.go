package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestEditAgyProviderReplacesEffectiveEnvironmentWithoutLosingBlankKey(t *testing.T) {
	transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "antigravity"
[[projects.agent.providers]]
name = "api"
base_url = "https://old-field.invalid"
[projects.agent.providers.env]
GOOGLE_GEMINI_BASE_URL = "https://old-env.invalid"
GEMINI_API_KEY = "fixture-env-key"
`)
	snapshot, err := InspectProjectProviders("target")
	if err != nil || snapshot.Items[0].BaseURL != "https://old-env.invalid" || !snapshot.Items[0].HasAPIKey {
		t.Fatal("Agy's effective environment was not represented", err)
	}
	result, err := EditProjectProvider("target", ProviderEditRequest{Name: "api", BaseURL: "https://new.invalid", ExpectedRevision: snapshot.Revision})
	if err != nil {
		t.Fatal(err)
	}
	p := result.Providers[0]
	if p.BaseURL != "https://new.invalid" || p.Env["GOOGLE_GEMINI_BASE_URL"] != p.BaseURL || p.Env["GEMINI_API_KEY"] != "fixture-env-key" {
		t.Fatal("URL edit changed authentication or left the old endpoint effective")
	}
	snapshot, err = InspectProjectProviders("target")
	if err != nil {
		t.Fatal(err)
	}
	result, err = EditProjectProvider("target", ProviderEditRequest{Name: "api", BaseURL: "https://new.invalid", APIKey: "fixture-new-key", ExpectedRevision: snapshot.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if result.Providers[0].APIKey != "fixture-new-key" || result.Providers[0].Env["GEMINI_API_KEY"] != "" {
		t.Fatal("old environment key still overrides the edited key")
	}
}

func TestInspectProjectProvidersSecretFreeAndSharedScope(t *testing.T) {
	t.Setenv("MANAGE_SHARED_KEY", "fixture-shared-secret")
	path := transferConfig(t, `
[[providers]]
name = "shared"
api_key = "${MANAGE_SHARED_KEY}"
base_url = "https://default.invalid"
endpoints = { codex = "https://codex.invalid/v1", claudecode = "https://claude.invalid" }
agent_models = { codex = "codex-model" }
[providers.codex]
wire_api = "responses"
http_headers = { "X-Secret" = "fixture-header-secret" }

[[providers]]
name = "shadowed"
api_key = "fixture-global-shadow-secret"
base_url = "https://global-shadow.invalid"

[[providers]]
name = "claude-only"
api_key = "fixture-claude-secret"
agent_types = ["claudecode"]

[[projects]]
name = "target"
[projects.agent]
type = "codex"
provider_refs = ["shared", "shadowed", "claude-only"]
[projects.agent.options]
provider = "local"
[[projects.agent.providers]]
name = "local"
api_key = "fixture-local-secret"
base_url = "https://local.invalid/v1"
model = "local-model"
[[projects.agent.providers]]
name = "shadowed"
api_key = "fixture-override-secret"
base_url = "https://override-shadow.invalid/v1"

[[projects]]
name = "other"
[projects.agent]
type = "codex"
provider_refs = ["shared", "shadowed"]
`)

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	snap, err := InspectProjectProviders("target")
	if err != nil {
		t.Fatalf("InspectProjectProviders failed: %v", err)
	}
	if snap.ProjectName != "target" || snap.AgentType != "codex" || snap.ActiveProvider != "local" {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 effective items, got %d: %+v", len(snap.Items), snap.Items)
	}

	byName := make(map[string]ProviderManageItem, len(snap.Items))
	for _, item := range snap.Items {
		byName[item.Name] = item
	}

	shared := byName["shared"]
	if !shared.Shared || shared.LocalOverride || shared.Active || !shared.HasAPIKey ||
		shared.BaseURL != "https://codex.invalid/v1" || shared.Model != "codex-model" ||
		!reflect.DeepEqual(shared.OtherProjects, []string{"other"}) {
		t.Fatalf("unexpected shared item: %+v", shared)
	}

	local := byName["local"]
	if local.Shared || local.LocalOverride || !local.Active || !local.HasAPIKey ||
		local.BaseURL != "https://local.invalid/v1" || len(local.OtherProjects) != 0 {
		t.Fatalf("unexpected local item: %+v", local)
	}

	shadowed := byName["shadowed"]
	if shadowed.Shared || !shadowed.LocalOverride || shadowed.Active || !shadowed.HasAPIKey ||
		shadowed.BaseURL != "https://override-shadow.invalid/v1" ||
		!reflect.DeepEqual(shadowed.OtherProjects, []string{"other"}) {
		t.Fatalf("unexpected shadowed item: %+v", shadowed)
	}

	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"fixture-shared-secret",
		"fixture-header-secret",
		"fixture-global-shadow-secret",
		"fixture-claude-secret",
		"fixture-local-secret",
		"fixture-override-secret",
		"MANAGE_SHARED_KEY",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("snapshot leaked secret %q", secret)
		}
	}

	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("InspectProjectProviders modified config.toml")
	}
}

func TestEditProjectProviderLocalPreservesBlankKeyAndUpdatesKey(t *testing.T) {
	t.Setenv("LOCAL_EDIT_KEY", "fixture-env-secret")
	transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "codex"
[projects.agent.options]
provider = "local"
work_dir = "/keep-workdir"
[[projects.agent.providers]]
name = "local"
api_key = "${LOCAL_EDIT_KEY}"
base_url = "https://old.invalid/v1"
endpoints = { codex = "https://old-endpoint.invalid/v1" }
model = "keep-model"
env = { EXTRA = "keep-extra" }
[projects.agent.providers.codex]
wire_api = "responses"
env_key = "CODEX_FALLBACK_KEY"
http_headers = { "X-Custom" = "keep-header" }
`)

	// Edit URL only (blank API key preserves existing key/placeholder and Codex env_key).
	res, err := EditProjectProvider("target", ProviderEditRequest{
		Name:    "local",
		BaseURL: "https://updated.invalid/v2",
		APIKey:  "",
	})
	if err != nil {
		t.Fatalf("EditProjectProvider (blank key) failed: %v", err)
	}
	if res.CreatedLocalOverride || res.EditedName != "local" || res.ActiveProvider != "local" {
		t.Fatalf("unexpected edit result: %+v", res)
	}
	if len(res.Providers) != 1 || res.Providers[0].BaseURL != "https://updated.invalid/v2" ||
		res.Providers[0].APIKey != "fixture-env-secret" || res.Providers[0].Model != "keep-model" ||
		res.Providers[0].Env["EXTRA"] != "keep-extra" || res.Providers[0].Codex == nil ||
		res.Providers[0].Codex.WireAPI != "responses" || res.Providers[0].Codex.HTTPHeaders["X-Custom"] != "keep-header" {
		t.Fatalf("resolved provider did not preserve fields: %+v", res.Providers)
	}

	cfg, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	saved := cfg.Projects[0].Agent.Providers[0]
	if saved.APIKey != "${LOCAL_EDIT_KEY}" || saved.BaseURL != "https://updated.invalid/v2" ||
		saved.Codex == nil || saved.Codex.EnvKey != "CODEX_FALLBACK_KEY" ||
		cfg.Projects[0].Agent.Options["work_dir"] != "/keep-workdir" {
		t.Fatalf("blank key edit corrupted raw config: %+v", saved)
	}

	// Edit URL and explicit new API key.
	res2, err := EditProjectProvider("target", ProviderEditRequest{
		Name:    "local",
		BaseURL: "https://updated2.invalid/v3",
		APIKey:  "sk-new-explicit-key",
	})
	if err != nil {
		t.Fatalf("EditProjectProvider (explicit key) failed: %v", err)
	}
	if len(res2.Providers) != 1 || res2.Providers[0].BaseURL != "https://updated2.invalid/v3" ||
		res2.Providers[0].APIKey != "sk-new-explicit-key" {
		t.Fatalf("explicit key edit did not apply: %+v", res2.Providers)
	}
	cfg2, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	saved2 := cfg2.Projects[0].Agent.Providers[0]
	if saved2.APIKey != "sk-new-explicit-key" || saved2.Codex == nil || saved2.Codex.EnvKey != "" ||
		saved2.Codex.WireAPI != "responses" || saved2.Codex.HTTPHeaders["X-Custom"] != "keep-header" {
		t.Fatalf("explicit key edit did not update key/codex cleanly: %+v", saved2)
	}
}

func TestEditProjectProviderSharedCreatesLocalOverrideWithoutTouchingGlobalOrOthers(t *testing.T) {
	t.Setenv("SHARED_EDIT_KEY", "fixture-shared-secret")
	transferConfig(t, `
[[providers]]
name = "shared"
api_key = "${SHARED_EDIT_KEY}"
base_url = "https://global-default.invalid"
endpoints = { codex = "https://global-codex.invalid/v1", claudecode = "https://global-claude.invalid" }
agent_models = { codex = "codex-model" }
agent_model_lists = { codex = [{ model = "codex-model", alias = "cm" }] }
thinking = "enabled"
env = { FLAG = "1" }
[providers.codex]
wire_api = "responses"
http_headers = { "X-Team" = "alpha" }

[[projects]]
name = "target"
[projects.agent]
type = "codex"
provider_refs = ["shared"]
[projects.agent.options]
provider = "shared"

[[projects]]
name = "other"
[projects.agent]
type = "codex"
provider_refs = ["shared"]
[projects.agent.options]
provider = "shared"
`)

	before, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}

	res, err := EditProjectProvider("target", ProviderEditRequest{
		Name:    "shared",
		BaseURL: "https://target-override.invalid/v1",
		APIKey:  "", // keep original env placeholder key
	})
	if err != nil {
		t.Fatalf("EditProjectProvider on shared ref failed: %v", err)
	}
	if !res.CreatedLocalOverride || res.EditedName != "shared" || res.ActiveProvider != "shared" {
		t.Fatalf("unexpected shared edit result: %+v", res)
	}
	if len(res.Providers) != 1 || res.Providers[0].BaseURL != "https://target-override.invalid/v1" ||
		res.Providers[0].APIKey != "fixture-shared-secret" || res.Providers[0].Model != "codex-model" ||
		len(res.Providers[0].Models) != 1 || res.Providers[0].Models[0].Alias != "cm" ||
		res.Providers[0].Thinking != "enabled" || res.Providers[0].Env["FLAG"] != "1" ||
		res.Providers[0].Codex == nil || res.Providers[0].Codex.HTTPHeaders["X-Team"] != "alpha" {
		t.Fatalf("local override lost resolved provider settings: %+v", res.Providers)
	}

	after, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Providers, after.Providers) {
		t.Fatal("editing shared provider modified global [[providers]]")
	}
	if !reflect.DeepEqual(before.Projects[1], after.Projects[1]) {
		t.Fatal("editing shared provider modified another project")
	}
	target := after.Projects[0]
	if len(target.Agent.ProviderRefs) != 0 || len(target.Agent.Providers) != 1 {
		t.Fatalf("expected ref unlinked and 1 local override, got refs=%v providers=%v", target.Agent.ProviderRefs, target.Agent.Providers)
	}
	if target.Agent.Providers[0].APIKey != "${SHARED_EDIT_KEY}" || target.Agent.Providers[0].BaseURL != "https://target-override.invalid/v1" {
		t.Fatalf("local override did not preserve env placeholder or new URL: %+v", target.Agent.Providers[0])
	}

	otherEffective, err := effectiveProjectProviders(after, "other")
	if err != nil || len(otherEffective) != 1 || otherEffective[0].BaseURL != "https://global-codex.invalid/v1" {
		t.Fatalf("other project effective provider changed: %+v err=%v", otherEffective, err)
	}
}

func TestDeleteProjectProvidersBatchAtomicLocalAndShared(t *testing.T) {
	transferConfig(t, `
[[providers]]
name = "shared"
api_key = "global-shared-key"
base_url = "https://shared.invalid/v1"

[[providers]]
name = "shadowed"
api_key = "global-shadow-key"
base_url = "https://global-shadow.invalid/v1"

[[projects]]
name = "target"
[projects.agent]
type = "codex"
provider_refs = ["shared", "shadowed"]
[projects.agent.options]
provider = "local-a"
work_dir = "/keep-workdir"
[[projects.agent.providers]]
name = "local-a"
api_key = "key-a"
base_url = "https://a.invalid/v1"
[[projects.agent.providers]]
name = "local-b"
api_key = "key-b"
base_url = "https://b.invalid/v1"
[[projects.agent.providers]]
name = "shadowed"
api_key = "override-shadow-key"
base_url = "https://override-shadow.invalid/v1"
[[projects.agent.providers]]
name = "keep"
api_key = "key-keep"
base_url = "https://keep.invalid/v1"

[[projects]]
name = "other"
[projects.agent]
type = "codex"
provider_refs = ["shared", "shadowed"]
[projects.agent.options]
provider = "shared"
`)

	before, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}

	// Delete active local, shadowed override (must remove both inline and ref!), and shared ref.
	res, err := DeleteProjectProviders("target", []string{"local-a", "shadowed", "shared", "shared"})
	if err != nil {
		t.Fatalf("DeleteProjectProviders failed: %v", err)
	}
	if !reflect.DeepEqual(res.Deleted, []string{"local-a", "shadowed", "shared"}) {
		t.Fatalf("unexpected Deleted: %v", res.Deleted)
	}
	if !reflect.DeepEqual(res.DeletedLocal, []string{"local-a", "shadowed"}) {
		t.Fatalf("unexpected DeletedLocal: %v", res.DeletedLocal)
	}
	if !reflect.DeepEqual(res.UnlinkedShared, []string{"shared"}) {
		t.Fatalf("unexpected UnlinkedShared: %v", res.UnlinkedShared)
	}
	if !res.ActiveChanged || res.ActiveProvider != "local-b" || len(res.Providers) != 2 {
		t.Fatalf("unexpected remaining/active state: %+v", res)
	}
	for _, p := range res.Providers {
		if p.Name == "shadowed" || p.Name == "shared" || p.Name == "local-a" {
			t.Fatalf("deleted provider %q resurfaced in remaining list", p.Name)
		}
	}

	after, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Providers, after.Providers) || !reflect.DeepEqual(before.Projects[1], after.Projects[1]) {
		t.Fatal("batch delete modified global [[providers]] or another project")
	}
	if len(after.Projects[0].Agent.ProviderRefs) != 0 || after.Projects[0].Agent.Options["provider"] != "local-b" ||
		after.Projects[0].Agent.Options["work_dir"] != "/keep-workdir" {
		t.Fatalf("unexpected target config after partial batch delete: %+v", after.Projects[0].Agent)
	}

	// Now delete all remaining providers; active selection must clear cleanly.
	resAll, err := DeleteProjectProviders("target", []string{"local-b", "keep"})
	if err != nil {
		t.Fatalf("deleting remaining providers failed: %v", err)
	}
	if len(resAll.Providers) != 0 || resAll.ActiveProvider != "" || !resAll.ActiveChanged {
		t.Fatalf("unexpected empty result: %+v", resAll)
	}
	afterAll, err := loadLocked()
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := afterAll.Projects[0].Agent.Options["provider"]; exists {
		t.Fatal("dangling active provider key remained after deleting all providers")
	}
	if afterAll.Projects[0].Agent.Options["work_dir"] != "/keep-workdir" {
		t.Fatal("unrelated agent option was lost")
	}
}

func TestProviderManageAtomicRejectionsAndSaveFailure(t *testing.T) {
	path := transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "codex"
[projects.agent.options]
provider = "one"
[[projects.agent.providers]]
name = "one"
api_key = "key-one"
base_url = "https://one.invalid/v1"
[[projects.agent.providers]]
name = "two"
api_key = "key-two"
base_url = "https://two.invalid/v1"
`)

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Edit validation rejections (including ensuring key with newline is never echoed in error).
	for _, req := range []ProviderEditRequest{
		{Name: "", BaseURL: "https://ok.invalid"},
		{Name: "missing", BaseURL: "https://ok.invalid"},
		{Name: "one", BaseURL: ""},
		{Name: "one", BaseURL: "file:///etc/passwd"},
		{Name: "one", BaseURL: "https://user:pass@ok.invalid"},
		{Name: "one", BaseURL: "https://ok.invalid/?q=1"},
		{Name: "one", BaseURL: "https://ok.invalid", APIKey: "secret-bad\nkey"},
	} {
		res, err := EditProjectProvider("target", req)
		if err == nil || res != nil {
			t.Fatalf("expected error for %+v, got res=%+v err=%v", req, res, err)
		}
		if strings.Contains(err.Error(), "secret-bad") {
			t.Fatalf("validation error leaked secret: %v", err)
		}
	}
	if _, err := EditProjectProvider("missing-project", ProviderEditRequest{Name: "one", BaseURL: "https://ok.invalid"}); err == nil {
		t.Fatal("expected error for nonexistent project")
	}

	// Batch delete rejections must be all-or-nothing ("one" must NOT be deleted when "missing" is invalid).
	for _, batch := range [][]string{
		nil,
		{},
		{""},
		{"one", "missing"},
		{"one", "bad\nname"},
	} {
		res, err := DeleteProjectProviders("target", batch)
		if err == nil || res != nil {
			t.Fatalf("expected batch delete rejection for %v, got res=%+v err=%v", batch, res, err)
		}
	}
	if _, err := DeleteProjectProviders("missing-project", []string{"one"}); err == nil {
		t.Fatal("expected error for nonexistent project delete")
	}

	afterRejections, err := os.ReadFile(path)
	if err != nil || !reflect.DeepEqual(before, afterRejections) {
		t.Fatal("rejected manage operations modified config.toml")
	}

	// Atomic save failure check (same technique as config/provider_transfer_test.go).
	if runtime.GOOS != "linux" {
		return
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	ConfigPath = fmt.Sprintf("/proc/self/fd/%d", file.Fd())

	if res, err := EditProjectProvider("target", ProviderEditRequest{Name: "one", BaseURL: "https://new.invalid/v1"}); err == nil || res != nil {
		t.Fatal("failed save reported successful edit")
	}
	if res, err := DeleteProjectProviders("target", []string{"one"}); err == nil || res != nil {
		t.Fatal("failed save reported successful batch delete")
	}

	afterSaveFailure, err := os.ReadFile(path)
	if err != nil || string(afterSaveFailure) != string(before) {
		t.Fatal("failed save modified original config.toml")
	}
}

func TestProviderManageRevisionCASRejectsKeyOnlySameNameAndActiveFallbackChanges(t *testing.T) {
	t.Run("key-only change invalidates edit and delete", func(t *testing.T) {
		path := transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "one"
[[projects.agent.providers]]
name = "one"
api_key = "old-secret-key"
base_url = "https://one.invalid/v1"
[[projects.agent.providers]]
name = "two"
api_key = "two-secret-key"
base_url = "https://two.invalid/v1"
`)
		snap1, err := InspectProjectProviders("target")
		if err != nil || snap1.Revision == "" {
			t.Fatalf("InspectProjectProviders failed: snap=%+v err=%v", snap1, err)
		}
		if strings.Contains(snap1.Revision, "old-secret-key") || strings.Contains(snap1.Revision, "two-secret-key") {
			t.Fatal("revision exposed raw secret")
		}
		// Another actor rotates only the API key (URL unchanged).
		if _, err := EditProjectProvider("target", ProviderEditRequest{
			Name:             "one",
			BaseURL:          "https://one.invalid/v1",
			APIKey:           "rotated-secret-key",
			ExpectedRevision: snap1.Revision,
		}); err != nil {
			t.Fatalf("initial CAS edit failed: %v", err)
		}
		afterRotate, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		// Stale edit and stale delete using snap1.Revision must both fail with CAS mismatch and leave disk intact.
		if res, err := EditProjectProvider("target", ProviderEditRequest{
			Name:             "one",
			BaseURL:          "https://stale.invalid/v1",
			APIKey:           "stale-overwrite-key",
			ExpectedRevision: snap1.Revision,
		}); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch on stale edit, got res=%+v err=%v", res, err)
		}
		if res, err := DeleteProjectProviders("target", []string{"one"}, snap1.Revision); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch on stale delete, got res=%+v err=%v", res, err)
		}
		unchanged, err := os.ReadFile(path)
		if err != nil || string(unchanged) != string(afterRotate) {
			t.Fatal("CAS failure modified config.toml")
		}
	})

	t.Run("referenced global key change invalidates revision", func(t *testing.T) {
		path := transferConfig(t, `
[[providers]]
name = "shared"
api_key = "global-secret-v1"
base_url = "https://shared.invalid/v1"
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
provider_refs = ["shared"]
`)
		snap1, err := InspectProjectProviders("target")
		if err != nil {
			t.Fatal(err)
		}
		// Mutate only global provider's api_key externally.
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mutated := strings.Replace(string(raw), "global-secret-v1", "global-secret-v2", 1)
		if err := os.WriteFile(path, []byte(mutated), 0600); err != nil {
			t.Fatal(err)
		}

		if res, err := EditProjectProvider("target", ProviderEditRequest{
			Name:             "shared",
			BaseURL:          "https://override.invalid/v1",
			ExpectedRevision: snap1.Revision,
		}); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch after global key change, got res=%+v err=%v", res, err)
		}
		if res, err := DeleteProjectProviders("target", []string{"shared"}, snap1.Revision); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch on delete after global key change, got res=%+v err=%v", res, err)
		}
	})

	t.Run("same-name replacement invalidates stale delete preview", func(t *testing.T) {
		path := transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "one"
[[projects.agent.providers]]
name = "one"
api_key = "original-key"
base_url = "https://old.invalid/v1"
`)
		snap1, err := InspectProjectProviders("target")
		if err != nil {
			t.Fatal(err)
		}
		// Recreate "one" under the same name with new URL/key.
		recreated := `
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "one"
[[projects.agent.providers]]
name = "one"
api_key = "recreated-key"
base_url = "https://recreated.invalid/v1"
`
		if err := os.WriteFile(path, []byte(recreated), 0600); err != nil {
			t.Fatal(err)
		}
		if res, err := DeleteProjectProviders("target", []string{"one"}, snap1.Revision); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch after same-name replacement, got res=%+v err=%v", res, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != recreated {
			t.Fatal("stale delete removed same-name recreated provider")
		}
	})

	t.Run("active and fallback order changes invalidate stale delete preview", func(t *testing.T) {
		path := transferConfig(t, `
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "a"
[[projects.agent.providers]]
name = "a"
api_key = "key-a"
base_url = "https://a.invalid/v1"
[[projects.agent.providers]]
name = "b"
api_key = "key-b"
base_url = "https://b.invalid/v1"
[[projects.agent.providers]]
name = "c"
api_key = "key-c"
base_url = "https://c.invalid/v1"
`)
		snap1, err := InspectProjectProviders("target")
		if err != nil {
			t.Fatal(err)
		}
		// Change active provider from "a" to "b".
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		activeChanged := strings.Replace(string(raw), `provider = "a"`, `provider = "b"`, 1)
		if err := os.WriteFile(path, []byte(activeChanged), 0600); err != nil {
			t.Fatal(err)
		}
		if res, err := DeleteProjectProviders("target", []string{"a"}, snap1.Revision); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch after active change, got res=%+v err=%v", res, err)
		}

		snap2, err := InspectProjectProviders("target")
		if err != nil {
			t.Fatal(err)
		}
		// Swap fallback order ("c" before "b") so deleting "a" would switch to a different fallback.
		reordered := `
[[projects]]
name = "target"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "b"
[[projects.agent.providers]]
name = "a"
api_key = "key-a"
base_url = "https://a.invalid/v1"
[[projects.agent.providers]]
name = "c"
api_key = "key-c"
base_url = "https://c.invalid/v1"
[[projects.agent.providers]]
name = "b"
api_key = "key-b"
base_url = "https://b.invalid/v1"
`
		if err := os.WriteFile(path, []byte(reordered), 0600); err != nil {
			t.Fatal(err)
		}
		if res, err := DeleteProjectProviders("target", []string{"b"}, snap2.Revision); !errors.Is(err, ErrProviderManageRevisionMismatch) || res != nil {
			t.Fatalf("expected revision mismatch after fallback reorder, got res=%+v err=%v", res, err)
		}

		// Fresh revision succeeds atomically.
		snap3, err := InspectProjectProviders("target")
		if err != nil {
			t.Fatal(err)
		}
		res, err := DeleteProjectProviders("target", []string{"b"}, snap3.Revision)
		if err != nil || res == nil || res.ActiveProvider != "a" || !res.ActiveChanged {
			t.Fatalf("delete with fresh revision failed: res=%+v err=%v", res, err)
		}
	})
}

func TestEditProjectProviderReconcilesAndRejectsAdapterEnvOverrides(t *testing.T) {
	t.Run("claudecode clears url env on url edit and auth env only when key provided", func(t *testing.T) {
		transferConfig(t, `
[[projects]]
name = "claude-proj"
[projects.agent]
type = "claudecode"
[projects.agent.options]
provider = "relay"
[[projects.agent.providers]]
name = "relay"
api_key = "field-key-old"
base_url = "https://field-old.invalid/v1"
env = { ANTHROPIC_BASE_URL = "https://env-old.invalid/v1", ANTHROPIC_API_KEY = "env-api-key", ANTHROPIC_AUTH_TOKEN = "env-auth-token", KEEP_ME = "yes" }
`)
		snap, err := InspectProjectProviders("claude-proj")
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) != 1 || snap.Items[0].BaseURL != "https://env-old.invalid/v1" || !snap.Items[0].HasAPIKey {
			t.Fatalf("inspect did not reflect effective claudecode env URL/key: %+v", snap.Items)
		}

		// URL-only edit (blank key): must remove ANTHROPIC_BASE_URL so new BaseURL takes effect,
		// while preserving ALL existing auth (field APIKey + env ANTHROPIC_API_KEY + ANTHROPIC_AUTH_TOKEN).
		res1, err := EditProjectProvider("claude-proj", ProviderEditRequest{
			Name:             "relay",
			BaseURL:          "https://updated.invalid/v2",
			APIKey:           "",
			ExpectedRevision: snap.Revision,
		})
		if err != nil {
			t.Fatalf("claudecode URL-only edit failed: %v", err)
		}
		p1 := res1.Providers[0]
		if p1.BaseURL != "https://updated.invalid/v2" || p1.APIKey != "field-key-old" ||
			p1.Env["ANTHROPIC_BASE_URL"] != "" || p1.Env["ANTHROPIC_API_KEY"] != "env-api-key" ||
			p1.Env["ANTHROPIC_AUTH_TOKEN"] != "env-auth-token" || p1.Env["KEEP_ME"] != "yes" {
			t.Fatalf("claudecode URL-only edit did not reconcile env properly: %+v", p1)
		}

		// Explicit new key: must remove ANTHROPIC_API_KEY and ANTHROPIC_AUTH_TOKEN overrides too.
		snap2, err := InspectProjectProviders("claude-proj")
		if err != nil {
			t.Fatal(err)
		}
		res2, err := EditProjectProvider("claude-proj", ProviderEditRequest{
			Name:             "relay",
			BaseURL:          "https://updated2.invalid/v3",
			APIKey:           "sk-new-claude",
			ExpectedRevision: snap2.Revision,
		})
		if err != nil {
			t.Fatalf("claudecode URL+Key edit failed: %v", err)
		}
		p2 := res2.Providers[0]
		if p2.BaseURL != "https://updated2.invalid/v3" || p2.APIKey != "sk-new-claude" ||
			p2.Env["ANTHROPIC_BASE_URL"] != "" || p2.Env["ANTHROPIC_API_KEY"] != "" ||
			p2.Env["ANTHROPIC_AUTH_TOKEN"] != "" || p2.Env["KEEP_ME"] != "yes" {
			t.Fatalf("claudecode URL+Key edit left stale auth env overrides: %+v", p2)
		}
	})

	t.Run("claudecode rejects bedrock and custom auth header key edits", func(t *testing.T) {
		path := transferConfig(t, `
[[projects]]
name = "claude-cloud"
[projects.agent]
type = "claudecode"
[[projects.agent.providers]]
name = "bedrock"
base_url = "https://bedrock.invalid"
env = { CLAUDE_CODE_USE_BEDROCK = "1", AWS_REGION = "us-east-1" }
[[projects.agent.providers]]
name = "custom-hdr"
base_url = "https://hdr.invalid"
api_key = "old-key"
env = { ANTHROPIC_CUSTOM_HEADERS = "Authorization: Bearer static" }
`)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := EditProjectProvider("claude-cloud", ProviderEditRequest{
			Name:    "bedrock",
			BaseURL: "https://other.invalid/v1",
		}); !errors.Is(err, ErrProviderManageUnsupportedOverride) || res != nil {
			t.Fatalf("expected unsupported override for bedrock, got res=%+v err=%v", res, err)
		}
		if res, err := EditProjectProvider("claude-cloud", ProviderEditRequest{
			Name:    "custom-hdr",
			BaseURL: "https://hdr-new.invalid/v1",
			APIKey:  "new-key",
		}); !errors.Is(err, ErrProviderManageUnsupportedOverride) || res != nil {
			t.Fatalf("expected unsupported override for custom headers key edit, got res=%+v err=%v", res, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(before) {
			t.Fatal("rejected claudecode overrides modified config.toml")
		}
	})

	t.Run("gemini updates GOOGLE_GEMINI_BASE_URL and reconciles GEMINI_API_KEY/GOOGLE_API_KEY", func(t *testing.T) {
		transferConfig(t, `
[[projects]]
name = "gem-proj"
[projects.agent]
type = "gemini"
[projects.agent.options]
provider = "gem"
[[projects.agent.providers]]
name = "gem"
api_key = "gem-old-field"
env = { GOOGLE_GEMINI_BASE_URL = "https://gem-old.invalid", GEMINI_API_KEY = "gem-env-key", GOOGLE_API_KEY = "google-env-key", EXTRA = "keep" }
`)
		snap, err := InspectProjectProviders("gem-proj")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Items[0].BaseURL != "https://gem-old.invalid" || !snap.Items[0].HasAPIKey {
			t.Fatalf("gemini inspect missed env URL/key: %+v", snap.Items[0])
		}

		// URL-only edit must update GOOGLE_GEMINI_BASE_URL (since gemini adapter ignores p.BaseURL)
		// while preserving GEMINI_API_KEY / GOOGLE_API_KEY / APIKey.
		res1, err := EditProjectProvider("gem-proj", ProviderEditRequest{
			Name:             "gem",
			BaseURL:          "https://gem-new.invalid",
			APIKey:           "",
			ExpectedRevision: snap.Revision,
		})
		if err != nil {
			t.Fatalf("gemini URL-only edit failed: %v", err)
		}
		p1 := res1.Providers[0]
		if p1.BaseURL != "https://gem-new.invalid" || p1.Env["GOOGLE_GEMINI_BASE_URL"] != "https://gem-new.invalid" ||
			p1.APIKey != "gem-old-field" || p1.Env["GEMINI_API_KEY"] != "gem-env-key" ||
			p1.Env["GOOGLE_API_KEY"] != "google-env-key" || p1.Env["EXTRA"] != "keep" {
			t.Fatalf("gemini URL-only edit did not update GOOGLE_GEMINI_BASE_URL or preserve auth: %+v", p1)
		}

		// Explicit key edit must clear GEMINI_API_KEY and GOOGLE_API_KEY from Env.
		snap2, err := InspectProjectProviders("gem-proj")
		if err != nil {
			t.Fatal(err)
		}
		res2, err := EditProjectProvider("gem-proj", ProviderEditRequest{
			Name:             "gem",
			BaseURL:          "https://gem-new2.invalid",
			APIKey:           "gem-new-key",
			ExpectedRevision: snap2.Revision,
		})
		if err != nil {
			t.Fatalf("gemini URL+Key edit failed: %v", err)
		}
		p2 := res2.Providers[0]
		if p2.BaseURL != "https://gem-new2.invalid" || p2.Env["GOOGLE_GEMINI_BASE_URL"] != "https://gem-new2.invalid" ||
			p2.APIKey != "gem-new-key" || p2.Env["GEMINI_API_KEY"] != "" ||
			p2.Env["GOOGLE_API_KEY"] != "" || p2.Env["EXTRA"] != "keep" {
			t.Fatalf("gemini URL+Key edit left stale env keys: %+v", p2)
		}
	})

	t.Run("codex reconciles OPENAI env overrides and rejects static Authorization header on key edit", func(t *testing.T) {
		transferConfig(t, `
[[projects]]
name = "codex-proj"
[projects.agent]
type = "codex"
[[projects.agent.providers]]
name = "cx"
api_key = "cx-old"
base_url = "https://cx-old.invalid/v1"
env = { OPENAI_BASE_URL = "https://cx-env-old.invalid/v1", OPENAI_API_KEY = "cx-env-key", CUSTOM_KEY = "custom-val", KEEP = "1" }
[projects.agent.providers.codex]
wire_api = "responses"
env_key = "CUSTOM_KEY"
[[projects.agent.providers]]
name = "cx-auth-hdr"
api_key = "cx-hdr-old"
base_url = "https://cx-hdr.invalid/v1"
[projects.agent.providers.codex]
wire_api = "responses"
http_headers = { Authorization = "Bearer static-old" }
`)
		res1, err := EditProjectProvider("codex-proj", ProviderEditRequest{
			Name:    "cx",
			BaseURL: "https://cx-new.invalid/v1",
			APIKey:  "",
		})
		if err != nil {
			t.Fatalf("codex URL-only edit failed: %v", err)
		}
		if res1.Providers[0].Env["OPENAI_BASE_URL"] != "" || res1.Providers[0].Env["OPENAI_API_KEY"] != "cx-env-key" ||
			res1.Providers[0].Env["CUSTOM_KEY"] != "custom-val" || res1.Providers[0].Env["KEEP"] != "1" {
			t.Fatalf("codex URL-only edit did not preserve auth env: %+v", res1.Providers[0])
		}

		res2, err := EditProjectProvider("codex-proj", ProviderEditRequest{
			Name:    "cx",
			BaseURL: "https://cx-new2.invalid/v1",
			APIKey:  "cx-new-key",
		})
		if err != nil {
			t.Fatalf("codex URL+Key edit failed: %v", err)
		}
		if res2.Providers[0].APIKey != "cx-new-key" || res2.Providers[0].Env["OPENAI_API_KEY"] != "" ||
			res2.Providers[0].Env["CUSTOM_KEY"] != "" || res2.Providers[0].Env["KEEP"] != "1" {
			t.Fatalf("codex URL+Key edit left stale env keys: %+v", res2.Providers[0])
		}

		if res, err := EditProjectProvider("codex-proj", ProviderEditRequest{
			Name:    "cx-auth-hdr",
			BaseURL: "https://cx-hdr-new.invalid/v1",
			APIKey:  "cx-new-key",
		}); !errors.Is(err, ErrProviderManageUnsupportedOverride) || res != nil {
			t.Fatalf("expected unsupported override for codex Authorization header key edit, got res=%+v err=%v", res, err)
		}
	})

	t.Run("cursor and opencode reject unsupported URL or conflicting key overrides", func(t *testing.T) {
		path := transferConfig(t, `
[[projects]]
name = "cursor-proj"
[projects.agent]
type = "cursor"
[[projects.agent.providers]]
name = "cur"
api_key = "cur-old"
base_url = "https://cur.invalid"
[[projects]]
name = "opencode-proj"
[projects.agent]
type = "opencode"
[[projects.agent.providers]]
name = "oc"
api_key = "oc-old"
env = { OPENAI_API_KEY = "oc-openai-key", OPENAI_BASE_URL = "https://oc.invalid/v1" }
`)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := EditProjectProvider("cursor-proj", ProviderEditRequest{
			Name:    "cur",
			BaseURL: "https://cur-changed.invalid",
			APIKey:  "cur-new",
		}); !errors.Is(err, ErrProviderManageUnsupportedOverride) || res != nil {
			t.Fatalf("expected unsupported override for cursor BaseURL change, got res=%+v err=%v", res, err)
		}
		if res, err := EditProjectProvider("opencode-proj", ProviderEditRequest{
			Name:    "oc",
			BaseURL: "https://oc-changed.invalid/v1",
			APIKey:  "oc-new",
		}); !errors.Is(err, ErrProviderManageUnsupportedOverride) || res != nil {
			t.Fatalf("expected unsupported override for opencode OPENAI_* env override, got res=%+v err=%v", res, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(before) {
			t.Fatal("rejected cursor/opencode edits modified config.toml")
		}
	})
}
