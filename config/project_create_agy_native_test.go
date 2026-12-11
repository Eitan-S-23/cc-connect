package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func TestProjectCreationAgyNativeAPIKeyAuthentication(t *testing.T) {
	bin := os.Getenv("CC_AGY_CREATION_TEST_EXE")
	if bin == "" {
		t.Skip("opt in with a native Agy binary and an isolated synthetic endpoint")
	}
	var authenticatedRequest atomic.Bool
	const marker = "AGY_CREATED_PROJECT_OK"
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("native fixture request: %s %s", r.Method, r.URL.Path)
		key := r.Header.Get("x-goog-api-key")
		if key == "" {
			key = r.URL.Query().Get("key")
		}
		if key == "fixture-native-key" && r.Method == http.MethodPost && strings.Contains(strings.ToLower(r.URL.Path), "generatecontent") {
			authenticatedRequest.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-4-neon","supportedGenerationMethods":["generateContent"]}]}`))
			return
		}
		body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"` + marker + `"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`
		if r.URL.Query().Get("alt") == "sse" {
			w.Header().Set("Content-Type", "text/event-stream")
			body = "data: " + body + "\n\n"
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(endpoint.Close)
	transferConfig(t, fmt.Sprintf(`[[providers]]
name = 'api'
api_key = 'fixture-native-key'
base_url = '%s'
model = 'gemini-4-neon'
agent_types = ['antigravity']
`, endpoint.URL))
	dir := t.TempDir()
	plan, err := PreviewProjectCreation(dir, projectcreate.Plan{Items: []projectcreate.Spec{{Name: "new", BotName: "New", Agent: "antigravity", Provider: "api"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyProjectCreation(dir, "batch:0", plan.Items[0], projectcreate.Credentials{AppID: "new-app", AppSecret: "secret", Owner: "admin", Platform: "feishu"}); err != nil {
		t.Fatal(err)
	}
	configMu.Lock()
	cfg, err := loadLocked()
	configMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	p := findProjectConfig(cfg, "new")
	provider := p.Agent.Providers[0]
	image, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "isolated-agy")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := os.WriteFile(bin, image, 0700); err != nil {
		t.Fatal(err)
	}
	for key, value := range p.Agent.Options["env"].(map[string]any) {
		t.Setenv(key, value.(string))
	}
	for _, key := range []string{"APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, filepath.Join(dir, "managed-projects", "new", "data"))
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(key, "http://127.0.0.1:1")
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(key, "localhost,127.0.0.1")
	}
	t.Setenv("GEMINI_API_KEY", provider.APIKey)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", provider.BaseURL)
	t.Setenv("GOOGLE_API_KEY", "")
	logFile := filepath.Join(dir, "agy.log")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--output-format", "stream-json", "--model", provider.Model,
		"--log-file", logFile, "--print-timeout", "15s", "-p", "Reply with one word. Do not use tools.")
	cmd.Dir = plan.Items[0].WorkDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal("native Agy failed to read the created project's authentication settings", err)
	}
	succeeded := false
	for line := range bytes.SplitSeq(output, []byte{'\n'}) {
		var frame struct {
			Event  string `json:"event"`
			Result struct {
				Status   string `json:"status"`
				Response string `json:"response"`
				Error    string `json:"error"`
			} `json:"result"`
		}
		if json.Unmarshal(line, &frame) == nil && frame.Event == "result" {
			t.Logf("native result: status=%s response=%q error=%q", frame.Result.Status, frame.Result.Response, frame.Result.Error)
			succeeded = frame.Result.Status == "SUCCESS" && strings.TrimSpace(frame.Result.Response) == marker
		}
	}
	log, err := os.ReadFile(logFile)
	if err != nil || !succeeded || !authenticatedRequest.Load() || !bytes.Contains(log, []byte("authMethod=gemini_api_key")) || bytes.Contains(log, []byte("triggering interactive OAuth")) {
		t.Fatalf("new Agy project did not authenticate with its configured API key: success=%v request=%v log_error=%v", succeeded, authenticatedRequest.Load(), err)
	}
}
