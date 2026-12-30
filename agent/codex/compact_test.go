package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestFallbackModelProviderPriority(t *testing.T) {
	a := &Agent{providers: []core.ProviderConfig{{Name: "a", Model: "explicit"}, {Name: "b"}}}
	a.RestoreModelFallback("selected")
	if a.GetModel() != "explicit" || !a.SetActiveProvider("b") || a.GetModel() != "selected" {
		t.Fatal("provider precedence changed")
	}
}

func TestManualCompactLifecycle(t *testing.T) {
	if !(&Agent{backend: "exec"}).SupportsNativeCompression() || !(&Agent{backend: "app_server"}).SupportsNativeCompression() {
		t.Fatal("unexpected backend compression support")
	}
	if _, ok := any(&codexSession{}).(core.NativeContextCompressor); ok || (&Agent{}).CompressCommand() != "" {
		t.Fatal("exec must not accept compression")
	}
	for _, scenario := range []string{"success", "missing-item", "failed", "disconnect", "timeout", "early", "interrupted", "rpc-failed", "error", "retry"} {
		t.Run(scenario, func(t *testing.T) {
			s, in := newSendTestSession(t, "")
			n, ok := any(s).(core.NativeContextCompressor)
			if !ok {
				t.Fatal("app server has no native compact support")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- n.CompactContext(ctx) }()
			req := waitForClientRequest(t, in)
			if err := n.CompactContext(ctx); err == nil {
				t.Fatal("concurrent compact request accepted")
			}
			if err := s.Send("supplement", "", nil, nil); err == nil {
				t.Fatal("steered input into a non-steerable turn")
			}
			if req.Method != "thread/compact/start" || len(req.Params) != 1 || req.Params["threadId"] != "thread-1" {
				t.Fatalf("unexpected request: %+v", req)
			}
			ack := func() { s.handleResponse(rpcResponseEnvelope{ID: req.ID, Result: json.RawMessage(`{}`)}) }
			if scenario != "early" && scenario != "rpc-failed" {
				ack()
			}
			turn := func(method, id, status string) {
				s.handleNotification(method, notificationProbe(t, map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": id, "status": status}}))
			}
			item := func(thread, id string) {
				s.handleNotification("item/completed", notificationProbe(t, map[string]any{"threadId": thread, "turnId": id, "item": map[string]any{"type": "contextCompaction"}}))
			}
			turn("turn/started", "t", "inProgress")
			if scenario == "error" || scenario == "retry" {
				s.handleNotification("error", notificationProbe(t, map[string]any{"threadId": "thread-1", "turnId": "t", "willRetry": scenario == "retry"}))
			}
			item("child", "t")
			item("thread-1", "other")
			turn("turn/completed", "other", "completed")
			if scenario != "missing-item" {
				item("thread-1", "t")
			}
			select {
			case err := <-done:
				t.Fatalf("premature result %v", err)
			default:
			}
			switch scenario {
			case "timeout":
				cancel()
			case "disconnect":
				s.finishTransport(io.EOF)
			case "rpc-failed":
				s.rejectPending(io.ErrClosedPipe)
			case "failed", "interrupted":
				turn("turn/completed", "t", scenario)
			default:
				turn("turn/completed", "t", "completed")
				turn("turn/completed", "t", "completed")
				if scenario == "early" {
					ack()
				}
			}
			select {
			case err := <-done:
				if (err == nil) != (scenario == "success" || scenario == "early" || scenario == "retry") {
					t.Fatalf("unexpected result %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("compact did not return")
			}
			if s.CurrentSessionID() != "thread-1" || len(s.events) != 0 {
				t.Fatal("changed identity or leaked a terminal event")
			}
		})
	}
}

// Opt in with the same CLI fixture as the provider resume tests. No live
// model or user thread is involved.
func TestManualCompactRealAppServer(t *testing.T) {
	bin := os.Getenv("CC_TEST_CODEX_BIN")
	if bin == "" {
		t.Skip("requires the Codex CLI fixture")
	}
	var calls atomic.Int32
	const selected = "gpt-5.4"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/responses/compact":
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if _, err := fmt.Fprint(w, `{"output":[{"type":"compaction","encrypted_content":"test-summary"}]}`); err != nil {
				t.Errorf("write mock compaction response: %v", err)
			}
		case "/v1/responses":
			var body struct{ Model string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != selected {
				t.Errorf("unexpected request model: %q", body.Model)
			}
			n := calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if _, err := fmt.Fprintf(w, `data: {"type":"response.created","response":{"id":"resp_%d","status":"in_progress"}}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","id":"msg_%d","status":"completed","content":[{"type":"output_text","text":"fixture answer","annotations":[]}]}}

data: {"type":"response.completed","response":{"id":"resp_%d","status":"completed"}}

`, n, n, n); err != nil {
				t.Errorf("write mock response stream: %v", err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	home, work := t.TempDir(), t.TempDir()
	project := filepath.Join(t.TempDir(), "project.json")
	newEngine := func() (*core.Engine, *Agent) {
		a := &Agent{cmd: bin, backend: "app_server", mode: "suggest", codexHome: home, workDir: work, activeIdx: 0,
			providers:    []core.ProviderConfig{{Name: "local", BaseURL: srv.URL + "/v1", APIKey: "fixture-only"}, {Name: "other", BaseURL: srv.URL + "/v1", APIKey: "other-fixture"}},
			cliExtraArgs: []string{"-c", "features.shell_snapshot=false", "-c", "features.shell_tool=false"}}
		e := core.NewEngine("compact", a, nil, "", core.LangEnglish)
		e.SetProjectStateStore(core.NewProjectStateStore(project))
		t.Cleanup(func() { _ = e.Stop() })
		return e, a
	}
	e, a := newEngine()
	p := &compactPlatform{}
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: "local:user", UserID: "user", Content: "/model " + selected, ReplyCtx: "ctx"})
	if a.GetModel() != selected {
		t.Fatal("model selection failed")
	}
	as, err := a.StartSession(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if as != nil {
			_ = as.Close()
		}
	}()
	thread := as.CurrentSessionID()
	send := func(prompt string) {
		t.Helper()
		if err := as.Send(prompt, "test", nil, nil); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case evt, ok := <-as.Events():
				if !ok || evt.Type == core.EventError {
					t.Fatal("local turn failed", evt.Error)
				}
				if evt.Type == core.EventResult && evt.Done {
					return
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for local turn")
			}
		}
	}
	send("before")
	if err := as.(core.NativeContextCompressor).CompactContext(ctx); err != nil {
		t.Fatalf("compact, calls=%d: %v", calls.Load(), err)
	}
	send("after")
	if err := as.Close(); err != nil {
		t.Fatal(err)
	}
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: "local:user", UserID: "user", Content: "/mode full-auto", ReplyCtx: "ctx"})
	maintenanceEngine, restored := newEngine()
	if restored.GetMode() != "full-auto" || !restored.SetActiveProvider("other") || restored.GetModel() != selected {
		t.Fatal("lost mode or model after restart")
	}
	as, err = restored.StartSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	send("resumed")
	if thread == "" || as.CurrentSessionID() != thread || calls.Load() != 4 {
		t.Fatalf("expected three turns and one compaction on one thread; calls=%d", calls.Load())
	}
	if err := as.Close(); err != nil {
		t.Fatal(err)
	}
	as = nil
	saved := maintenanceEngine.GetSessions().GetOrCreateActive("local:user")
	saved.SetAgentSessionID(thread, restored.Name())
	saved.SetActiveProvider("local")
	maintenanceEngine.GetSessions().Save()
	maintenanceEngine.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: "local:user", UserID: "user", Content: "/compress", ReplyCtx: "ctx"})
	deadline := time.Now().Add(10 * time.Second)
	for saved.Busy() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if saved.Busy() || calls.Load() != 5 || saved.GetAgentSessionID() != thread || saved.GetActiveProvider() != "local" {
		t.Fatalf("saved-thread compaction must make only one native compact call, calls=%d", calls.Load())
	}
}

type compactPlatform struct{}

func (*compactPlatform) Name() string                             { return "local" }
func (*compactPlatform) Start(core.MessageHandler) error          { return nil }
func (*compactPlatform) Stop() error                              { return nil }
func (*compactPlatform) Reply(context.Context, any, string) error { return nil }
func (*compactPlatform) Send(context.Context, any, string) error  { return nil }
