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

// Ask the real CLI to send two documents in separate calls in one turn.
// Distinct call IDs let the CLI correlate each receipt with its own tool use.
func deliveryStream(w io.Writer, body string, claude bool, step int32) {
	send := step <= 2
	command := fmt.Sprintf(`cc-connect send --file "$PWD/result-%d.html" -m ready`, step)
	if claude {
		block, delta, stop := `{"type":"text","text":""}`, `{"type":"text_delta","text":"fixture done"}`, "end_turn"
		if send {
			block = fmt.Sprintf(`{"type":"tool_use","id":"toolu_fixture%d","name":"Bash","input":{}}`, step)
			input, _ := json.Marshal(map[string]string{"command": command})
			delta = fmt.Sprintf(`{"type":"input_json_delta","partial_json":%q}`, input)
			stop = "tool_use"
		}
		_, _ = fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_%d","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-6","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":1}}}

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

`, step, block, delta, stop)
		return
	}
	item := `{"type":"message","role":"assistant","id":"msg_fixture","status":"completed","content":[{"type":"output_text","text":"fixture done","annotations":[]}]}`
	if send {
		name, arg := "exec_command", "cmd"
		if !strings.Contains(body, `"exec_command"`) {
			name, arg = "shell_command", "command"
		}
		args, _ := json.Marshal(map[string]string{arg: command})
		item = fmt.Sprintf(`{"type":"function_call","id":"fc_fixture%d","call_id":"call_fixture%d","name":%q,"arguments":%q,"status":"completed"}`, step, step, name, args)
	}
	_, _ = fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%[1]d","status":"in_progress"}}

data: {"type":"response.output_item.done","output_index":0,"item":%[2]s}

data: {"type":"response.completed","response":{"id":"resp_%[1]d","status":"completed"}}

`, step, item)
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
			files := []string{"result-1.html", "result-2.html"}
			for _, file := range files {
				require.NoError(t, os.WriteFile(filepath.Join(work, file), []byte("<html>"+file+"</html>"), 0600))
			}
			var calls, confirmed atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
				if err != nil || r.Header.Get("Authorization") != "Bearer fixture-only" {
					http.Error(w, "invalid fixture request", 400)
					return
				}
				step := calls.Add(1)
				if step > 1 && strings.Count(string(body), "Message sent successfully.") >= int(step-1) {
					confirmed.Add(1)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				deliveryStream(w, string(body), tc.name == "claude", step)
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
			e.ReceiveMessage(p, &core.Message{SessionKey: "fixture:me", Platform: "fixture", MessageID: "m1", UserID: "me", Content: "Send result-1.html and result-2.html", ReplyCtx: "origin"})
			select {
			case <-p.complete:
			case <-time.After(45 * time.Second):
				t.Fatalf("missing reply after %d requests", calls.Load())
			}
			require.Len(t, p.files, len(files))
			for _, name := range files {
				file := <-p.files
				require.Equal(t, name, file.FileName)
				require.Equal(t, "<html>"+name+"</html>", string(file.Data))
			}
			require.EqualValues(t, 2, confirmed.Load(), "the CLI did not report both receipts")
		})
	}
}
