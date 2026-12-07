package config

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestProviderSyncExactOldPairSharedAndDifferentNames(t *testing.T) {
	file := transferConfig(t, `
[[providers]]
name = "shared"
base_url = "https://old.invalid/v1"
api_key = "same-old-key"
model = "global-model"
[[projects]]
name = "source"
[projects.agent]
type = "codex"
provider_refs = ["shared"]
[[projects]]
name = "different"
[projects.agent]
type = "claudecode"
[[projects.agent.providers]]
name = "another-name"
base_url = "https://old.invalid/v1"
api_key = "same-old-key"
model = "keep-my-model"
[[projects.agent.providers]]
name = "second-match"
base_url = "https://old.invalid/v1"
api_key = "same-old-key"
model = "second-model"
[[projects.agent.providers]]
name = "same-url"
base_url = "https://old.invalid/v1"
api_key = "different-key"
[[projects.agent.providers]]
name = "same-key"
base_url = "https://different.invalid/v1"
api_key = "same-old-key"
[[projects]]
name = "untouched"
[projects.agent]
type = "codex"
provider_refs = ["shared"]
`)
	snapshot, err := InspectProjectProviders("source")
	if err != nil {
		t.Fatal(err)
	}
	q, err := PrepareProviderSync("source", ProviderEditRequest{Name: "shared", BaseURL: "https://new.invalid/v1", APIKey: "new-secret", ExpectedRevision: snapshot.Revision}, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(q)
	if strings.Contains(string(encoded), "same-old-key") || strings.Contains(string(encoded), "new-secret") {
		t.Fatal("preview contains a credential")
	}
	before, _ := os.ReadFile(file)
	match, err := InspectProviderSync("different", q)
	if err != nil || !reflect.DeepEqual(match.Names, []string{"another-name", "second-match"}) {
		t.Fatal("matching did not require both old URL and key", err, match)
	}
	afterPreview, _ := os.ReadFile(file)
	if string(before) != string(afterPreview) {
		t.Fatal("preview mutated config")
	}
	result, err := ApplyProviderSync("different", q, *match, "new-secret")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range result.Providers {
		switch p.Name {
		case "another-name", "second-match":
			if p.BaseURL != q.NewURL || p.APIKey != "new-secret" || p.Model == "" {
				t.Fatal("matched provider lost identity/model or was not edited")
			}
		case "same-url":
			if p.APIKey != "different-key" || p.BaseURL != q.URL {
				t.Fatal("URL-only match was modified")
			}
		case "same-key":
			if p.APIKey != "same-old-key" || p.BaseURL != "https://different.invalid/v1" {
				t.Fatal("key-only match was modified")
			}
		}
	}
	if _, err := ApplyProviderSync("different", q, *match, "new-secret"); !errors.Is(err, ErrProviderManageRevisionMismatch) {
		t.Fatal("repeated stale apply was not rejected", err)
	}
	sourceMatch, err := InspectProviderSync("source", q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyProviderSync("source", q, *sourceMatch, "new-secret"); err != nil {
		t.Fatal(err)
	}
	untouched, err := InspectProviderSync("untouched", q)
	if err != nil || len(untouched.Names) != 1 {
		t.Fatal("editing a reference changed global provider or an unselected project", err)
	}
}

func TestProviderSyncBlankKeyAndConcurrentKeyReplacement(t *testing.T) {
	transferConfig(t, `
[[projects]]
name = "source"
[projects.agent]
type = "antigravity"
[[projects.agent.providers]]
name = "api"
base_url = "https://ignored.invalid"
api_key = "ignored-key"
[projects.agent.providers.env]
GOOGLE_GEMINI_BASE_URL = "https://old.invalid"
GEMINI_API_KEY = "effective-key"
`)
	snapshot, _ := InspectProjectProviders("source")
	q, err := PrepareProviderSync("source", ProviderEditRequest{Name: "api", BaseURL: "https://new.invalid", ExpectedRevision: snapshot.Revision}, strings.Repeat("b", 48))
	if err != nil || q.ChangeKey || !q.Matches("https://old.invalid", "effective-key") || q.Matches("https://ignored.invalid", "ignored-key") {
		t.Fatal("effective auth matching or blank key changed", err)
	}
	match, _ := InspectProviderSync("source", q)
	result, err := ApplyProviderSync("source", q, *match, "")
	if err != nil || result.Providers[0].Env["GEMINI_API_KEY"] != "effective-key" {
		t.Fatal("blank sync key was not preserved", err)
	}
	snapshot, _ = InspectProjectProviders("source")
	q, err = PrepareProviderSync("source", ProviderEditRequest{Name: "api", BaseURL: "https://third.invalid", APIKey: "batch-key", ExpectedRevision: snapshot.Revision}, strings.Repeat("c", 48))
	if err != nil {
		t.Fatal(err)
	}
	match, _ = InspectProviderSync("source", q)
	if _, err := EditProjectProvider("source", ProviderEditRequest{Name: "api", BaseURL: "https://new.invalid", APIKey: "concurrent-key", ExpectedRevision: snapshot.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyProviderSync("source", q, *match, "batch-key"); !errors.Is(err, ErrProviderManageRevisionMismatch) {
		t.Fatal("sync overwrote a concurrent key change", err)
	}
}
