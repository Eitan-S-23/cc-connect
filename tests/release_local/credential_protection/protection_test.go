//go:build linux && !no_claudecode && !no_codex

// Real CLIs, an isolated test home and local HTTPS fixtures. No developer or
// provider account is used. Run this package in its own test process so only
// the test certificate is added to the process-local Go certificate pool.
package credential_protection_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/agent/claudecode"
	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/stretchr/testify/require"
)

const responses = `data: {"type":"response.created","response":{"id":"resp_%[1]d","status":"in_progress"}}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","id":"msg_%[1]d","status":"completed","content":[{"type":"output_text","text":"fixture reply","annotations":[]}]}}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed"}}

`
const messages = `event: message_start
data: {"type":"message_start","message":{"id":"msg_%d","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fixture reply"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}

`

func TestProtectionRealProviderTurns(t *testing.T) {
	if os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("opt in with isolated CLI binaries and bubblewrap")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "ambient-fixture")
	t.Setenv("ANTHROPIC_API_KEY", "ambient-fixture")
	for _, tc := range []struct {
		name, bin, mode, model, path, stream string
		newAgent                             func(map[string]any) (core.Agent, error)
	}{
		{"app_server", "CC_TEST_CODEX_BIN", "suggest", "gpt-5.4", "/v1/responses", responses, codex.New},
		{"exec", "CC_TEST_CODEX_BIN", "suggest", "gpt-5.4", "/v1/responses", responses, codex.New},
		{"claude", "CC_TEST_CLAUDE_BIN", "default", "claude-sonnet-4-6", "/v1/messages", messages, claudecode.New},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := os.Getenv(tc.bin)
			if bin == "" {
				t.Skip("missing " + tc.bin)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
			defer cancel()
			var seen atomic.Int32
			var history, tools atomic.Bool
			const key = "fixture-dedicated-key"
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != tc.path || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("unexpected authentication or route")
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				data, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
				if err != nil || strings.Contains(string(data), "ambient-fixture") || strings.Contains(string(data), key) {
					t.Error("invalid request body")
				}
				if strings.Contains(string(data), "protected-tool-hint") {
					tools.Store(true)
				}
				if strings.Contains(string(data), "fixture-turn-1") && strings.Contains(string(data), "fixture-turn-2") {
					history.Store(true)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, tc.stream, seen.Add(1))
			}))
			defer srv.Close()
			cert := filepath.Join(t.TempDir(), "localhost.pem")
			require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
			t.Setenv("SSL_CERT_FILE", cert)
			agent, err := tc.newAgent(map[string]any{"work_dir": t.TempDir(), "cmd": bin, "mode": tc.mode, "model": tc.model, "backend": tc.name})
			require.NoError(t, err)
			defer func() { require.NoError(t, agent.Stop()) }()
			guard := agent.(core.CredentialProtectionAgent)
			guard.SetCredentialProtectionCheck(func() bool { return true })
			req := core.ProtectionRequest{DataDir: t.TempDir(), Scope: "fixture", Provider: core.ProviderConfig{Name: "local-test", BaseURL: srv.URL + "/v1", APIKey: key}}
			req.ToolInstructions = "protected-tool-hint"
			req.Access.Handler = http.NotFoundHandler()
			id := ""
			for turn := 1; turn <= 2; turn++ {
				s, err := guard.StartProtectedSession(ctx, id, req)
				require.NoError(t, err)
				func() {
					defer func() { require.NoError(t, s.Close()) }()
					var reply strings.Builder
					require.NoError(t, s.Send(fmt.Sprintf("fixture-turn-%d", turn), "m", nil, nil))
					for {
						select {
						case ev, ok := <-s.Events():
							if !ok || ev.Type == core.EventError || ev.Error != nil {
								t.Fatalf("local turn %d failed after %d requests, event %q", turn, seen.Load(), ev.Type)
							}
							if ev.Type == core.EventText || ev.Type == core.EventResult {
								reply.WriteString(ev.Content)
							}
							if ev.Type == core.EventResult {
								require.Contains(t, reply.String(), "fixture reply")
								id = s.CurrentSessionID()
								require.NotEmpty(t, id)
								return
							}
						case <-ctx.Done():
							t.Fatalf("local turn %d timed out after %d requests", turn, seen.Load())
						}
					}
				}()
			}
			require.GreaterOrEqual(t, seen.Load(), int32(2))
			require.True(t, tools.Load(), "protected instructions did not reach the local model")
			require.True(t, history.Load(), "second request did not resume the protected conversation")
		})
	}
}
