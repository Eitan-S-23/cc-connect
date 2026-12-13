package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestSwitchProviderKeepsRolloutAndIsolatesRoute(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "13")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "rollout-example-id.jsonl")
	raw := `{"type":"session_meta","payload":{"id":"example-id","model_provider":"omni"}}`
	if err := os.WriteFile(f, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{codexHome: home, activeIdx: 0, backend: "exec", providers: []core.ProviderConfig{
		{Name: "omni", BaseURL: "https://a.invalid", APIKey: "fixtureA"},
		{Name: "keyruo", BaseURL: "https://b.invalid", APIKey: "fixtureB"},
	}}
	for _, p := range a.providers {
		if err := a.ValidateThreadProvider("example-id", p); err != nil {
			t.Fatal(err)
		}
		session, err := a.StartProviderSession(context.Background(), "example-id", p.Name)
		if err != nil {
			t.Fatal(err)
		}
		cs := session.(*codexSession)
		args := strings.Join(cs.cliExtraArgs, " ")
		if cs.modelProvider != "omni" || !strings.Contains(args, "model_providers.omni.base_url="+`"`+p.BaseURL+`"`) || strings.Contains(args, p.APIKey) || !strings.Contains(strings.Join(cs.extraEnv, " "), "CC_CODEX_ROUTE_KEY="+p.APIKey) {
			t.Fatal("incorrect isolated route")
		}
		_ = session.Close()
		if a.GetActiveProvider().Name != "omni" || cs.CurrentSessionID() != "example-id" {
			t.Fatal("session route changed the project default or the thread")
		}
	}
	if b, err := os.ReadFile(f); err != nil || string(b) != raw {
		t.Fatal("rollout modified")
	}
	for _, name := range []string{"auth.json", "config.toml"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
	if _, err := a.StartProviderSession(context.Background(), "missing", "keyruo"); err == nil {
		t.Fatal("missing thread silently replaced")
	}
	if _, err := a.StartSession(t.Context(), "missing"); !errors.Is(err, core.ErrSessionResumeUnsafe) {
		t.Fatal("project default permitted fallback to an empty thread", err)
	}
	other := a.providers[1]
	other.CodexHTTPHeaders = map[string]string{"X-Tenant": "fixture"}
	if a.ValidateThreadProvider("example-id", other) == nil {
		t.Fatal("custom headers cannot move to another provider")
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[model_providers.omni]\nrequires_openai_auth=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.ValidateThreadProvider("example-id", a.providers[1]) == nil {
		t.Fatal("account-based route accepted")
	}
}

func TestSwitchProviderNewThreadsUseStableIdentifier(t *testing.T) {
	a := &Agent{codexHome: t.TempDir(), activeIdx: -1, providers: []core.ProviderConfig{
		{Name: "alpha", BaseURL: "https://a.invalid/v1", APIKey: "key-a"},
		{Name: "beta", BaseURL: "https://b.invalid/v1", APIKey: "key-b"},
	}}
	for _, p := range a.providers {
		session, err := a.StartProviderSession(t.Context(), "", p.Name)
		if err != nil {
			t.Fatal(err)
		}
		cs := session.(*codexSession)
		_ = cs.Close()
		if cs.modelProvider != defaultThreadProvider || cs.baseURL != p.BaseURL || a.GetActiveProvider() != nil {
			t.Fatal("new conversation did not use its own stable route")
		}
	}
}

// Exercise the pinned Actions CLI against two loopback Responses servers only.
func TestSwitchProviderRealCodexResume(t *testing.T) {
	bin := os.Getenv("CC_TEST_CODEX_BIN")
	if bin == "" {
		t.Skip("requires the Actions Codex fixture")
	}
	// Report CLI startup diagnostics for the isolated local fixtures only.
	previous := slog.SetLogLoggerLevel(slog.LevelDebug)
	defer slog.SetLogLoggerLevel(previous)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	a := &Agent{cmd: bin, backend: "app_server", codexHome: t.TempDir(), workDir: t.TempDir(), model: "gpt-5.4", mode: "suggest", activeIdx: -1}
	type observation struct {
		route               string
		authorized, history bool
	}
	seen := make(chan observation, 8)
	for _, name := range []string{"alpha", "beta"} {
		key := "local-fixture-" + name
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
				http.NotFound(w, r)
				return
			}
			var body struct {
				Input json.RawMessage `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error("unreadable request", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case seen <- observation{name, r.Header.Get("Authorization") == "Bearer "+key, strings.Contains(string(body.Input), "fixture-turn-alpha")}:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%s","status":"in_progress"}}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","id":"msg_%s","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}}

data: {"type":"response.completed","response":{"id":"resp_%s","status":"completed"}}

`, name, name, name)
		}))
		defer srv.Close()
		a.providers = append(a.providers, core.ProviderConfig{Name: name, APIKey: key, BaseURL: srv.URL + "/v1"})
	}
	thread := ""
	for _, provider := range a.providers {
		s, err := a.StartProviderSession(ctx, thread, provider.Name)
		if err != nil {
			t.Fatal(err)
		}
		if thread != "" && s.CurrentSessionID() != thread {
			_ = s.Close()
			t.Fatal("resume changed the thread ID")
		}
		thread = s.CurrentSessionID()
		if err = s.Send("fixture-turn-"+provider.Name, "fixture", nil, nil); err != nil {
			_ = s.Close()
			t.Fatal(err)
		}
		for done := false; !done; {
			select {
			case event, ok := <-s.Events():
				if !ok || event.Type == core.EventError {
					_ = s.Close()
					t.Fatal("local provider turn failed", event.Error)
				}
				done = event.Type == core.EventResult
			case <-ctx.Done():
				_ = s.Close()
				t.Fatal("local provider timed out")
			}
		}
		_ = s.Close()
		select {
		case got := <-seen:
			if thread == "" || got.route != provider.Name || !got.authorized || !got.history {
				t.Fatalf("wrong route, authorization or history: %+v", got)
			}
		default:
			t.Fatal("no Responses request")
		}
	}
}
