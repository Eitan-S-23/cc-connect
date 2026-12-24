package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.ThreadProviderSwitcher = (*Agent)(nil)

type claudeProviderFixture struct {
	Args []string          `json:"args"`
	Env  map[string]string `json:"env"`
}

// TestClaudeStartProviderSessionUsesNamedProviderSnapshot 以测试二进制自身作为假 CLI：
// 子进程把收到的参数与 provider 环境写入文件，父进程据此断言快照内容。
func TestClaudeStartProviderSessionUsesNamedProviderSnapshot(t *testing.T) {
	if os.Getenv("CC_CLAUDE_PROVIDER_FIXTURE") == "1" {
		out := os.Getenv("CC_CLAUDE_PROVIDER_FIXTURE_OUT")
		args := []string{}
		if i := slices.Index(os.Args, "--"); i >= 0 {
			args = append(args, os.Args[i+1:]...)
		}
		env := map[string]string{}
		for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_MODEL"} {
			env[key] = os.Getenv(key)
		}
		data, err := json.Marshal(claudeProviderFixture{Args: args, Env: env})
		if err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(out, data, 0o644); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	providers := []core.ProviderConfig{
		{Name: "alpha", BaseURL: "https://alpha.example/v1", APIKey: "key-a", Model: "model-a", Env: map[string]string{"ALPHA_FLAG": "1"}},
		{Name: "beta", BaseURL: "https://beta.example/v1", APIKey: "key-b", Model: "model-b", Env: map[string]string{"BETA_FLAG": "1"}},
	}
	outPath := filepath.Join(t.TempDir(), "fixture.json")
	a := &Agent{
		workDir:      t.TempDir(),
		model:        "base-model",
		mode:         "default",
		cmd:          self,
		cliExtraArgs: []string{"-test.run=^TestClaudeStartProviderSessionUsesNamedProviderSnapshot$", "--"},
		ccDataDir:    t.TempDir(),
		providers:    providers,
		activeIdx:    0,
		configEnv: []string{
			"CC_CLAUDE_PROVIDER_FIXTURE=1",
			"CC_CLAUDE_PROVIDER_FIXTURE_OUT=" + outPath,
		},
	}

	s, err := a.StartProviderSession(context.Background(), "resume-1", "beta")
	if err != nil {
		t.Fatalf("StartProviderSession: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got, _ := s.(*claudeSession).sessionID.Load().(string); got != "resume-1" {
		t.Fatalf("resume sessionID = %q, want resume-1", got)
	}

	var fixture claudeProviderFixture
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(outPath)
		if readErr == nil && json.Unmarshal(data, &fixture) == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(fixture.Args) == 0 {
		t.Fatal("fake claude CLI did not record its launch arguments")
	}
	if !slices.Contains(fixture.Args, "--model") || !slices.Contains(fixture.Args, "model-b") {
		t.Fatalf("args = %v, want --model model-b", fixture.Args)
	}
	if !slices.Contains(fixture.Args, "--resume") || !slices.Contains(fixture.Args, "resume-1") {
		t.Fatalf("args = %v, want --resume resume-1", fixture.Args)
	}
	if fixture.Env["ANTHROPIC_BASE_URL"] != "https://beta.example/v1" ||
		fixture.Env["ANTHROPIC_AUTH_TOKEN"] != "key-b" ||
		fixture.Env["ANTHROPIC_MODEL"] != "model-b" {
		t.Fatalf("env = %v, want beta provider snapshot", fixture.Env)
	}
	if strings.Contains(fixture.Env["ANTHROPIC_BASE_URL"], "alpha") {
		t.Fatalf("env leaked alpha base URL: %v", fixture.Env)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed to %+v", a.GetActiveProvider())
	}
}

func TestClaudeStartProviderSessionRejectsUnknownProvider(t *testing.T) {
	a := &Agent{
		workDir:   t.TempDir(),
		cmd:       "claude",
		providers: []core.ProviderConfig{{Name: "alpha", APIKey: "key-a"}},
		activeIdx: 0,
	}
	_, err := a.StartProviderSession(context.Background(), "resume-1", "missing")
	if err == nil || !strings.Contains(err.Error(), `provider "missing" not found`) {
		t.Fatalf("err = %v, want provider not found", err)
	}
	if a.GetActiveProvider() == nil || a.GetActiveProvider().Name != "alpha" {
		t.Fatalf("active provider changed after failed start: %+v", a.GetActiveProvider())
	}
}

func TestClaudeProviderProxiesAreKeyedByProvider(t *testing.T) {
	a := &Agent{
		providers: []core.ProviderConfig{
			{Name: "a", BaseURL: "https://a.example/v1", Thinking: "high"},
			{Name: "b", BaseURL: "https://b.example/v1", Thinking: "disabled"},
		},
		activeIdx: 0,
	}
	t.Cleanup(func() {
		a.mu.Lock()
		a.closeProviderProxiesLocked()
		a.mu.Unlock()
	})

	a.mu.Lock()
	pA, pB := a.providers[0], a.providers[1]
	envA := envSliceToMap(a.runtimeEnvForLocked(&pA))
	envB := envSliceToMap(a.runtimeEnvForLocked(&pB))
	a.mu.Unlock()

	urlA, urlB := envA["ANTHROPIC_BASE_URL"], envB["ANTHROPIC_BASE_URL"]
	if !strings.HasPrefix(urlA, "http://127.0.0.1:") || !strings.HasPrefix(urlB, "http://127.0.0.1:") {
		t.Fatalf("proxy URLs = %q / %q, want local rewrite proxies", urlA, urlB)
	}
	if urlA == urlB {
		t.Fatalf("providers a and b share proxy URL %q", urlA)
	}
	if envA["NO_PROXY"] != "127.0.0.1" || envB["NO_PROXY"] != "127.0.0.1" {
		t.Fatalf("NO_PROXY missing: %v / %v", envA, envB)
	}

	a.mu.RLock()
	countBefore := len(a.providerProxies)
	a.mu.RUnlock()
	if countBefore != 2 {
		t.Fatalf("proxy count = %d, want 2", countBefore)
	}

	// 切换 active provider 不能关闭其他会话仍在使用的代理。
	a.SetActiveProvider("b")
	a.mu.RLock()
	countAfterSwitch := len(a.providerProxies)
	a.mu.RUnlock()
	if countAfterSwitch != 2 {
		t.Fatalf("proxy count after switch = %d, want 2", countAfterSwitch)
	}

	// 删除 provider 后，仅清理不再被任何 provider 引用的代理。
	a.SetProviders([]core.ProviderConfig{a.providers[0]})
	a.mu.RLock()
	countAfterPrune := len(a.providerProxies)
	_, keptA := a.providerProxies[providerProxyKey("https://a.example/v1", "high")]
	_, keptB := a.providerProxies[providerProxyKey("https://b.example/v1", "disabled")]
	a.mu.RUnlock()
	if countAfterPrune != 1 || !keptA || keptB {
		t.Fatalf("proxy prune result count=%d keptA=%v keptB=%v, want only a", countAfterPrune, keptA, keptB)
	}
}
