//go:build linux && !no_claudecode && !no_codex

package main

import (
	"context"
	"encoding/json"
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

type deliveryFixture struct {
	files    chan core.FileAttachment
	complete chan struct{}
}

func (*deliveryFixture) Name() string                    { return "fixture" }
func (*deliveryFixture) Start(core.MessageHandler) error { return nil }
func (*deliveryFixture) Stop() error                     { return nil }
func (f *deliveryFixture) Reply(ctx context.Context, dest any, text string) error {
	return f.Send(ctx, dest, text)
}
func (f *deliveryFixture) Send(_ context.Context, _ any, text string) error {
	if strings.Contains(text, "fixture done") {
		select {
		case f.complete <- struct{}{}:
		default:
		}
	}
	return nil
}
func (f *deliveryFixture) SendFile(_ context.Context, dest any, file core.FileAttachment) error {
	if dest != "origin" {
		return fmt.Errorf("incorrect destination")
	}
	f.files <- file
	return nil
}

// Simulate the provider asking its real CLI to send a pre-created workspace
// document. The CLI must go through the same protected mount as a live turn.
func deliveryStream(w io.Writer, body string, claude, first bool) {
	const command = `cc-connect send --file "$PWD/result.html" -m ready`
	if claude {
		block, delta, stop := `{"type":"text","text":""}`, `{"type":"text_delta","text":"fixture done"}`, "end_turn"
		if first {
			block = `{"type":"tool_use","id":"toolu_fixture","name":"Bash","input":{}}`
			input, _ := json.Marshal(map[string]string{"command": command})
			delta = fmt.Sprintf(`{"type":"input_json_delta","partial_json":%q}`, input)
			stop = "tool_use"
		}
		_, _ = fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_%t","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":%s}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":%s}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"%s","stop_sequence":null},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}

`, first, block, delta, stop)
		return
	}
	item := `{"type":"message","role":"assistant","id":"msg_fixture","status":"completed","content":[{"type":"output_text","text":"fixture done","annotations":[]}]}`
	if first {
		name, arg := "exec_command", "cmd"
		if !strings.Contains(body, `"exec_command"`) {
			name, arg = "shell_command", "command"
		}
		args, _ := json.Marshal(map[string]string{arg: command})
		item = fmt.Sprintf(`{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":%q,"arguments":%q,"status":"completed"}`, name, args)
	}
	_, _ = fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]t","status":"in_progress"}}

data: {"type":"response.output_item.done","output_index":0,"item":%[2]s}

data: {"type":"response.completed","response":{"id":"resp_%[1]t","status":"completed"}}

`, first, item)
}

// Run separately in a loopback-only network namespace with trusted CLI paths.
// The local TLS certificate is used only by this test process.
func TestProtectedCLINativeFileDelivery(t *testing.T) {
	if os.Getenv("CC_TEST_PROTECTED_DELIVERY") != "1" {
		t.Skip("requires isolated native CLIs and Bubblewrap")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, tc := range []struct {
		name, bin, mode, model string
		newAgent               func(map[string]any) (core.Agent, error)
	}{
		{"claude", "CC_TEST_CLAUDE_BIN", "dontAsk", "claude-sonnet-4-6", claudecode.New},
		{"exec", "CC_TEST_CODEX_BIN", "full-auto", "gpt-5.4", codex.New},
		{"exec-readonly", "CC_TEST_CODEX_BIN", "suggest", "gpt-5.4", codex.New},
		{"app_server", "CC_TEST_CODEX_BIN", "full-auto", "gpt-5.4", codex.New},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := os.Getenv(tc.bin)
			require.NotEmpty(t, bin)
			work, data := t.TempDir(), t.TempDir()
			const contents = "<html>protected delivery test</html>"
			require.NoError(t, os.WriteFile(filepath.Join(work, "result.html"), []byte(contents), 0600))
			var calls atomic.Int32
			var confirmed atomic.Bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
				if err != nil || r.Header.Get("Authorization") != "Bearer fixture-only" {
					http.Error(w, "invalid fixture request", 400)
					return
				}
				if strings.Contains(string(body), "Message sent successfully.") {
					confirmed.Store(true)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				deliveryStream(w, string(body), tc.name == "claude", calls.Add(1) == 1)
			}))
			defer srv.Close()
			cert := filepath.Join(t.TempDir(), "local.pem")
			require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
			t.Setenv("SSL_CERT_FILE", cert)
			backend, _, _ := strings.Cut(tc.name, "-")
			opts := map[string]any{"work_dir": work, "cmd": bin, "mode": tc.mode, "model": tc.model, "backend": backend}
			if tc.name == "claude" {
				// Approve only this command in the isolated test project.
				opts["allowed_tools"] = []any{"Bash(cc-connect send:*)"}
			}
			a, err := tc.newAgent(opts)
			require.NoError(t, err)
			p := &deliveryFixture{make(chan core.FileAttachment, 2), make(chan struct{}, 1)}
			e := core.NewEngine("fixture", a, []core.Platform{p}, filepath.Join(data, "sessions.json"), core.LangEnglish)
			defer func() { require.NoError(t, e.Stop()) }()
			path := filepath.Join(data, "state.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"credential_protection":true}`), 0600))
			e.SetDataDir(data)
			e.SetProjectStateStore(core.NewProjectStateStore(path))
			guard := a.(core.CredentialProtectionAgent)
			guard.SetProviders([]core.ProviderConfig{{Name: "fixture", BaseURL: srv.URL + "/v1", APIKey: "fixture-only"}})
			require.True(t, guard.SetActiveProvider("fixture"))
			e.ReceiveMessage(p, &core.Message{SessionKey: "fixture:me", Platform: "fixture", MessageID: "m1", UserID: "me", Content: "Send result.html", ReplyCtx: "origin"})
			select {
			case <-p.complete:
			case <-time.After(45 * time.Second):
				t.Fatalf("missing reply after %d requests", calls.Load())
			}
			require.True(t, confirmed.Load(), "the CLI did not report successful delivery")
			require.Len(t, p.files, 1)
			file := <-p.files
			require.Equal(t, "result.html", file.FileName)
			require.Equal(t, contents, string(file.Data))
		})
	}
}
