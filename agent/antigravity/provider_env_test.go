package antigravity

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/stretchr/testify/assert"
)

func TestAgyProviderBaseURLReachesTurnAndReasoning(t *testing.T) {
	if os.Getenv("CC_AGY_PROVIDER_FIXTURE") == "1" {
		if os.Getenv("GOOGLE_GEMINI_BASE_URL") != os.Getenv("CC_AGY_EXPECT_URL") ||
			os.Getenv("GEMINI_API_KEY") != os.Getenv("CC_AGY_EXPECT_KEY") {
			fmt.Fprintln(os.Stderr, "provider URL or API key did not reach child")
			os.Exit(2)
		}
		if os.Args[len(os.Args)-1] == "models" {
			fmt.Println("selected-model\tNative fixture model")
			os.Exit(0)
		}
		if os.Args[len(os.Args)-1] == "/effort" {
			fmt.Println(`{"status":"ERROR","num_turns":0,"error":"invalid model selection (--model \"selected-model\" --effort \"max\"): selected-model has no \"max\" effort (available: low, high)"}`)
			os.Exit(1)
		}
		fmt.Println(strings.Join(os.Args, " "))
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://inherited.example")
	t.Setenv("GEMINI_API_KEY", "inherited-key")
	a := &Agent{
		cmd: self, cliExtraArgs: []string{"-test.run=^TestAgyProviderBaseURLReachesTurnAndReasoning$", "--"},
		workDir: t.TempDir(), mode: "plan", model: "selected-model", activeIdx: -1,
		configEnv: []string{"CC_AGY_PROVIDER_FIXTURE=1", "GOOGLE_GEMINI_BASE_URL=https://config.example", "GEMINI_API_KEY=config-key"},
	}
	a.SetProviders([]core.ProviderConfig{
		{Name: "first", APIKey: "first-key", BaseURL: "https://first.example"},
		{Name: "second", APIKey: "second-key", BaseURL: "https://second.example/tenant/"},
		{Name: "json", APIKey: "field-key", BaseURL: "https://field.example", Env: map[string]string{
			"GOOGLE_GEMINI_BASE_URL": "https://explicit.example", "GEMINI_API_KEY": "explicit-key",
		}},
		{Name: "env-only", Env: map[string]string{"GOOGLE_GEMINI_BASE_URL": "https://env-only.example", "GEMINI_API_KEY": "env-key"}},
		{Name: "no-url", APIKey: "no-url-key"},
	})
	for _, tc := range []struct{ name, provider, url, key, sessionURL string }{
		{"ordinary", "first", "https://first.example", "first-key", ""},
		{"switch", "second", "https://second.example/tenant/", "second-key", ""},
		{"explicit-env", "json", "https://explicit.example", "explicit-key", ""},
		{"legacy-env", "env-only", "https://env-only.example", "env-key", ""},
		{"missing-url", "no-url", "https://config.example", "no-url-key", ""},
		{"clear", "", "https://config.example", "config-key", ""},
		{"switch-back", "first", "https://first.example", "first-key", ""},
		{"session-override", "first", "https://session.example", "first-key", "https://session.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !a.SetActiveProvider(tc.provider) {
				t.Fatal("provider selection failed")
			}
			env := []string{"CC_AGY_EXPECT_URL=" + tc.url, "CC_AGY_EXPECT_KEY=" + tc.key}
			if tc.sessionURL != "" {
				env = append(env, "GOOGLE_GEMINI_BASE_URL="+tc.sessionURL)
			}
			a.SetSessionEnv(env)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			for _, id := range []string{"", "existing-conversation"} {
				s, err := a.StartSession(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { assert.NoError(t, s.Close()) }()
				if err := s.Send("retry", "", nil, nil); err != nil {
					t.Fatal(err)
				}
				output := readAgyFixtureTurn(t, ctx, s)
				if !strings.Contains(output, "--model selected-model") {
					t.Fatalf("selected model changed: %s", output)
				}
			}
			if err := a.RefreshReasoningEfforts(ctx); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(a.AvailableReasoningEfforts(), []string{"low", "high"}) {
				t.Fatal("reasoning probe did not use the selected provider")
			}
		})
	}
	if os.Getenv("GOOGLE_GEMINI_BASE_URL") != "https://inherited.example" || os.Getenv("GEMINI_API_KEY") != "inherited-key" {
		t.Fatal("provider selection changed the parent process environment")
	}
}
