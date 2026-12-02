package antigravity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/stretchr/testify/assert"
)

func TestAgyRefreshUsesActiveProviderCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/tenant/v1beta/models" || r.Header.Get("x-goog-api-key") != "fixture-key" {
			t.Error("wrong active provider route or credential header")
			http.Error(w, "fixture mismatch", http.StatusBadRequest)
			return
		}
		switch r.URL.Query().Get("pageToken") {
		case "":
			_, writeErr := fmt.Fprint(w, `{"models":[{"name":"models/gemini-custom","displayName":"Custom","supportedGenerationMethods":["generateContent"]},{"name":"models/embed-only","supportedGenerationMethods":["embedContent"]}],"nextPageToken":"2"}`)
			assert.NoError(t, writeErr)
		case "2":
			_, writeErr := fmt.Fprint(w, `{"models":[{"name":"models/gemini-custom"},{"name":"models/another"}]}`)
			assert.NoError(t, writeErr)
		default:
			t.Error("unexpected page token")
			http.Error(w, "fixture mismatch", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	a := &Agent{
		cmd: "must-not-run-agy-models", workDir: t.TempDir(), activeIdx: 0,
		configEnv: []string{"GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:1", "GEMINI_API_KEY=inactive-key"},
		providers: []core.ProviderConfig{{APIKey: "fixture-key", BaseURL: server.URL + "/tenant/v1beta/"}},
	}
	models, err := a.RefreshModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].Name != "gemini-custom" || models[0].Desc != "Custom" || models[1].Name != "another" {
		t.Fatalf("unexpected provider catalog: %v", models)
	}
}

func TestAgyCatalogAcceptsNativeTabSeparatedRow(t *testing.T) {
	row := agyModelLine.FindStringSubmatch("gemini-4-neon-medium\tGemini 4 Neon (Medium)")
	if len(row) != 3 || row[1] != "gemini-4-neon-medium" || row[2] != "Gemini 4 Neon (Medium)" {
		t.Fatalf("native row was not parsed: %v", row)
	}
}

func TestAgyCatalogFailureLeavesNoPartialModels(t *testing.T) {
	for _, tc := range []struct {
		name, body, reason string
		status             int
	}{
		{"authentication", `{"error":"expired"}`, "http", http.StatusUnauthorized},
		{"wrong schema", `{"data":[{"id":"different API"}]}`, "invalid_response", http.StatusOK},
		{"repeated token", `{"models":[],"nextPageToken":"second"}`, "invalid_response", http.StatusOK},
		{"redirect", "", "http", http.StatusTemporaryRedirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1beta/models" {
					t.Error("unexpected redirect")
					return
				}
				if r.URL.Query().Get("pageToken") == "" {
					_, writeErr := fmt.Fprint(w, `{"models":[{"name":"models/not-yet-committed"}],"nextPageToken":"second"}`)
					assert.NoError(t, writeErr)
					return
				}
				w.Header().Set("Location", "/not-allowed")
				w.WriteHeader(tc.status)
				_, writeErr := fmt.Fprint(w, tc.body)
				assert.NoError(t, writeErr)
			}))
			defer server.Close()
			models, err := fetchProviderModels(t.Context(), server.URL, "fixture-key")
			var refreshErr *core.ModelRefreshError
			if models != nil || !errors.As(err, &refreshErr) || refreshErr.Reason != tc.reason || tc.status != http.StatusOK && refreshErr.Status != tc.status {
				t.Fatalf("expected a typed failure with no partial models, got %v, %v", models, err)
			}
		})
	}
}

func TestAgyEffortRejectionNeedsPerModelEvidence(t *testing.T) {
	zero, one := 0, 1
	const report = `invalid model selection (--model "known" --effort "max"): known has no "max" effort (available: low, high)`
	for _, result := range []effortResult{
		{Status: "ERROR", NumTurns: &zero, Error: `invalid model selection (--model "unknown" --effort "max"): --effort is not supported for model unknown`},
		{Status: "ERROR", NumTurns: &one, Error: report},
		{Status: "ERROR", Error: report},
	} {
		if _, ok := rejectedEffortLevels(result, "max"); ok {
			t.Fatalf("unverified error accepted as capability evidence: %+v", result)
		}
	}
}

func TestAgyNativeEffortContract(t *testing.T) {
	bin := os.Getenv("CC_AGY_CONTRACT_EXE")
	if bin == "" {
		t.Skip("opt in with a native Agy 1.5.20 binary and isolated profile")
	}
	dir := t.TempDir()
	image, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "isolated-agy")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := os.WriteFile(bin, image, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, dir)
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	t.Setenv("GEMINI_API_KEY", "synthetic-test-key")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "http://127.0.0.1:1")
	a := &Agent{cmd: bin, workDir: dir, model: "gemini-4-neon", activeIdx: -1, cliExtraArgs: []string{
		"--settings", `{"modelProvider":"gemini"}`, "--log-file", filepath.Join(dir, "agy.log"), "--print-timeout", "5s",
	}}
	a.SetReasoningEffort("high")
	if got := a.turnEffort(t.Context(), "gemini-4-neon"); got != "high" {
		t.Fatalf("saved high effort did not pass the native turn verification budget: %q", got)
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := a.RefreshReasoningEfforts(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("native reasoning choices verified in %s (10s command budget)", time.Since(started))
	if got := a.AvailableReasoningEfforts(); !slices.Equal(got, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("native effort choices: %v", got)
	}
}
