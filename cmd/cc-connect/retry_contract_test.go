package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/stretchr/testify/assert"
)

// Some adapters run list/version commands without their configured extra args.
// Intercept fixture children before Go's test runner can recursively run tests.
func TestMain(m *testing.M) {
	if protectedCLI() {
		main()
		return
	}
	if os.Getenv("CC_TEST_RETRY_AGENT") != "" {
		runRetryFixtureCLI()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func retryContractNames() []string {
	names := core.ListRegisteredAgents()
	for _, name := range core.ListRegisteredAgents() {
		switch name {
		case "codex":
			names = append(names, "codex-app-server")
		case "pi":
			names = append(names, "pi-rpc")
		}
	}
	return names
}

const retryCodexThread = "11111111-2222-4333-8444-555555555555"
const retryCodexFreshThread = "66666666-7777-4888-8999-aaaaaaaaaaaa"

func retryContractThread(name string) string {
	if name == "codex" || name == "codex-app-server" {
		return retryCodexThread
	}
	return "fixture-thread"
}

// Exercise the real registered adapters, mocking only CLI/server boundaries.
// A new registration must be added to the fixture switch rather than silently
// inheriting a green test without an executable retry path.
func TestRegisteredAgentsRetryInSameSession(t *testing.T) {
	for _, name := range retryContractNames() {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && (name == "tmux" || name == "iflow") {
				t.Skip("requires Unix terminal")
			}
			agent, dir := newRetryContractAgent(t, name)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			requestedID := retryContractThread(name)
			if name == "reasonix" {
				requestedID = ""
			}
			session, err := agent.StartSession(ctx, requestedID)
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			defer func() {
				if !closed {
					_ = session.Close()
				}
			}()
			policy, ok := session.(core.RateLimitRetrySession)
			if !ok {
				t.Fatal("registered agent cannot retry")
			}
			originalID := session.CurrentSessionID()
			if originalID == "" {
				t.Fatal("fixture failed to bind a backend conversation")
			}
			for attempt := 0; attempt < 2; attempt++ {
				gated := name == "cursor" || name == "qoder" || name == "gemini" || name == "opencode"
				gate := filepath.Join(dir, "state.release")
				_ = os.Remove(gate)
				sent := make(chan error, 1)
				go func() { sent <- session.Send("continue the existing task", "", nil, nil) }()
				var failure error
				for failure == nil {
					select {
					case event, open := <-session.Events():
						if !open {
							t.Fatal("adapter closed event stream after a rate limit")
						}
						if event.Error != nil {
							failure = event.Error
						}
					case <-ctx.Done():
						t.Fatal("adapter did not surface the rate-limit failure")
					}
				}
				if _, ok := policy.RateLimitRetryDelay(failure); !ok {
					t.Fatalf("rate limit not retryable: %v", failure)
				}
				if gated {
					blocked, stop := context.WithTimeout(ctx, 20*time.Millisecond)
					err := policy.PrepareRetry(blocked)
					stop()
					if err == nil {
						t.Fatal("retry was ready while the failed child was still running")
					}
					if err := os.WriteFile(gate, nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if err := policy.PrepareRetry(ctx); err != nil {
					t.Fatalf("failed producer never became ready: %v", err)
				}
				select {
				case <-sent:
				case <-ctx.Done():
					t.Fatal("Send still running after readiness")
				}
				if !session.Alive() || session.CurrentSessionID() != originalID {
					t.Fatal("retry changed or killed the backend conversation")
				}
				// Exactly what core does once the producer barrier proves the old turn ended.
			drain:
				for {
					select {
					case <-session.Events():
					default:
						break drain
					}
				}
			}
			_ = session.Close()
			closed = true
			checkRegisteredRecovery(t, agent, dir)
		})
	}
}

// A separate RPC-mode test protects Pi's native retry/agent_end handshake.
func TestPiRPCRetryContract(t *testing.T) {
	registered := false
	for _, name := range core.ListRegisteredAgents() {
		registered = registered || name == "pi"
	}
	if !registered {
		t.Skip("Pi plugin excluded by build tags")
	}
	self, _ := os.Executable()
	t.Setenv("CC_TEST_RETRY_AGENT", "pi-rpc")
	agent, err := core.CreateAgent("pi", map[string]any{"cmd": []string{self, "-test.run=^TestRetryFixtureCLI$", "--"}, "work_dir": t.TempDir(), "rpc": true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { assert.NoError(t, agent.Stop()) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := agent.StartSession(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { assert.NoError(t, session.Close()) }()
	if err := session.Send("work", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event := <-session.Events():
			if event.Error == nil {
				continue
			}
			policy := session.(core.RateLimitRetrySession)
			if _, ok := policy.RateLimitRetryDelay(event.Error); !ok {
				t.Fatal(event.Error)
			}
			if err := policy.PrepareRetry(ctx); err != nil {
				t.Fatal(err)
			}
			return
		case <-ctx.Done():
			t.Fatal("no RPC failure")
		}
	}
}

func TestRetryFixtureCLI(t *testing.T) {}

func runRetryFixtureCLI() {
	name := os.Getenv("CC_TEST_RETRY_AGENT")
	if name == "" {
		return
	}
	if name == "tmux" {
		retryFixtureTmux()
		os.Exit(0)
	}
	for i, arg := range os.Args {
		if arg == "session" && i+1 < len(os.Args) && os.Args[i+1] == "list" {
			fmt.Println("[]")
			os.Exit(0)
		}
	}
	// CLI option probes should succeed without creating a model turn.
	for _, arg := range os.Args {
		if arg == "--help" {
			fmt.Println("--resume --session --output-format --input-format")
			os.Exit(0)
		}
	}
	if name != "acp" && name != "devin" && name != "copilot" && name != "claudecode" && name != "pi-rpc" && name != "codex-app-server" {
		request := strings.Join(os.Args, " ")
		if name == "codex" || name == "gemini" || name == "opencode" {
			body, err := io.ReadAll(os.Stdin)
			if err != nil {
				panic(err)
			}
			request += "\n" + string(body)
			if name == "codex" {
				cwd, err := os.Getwd()
				if err != nil {
					panic(err)
				}
				retryFixtureCodexHistory(os.Getenv("CODEX_HOME"), cwd, retryFixtureCodexExecThread(), string(body))
			}
		}
		attempt := retryFixtureAttempt(request)
		if os.Getenv("CC_TEST_RETRY_SUCCESS") != "" && attempt > 1 {
			retryFixtureSuccess(name)
			os.Exit(0)
		}
	}
	switch name {
	case "acp", "devin", "copilot", "claudecode", "pi-rpc", "codex-app-server":
		retryFixturePersistent(name)
	case "cursor", "qoder", "gemini", "opencode":
		fmt.Println(`{"type":"result","is_error":true,"subtype":"error_during_execution","result":"HTTP 429 Too Many Requests","status":"error","error":{"message":"HTTP 429 Too Many Requests"}}`)
		if name == "opencode" {
			fmt.Println(`{"type":"error","error":{"data":{"message":"HTTP 429 Too Many Requests"}}}`)
		}
		if os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
			os.Exit(1)
		}
		_ = os.Stdout.Close()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(os.Getenv("CC_TEST_RETRY_STATE") + ".release"); err == nil {
				os.Exit(0)
			}
			time.Sleep(2 * time.Millisecond)
		}
		os.Exit(1)
	default:
		// Actual adapters consume stderr only on a nonzero process exit.
		fmt.Fprintln(os.Stderr, "HTTP 429 Too Many Requests")
	}
	if name == "claudecode" || name == "acp" || name == "devin" || name == "copilot" || name == "pi-rpc" || name == "codex-app-server" {
		os.Exit(0)
	}
	os.Exit(1)
}

func retryFixturePersistent(name string) {
	reader := bufio.NewReader(os.Stdin)
	codexThread := retryCodexFreshThread
	codexTurns := []any{}
	write := func(v any) {
		data, _ := json.Marshal(v)
		if name == "copilot" {
			fmt.Printf("Content-Length: %d\r\n\r\n%s", len(data), data)
		} else {
			fmt.Println(string(data))
		}
	}
	for {
		var data []byte
		if name == "copilot" {
			header, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			var n int
			if _, err := fmt.Sscanf(header, "Content-Length: %d", &n); err != nil || n <= 0 {
				return
			}
			if _, err = reader.ReadString('\n'); err != nil {
				return
			}
			data = make([]byte, n)
			if _, err = io.ReadFull(reader, data); err != nil {
				return
			}
		} else {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			data = line
		}
		var raw map[string]any
		if json.Unmarshal(data, &raw) != nil {
			return
		}
		if name == "claudecode" {
			if raw["type"] == "user" {
				retryFixtureClaudeHistory(raw)
				if retryFixtureAttempt(string(data)) > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
					write(map[string]any{"type": "result", "result": "fixture task completed", "session_id": "fixture-thread"})
					continue
				}
				write(map[string]any{"type": "result", "is_error": true, "session_id": "fixture-thread", "errors": []string{"HTTP 429 Too Many Requests"}})
			}
			continue
		}
		if name == "pi-rpc" {
			if raw["type"] == "get_state" {
				write(map[string]any{"type": "response", "id": raw["id"], "success": true, "data": map[string]any{"sessionId": "fixture-thread"}})
			}
			if raw["type"] == "prompt" {
				if retryFixtureAttempt(string(data)) > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
					write(map[string]any{"type": "response", "id": raw["id"], "command": "prompt", "success": true})
					write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "fixture task completed"}})
					write(map[string]any{"type": "agent_end"})
					continue
				}
				write(map[string]any{"type": "response", "id": raw["id"], "command": "prompt", "success": false, "error": "HTTP 429 Too Many Requests"})
			}
			continue
		}
		method, _ := raw["method"].(string)
		if raw["id"] == nil {
			continue
		}
		if method == "session/prompt" {
			if retryFixtureAttempt(string(data)) > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "fixture-thread", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "fixture task completed"}}}})
				write(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "error": map[string]any{"code": -32000, "message": "HTTP 429 Too Many Requests"}})
			continue
		}
		if method == "turn/start" {
			params, _ := raw["params"].(map[string]any)
			input, _ := params["input"].([]any)
			var prompt []string
			for _, value := range input {
				item, _ := value.(map[string]any)
				if text, ok := item["text"].(string); ok {
					prompt = append(prompt, text)
				}
			}
			cwd, err := os.Getwd()
			if err != nil {
				panic(err)
			}
			retryFixtureCodexHistory(os.Getenv("CODEX_HOME"), cwd, codexThread, strings.Join(prompt, "\n"))
			attempt := retryFixtureAttempt(string(data))
			turn := fmt.Sprintf("turn-%d", attempt)
			status := "failed"
			if attempt > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
				status = "completed"
			}
			codexTurns = append(codexTurns, map[string]any{"id": turn, "status": status, "items": []any{
				map[string]any{"type": "userMessage", "id": "input-" + turn, "content": input},
			}})
			write(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"threadId": codexThread, "turn": map[string]any{"id": turn}}})
			if attempt > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
				write(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"threadId": codexThread, "turnId": turn, "item": map[string]any{"type": "agentMessage", "text": "fixture task completed"}}})
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": codexThread, "turn": map[string]any{"id": turn, "status": "completed"}}})
			} else {
				write(map[string]any{"jsonrpc": "2.0", "method": "error", "params": map[string]any{"threadId": codexThread, "turnId": turn, "error": map[string]any{"message": "HTTP 429 Too Many Requests"}}})
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": codexThread, "turn": map[string]any{"id": turn, "status": "failed", "error": map[string]any{"message": "HTTP 429 Too Many Requests"}}}})
			}
			// Acceptance may arrive after all terminal notifications.
			write(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "result": map[string]any{"turn": map[string]any{"id": turn}}})
			continue
		}
		result := map[string]any{}
		switch method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}
			if name == "codex-app-server" {
				result = map[string]any{"protocolVersion": "1"}
			}
		case "thread/start", "thread/resume":
			if method == "thread/resume" {
				params, _ := raw["params"].(map[string]any)
				codexThread, _ = params["threadId"].(string)
			}
			cwd, err := os.Getwd()
			if err != nil {
				panic(err)
			}
			retryFixtureCodexHistory(os.Getenv("CODEX_HOME"), cwd, codexThread, "")
			result = map[string]any{"thread": map[string]any{"id": codexThread}, "cwd": cwd}
		case "thread/read":
			params, _ := raw["params"].(map[string]any)
			if params["threadId"] != codexThread || params["includeTurns"] != true {
				panic("native receipt must read the exact thread with turns")
			}
			result = map[string]any{"thread": map[string]any{"id": codexThread, "turns": codexTurns, "status": map[string]any{"type": "idle"}}}
		case "session/new", "session/load", "session.create", "session.resume":
			result = map[string]any{"sessionId": "fixture-thread"}
		}
		write(map[string]any{"jsonrpc": "2.0", "id": raw["id"], "result": result})
		if method == "session.send" {
			if retryFixtureAttempt(string(data)) > 1 && os.Getenv("CC_TEST_RETRY_SUCCESS") != "" {
				for _, typ := range []string{"assistant.message", "session.idle"} {
					write(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": "fixture-thread", "event": map[string]any{"type": typ, "data": map[string]any{"content": "fixture task completed"}}}})
				}
				continue
			}
			for _, typ := range []string{"session.error", "session.idle"} {
				write(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": "fixture-thread", "event": map[string]any{"type": typ, "data": map[string]any{"errorType": "rate_limit_error", "message": "HTTP 429 Too Many Requests"}}}})
			}
		}
	}
}

func retryFixtureTmux() {
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		return
	}
	path := os.Getenv("CC_TEST_RETRY_STATE")
	data, _ := os.ReadFile(path)
	count, _ := strconv.Atoi(string(data))
	switch args[0] {
	case "capture-pane":
		if count == 0 {
			fmt.Println("$")
		} else if os.Getenv("CC_TEST_RETRY_SUCCESS") != "" && count > 1 {
			fmt.Println("fixture task completed\n$")
		} else {
			fmt.Printf("Error: HTTP 429 Too Many Requests, attempt %d\n$\n", count)
		}
	case "send-keys":
		for _, arg := range args {
			if arg == "-l" {
				_ = retryFixtureAttempt(strings.Join(args, " "))
			}
		}
	}
}

// Every actual Agent factory must work with core's stored-chat recovery,
// including adapters with no native history/list implementation.
func checkRegisteredRecovery(t *testing.T, agent core.Agent, dir string) {
	t.Helper()
	path := filepath.Join(dir, "recovery-sessions.json")
	manager := core.NewSessionManager(path)
	original := manager.GetOrCreateActive("fixture:user")
	original.AddHistory("user", "original task preserved across recovery")
	manager.Save()
	p := &recoveryContractPlatform{}
	engine := core.NewEngine("fixture", agent, []core.Platform{p}, path, core.LangEnglish)
	defer func() { assert.NoError(t, engine.Stop()) }()
	engine.ReceiveMessage(p, &core.Message{Platform: "fixture", SessionKey: "fixture:user", UserID: "user", Content: "/list"})
	if !strings.Contains(p.snapshot(), "original task") && !strings.Contains(p.snapshot(), "1.") {
		t.Fatalf("recorded conversation missing from list: %s", p.snapshot())
	}
	engine.ReceiveMessage(p, &core.Message{Platform: "fixture", SessionKey: "fixture:user", UserID: "user", Content: "/recover local:" + original.ID})
	fresh := core.NewSessionManager(path).GetOrCreateActive("fixture:user")
	if fresh.ID == original.ID || fresh.GetAgentSessionID() != "" || !strings.Contains(fresh.RecoveryContext, "original task preserved") {
		t.Fatalf("%s did not recover its recorded conversation: %s", agent.Name(), p.snapshot())
	}
	if !strings.Contains(p.snapshot(), "Recovered readable chat only") {
		t.Fatal("recovery omitted its history limitation")
	}
	t.Setenv("CC_TEST_RETRY_SUCCESS", "1")
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	engine.ReceiveMessage(p, &core.Message{Platform: "fixture", SessionKey: "fixture:user", UserID: "user", Content: "continue only the remaining work"})
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(p.snapshot(), "fixture task completed") {
		if time.Now().After(deadline) {
			t.Fatalf("recovered conversation cannot continue: %s", p.snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Text can arrive before completion; wait for the durable ID and consumed
	// pending injection, which are both necessary for safe continuation.
	var completed *core.Session
	for {
		completed = core.NewSessionManager(path).GetOrCreateActive("fixture:user")
		if completed.GetAgentSessionID() != "" && completed.RecoveryContext == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recovered turn not durably completed: id=%q pending=%t", completed.GetAgentSessionID(), completed.RecoveryContext != "")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if receipts, ok := agent.(core.RecoveryContextReceiptProvider); ok {
		found, err := receipts.SessionHasRecoveryContext(context.Background(), completed.GetAgentSessionID(), fresh.RecoveryContext)
		if err != nil || !found || !completed.RecoveryReceipts[completed.GetAgentSessionID()+":"+core.RecoveryContextDigest(fresh.RecoveryContext)] {
			t.Fatalf("native recovery input acceptance was not durably recorded: %v", err)
		}
	}
	trace, err := os.ReadFile(filepath.Join(dir, "state.trace"))
	if err != nil || !strings.Contains(string(trace), "original task preserved across recovery") || !strings.Contains(string(trace), "continue only the remaining work") {
		t.Fatalf("recovered context did not reach the actual adapter request: %s %v", trace, err)
	}
	if starter, ok := agent.(core.RecoverySessionStarter); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		s, err := starter.StartRecoverySession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { assert.NoError(t, s.Close()) }()
		if s.CurrentSessionID() == "fixture-thread" || s.CurrentSessionID() == "" {
			t.Fatal("recovery attached to the old terminal")
		}
	}
}

type recoveryContractPlatform struct {
	mu   sync.Mutex
	text string
}

func (p *recoveryContractPlatform) snapshot() string { p.mu.Lock(); defer p.mu.Unlock(); return p.text }

func (p *recoveryContractPlatform) Name() string                    { return "fixture" }
func (p *recoveryContractPlatform) Start(core.MessageHandler) error { return nil }
func (p *recoveryContractPlatform) Stop() error                     { return nil }
func (p *recoveryContractPlatform) Reply(_ context.Context, _ any, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text += text
	return nil
}
func (p *recoveryContractPlatform) Send(_ context.Context, _ any, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text += text
	return nil
}

func newRetryContractAgent(t *testing.T, name string) (core.Agent, string) {
	t.Helper()
	// Keep race instrumentation; omit its one-second exit grace for each CLI probe.
	t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	dir := t.TempDir()
	if name == "iflow" {
		homeDir, _ := os.UserHomeDir()
		key := strings.NewReplacer("\\", "-", "/", "-", ":", "-").Replace(dir)
		t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(homeDir, ".iflow", "projects", key)) })
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC_TEST_RETRY_AGENT", name)
	t.Setenv("CC_TEST_RETRY_STATE", filepath.Join(dir, "state"))
	args := []string{"-test.run=^TestRetryFixtureCLI$", "--"}
	opts := map[string]any{"work_dir": dir, "cmd": append([]string{self}, args...), "command": self, "args": args, "backend": "exec", "mode": "default", "session": "fixture", "init_command": "sh", "poll_interval_ms": 5, "cc_data_dir": dir}
	registeredName := name
	if name == "pi-rpc" {
		registeredName = "pi"
		opts["rpc"] = true
	}
	if name == "codex-app-server" {
		registeredName = "codex"
		opts["backend"] = "app-server"
	}
	if registeredName == "codex" {
		home := filepath.Join(dir, "codex-home")
		t.Setenv("CODEX_HOME", home)
		opts["codex_home"] = home
		retryFixtureCodexHistory(home, dir, retryCodexThread, "")
	}
	if registeredName == "claudecode" {
		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude-config"))
	}
	switch registeredName {
	case "acp", "devin", "claudecode", "codex", "copilot", "cursor", "gemini", "iflow", "kimi", "opencode", "pi", "qoder", "antigravity":
	case "reasonix":
		events := make(chan string, 4)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/events":
				w.Header().Set("Content-Type", "text/event-stream")
				w.(http.Flusher).Flush()
				for {
					select {
					case <-r.Context().Done():
						return
					case event := <-events:
						if _, err := fmt.Fprintf(w, "data: %s\n\n", event); err != nil {
							return
						}
						w.(http.Flusher).Flush()
					}
				}
			case "/submit":
				body, _ := io.ReadAll(r.Body)
				attempt := retryFixtureAttempt(string(body))
				if os.Getenv("CC_TEST_RETRY_SUCCESS") != "" && attempt > 1 {
					events <- `{"kind":"text","text":"fixture task completed"}`
					events <- `{"kind":"turn_done"}`
				} else {
					events <- `{"kind":"turn_done","err":"HTTP 429 Too Many Requests"}`
				}
				_, err := fmt.Fprint(w, `{}`)
				assert.NoError(t, err)
			default:
				_, err := fmt.Fprint(w, `{}`)
				assert.NoError(t, err)
			}
		}))
		t.Cleanup(server.Close)
		opts["serve_url"] = server.URL
	case "tmux":
		// Test executable acts as tmux, including a changing capture-pane result.
		script := "#!/bin/sh\nexec '" + strings.ReplaceAll(self, "'", "'\\''") + "' -test.run=^TestRetryFixtureCLI$ -- \"$@\"\n"
		if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	default:
		t.Fatalf("missing retry fixture for registered agent %q", name)
	}
	agent, err := core.CreateAgent(registeredName, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Stop() })

	return agent, dir
}

// Exercise the entire engine loop, including the bot setting, error rendering,
// continuation dispatch, real adapter lifecycle and successful completion.
func TestRegisteredAgentsAutoRetryCompletesTask(t *testing.T) {
	names := retryContractNames()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && (name == "tmux" || name == "iflow") {
				t.Skip("requires Unix terminal")
			}
			t.Setenv("CC_TEST_RETRY_SUCCESS", "1")
			agent, dir := newRetryContractAgent(t, name)
			path := filepath.Join(dir, "sessions.json")
			manager := core.NewSessionManager(path)
			original := manager.GetOrCreateActive("fixture:user")
			expectedID := retryContractThread(name)
			if name == "reasonix" {
				s, err := agent.StartSession(context.Background(), "")
				if err != nil {
					t.Fatal(err)
				}
				expectedID = s.CurrentSessionID()
				_ = s.Close()
			}
			original.SetAgentSessionID(expectedID, agent.Name())
			manager.Save()
			p := &recoveryContractPlatform{}
			engine := core.NewEngine("fixture", agent, []core.Platform{p}, path, core.LangEnglish)
			engine.SetProjectStateStore(core.NewProjectStateStore(filepath.Join(dir, "state.json")))
			engine.SetAdminFrom("admin")
			defer func() { assert.NoError(t, engine.Stop()) }()
			send := func(text string) {
				engine.ReceiveMessage(p, &core.Message{Platform: "fixture", SessionKey: "fixture:user", UserID: "admin", Content: text})
			}
			send("/autoretry on")
			send("/autoretry")
			send("finish the original task")
			deadline := time.Now().Add(15 * time.Second)
			for !strings.Contains(p.snapshot(), "fixture task completed") {
				if time.Now().After(deadline) {
					t.Fatalf("no successful continuation: %s", p.snapshot())
				}
				time.Sleep(5 * time.Millisecond)
			}
			if !strings.Contains(p.snapshot(), "HTTP 429") || !strings.Contains(p.snapshot(), "1/3") {
				t.Fatalf("missing initial failure/retry receipt: %s", p.snapshot())
			}
			fresh := core.NewSessionManager(path).GetOrCreateActive("fixture:user")
			if fresh.ID != original.ID || fresh.GetAgentSessionID() == "" {
				t.Fatal("automatic retry replaced/lost the conversation")
			}
			if name != "tmux" && fresh.GetAgentSessionID() != expectedID {
				t.Fatal("automatic retry changed the backend session")
			}
			data, err := os.ReadFile(filepath.Join(dir, "state"))
			if err != nil || string(data) != "2" {
				t.Fatalf("expected exactly one automatic continuation: attempts=%s err=%v", data, err)
			}
		})
	}
}

func retryFixtureAttempt(prompt string) int {
	path := os.Getenv("CC_TEST_RETRY_STATE")
	if path == "" {
		return 1
	}
	data, _ := os.ReadFile(path)
	count, _ := strconv.Atoi(string(data))
	count++
	if err := os.WriteFile(path, []byte(strconv.Itoa(count)), 0600); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(path+".trace", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		panic(err)
	}
	if err := errors.Join(json.NewEncoder(f).Encode(prompt), f.Close()); err != nil {
		panic(err)
	}
	return count
}

func retryFixtureSuccess(name string) {
	switch name {
	case "cursor", "qoder":
		fmt.Println(`{"type":"result","session_id":"fixture-thread","result":"fixture task completed"}`)
	case "gemini":
		fmt.Println(`{"type":"init","session_id":"fixture-thread"}`)
		fmt.Println(`{"type":"message","role":"assistant","content":"fixture task completed"}`)
		fmt.Println(`{"type":"result","status":"success"}`)
	case "opencode":
		fmt.Println(`{"type":"step_start","sessionID":"fixture-thread"}`)
		fmt.Println(`{"type":"text","part":{"text":"fixture task completed"}}`)
	case "codex":
		fmt.Printf("{\"type\":\"thread.started\",\"thread_id\":%q}\n", retryFixtureCodexExecThread())
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"fixture task completed"}}`)
		fmt.Println(`{"type":"turn.completed"}`)
	case "pi":
		fmt.Println(`{"type":"session","id":"fixture-thread"}`)
		fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"fixture task completed"}}`)
		fmt.Println(`{"type":"agent_end"}`)
	case "kimi":
		fmt.Println(`{"role":"meta","type":"session.resume_hint","session_id":"fixture-thread"}`)
		fmt.Println(`{"role":"assistant","content":"fixture task completed"}`)
	case "antigravity":
		fmt.Println(`{"event":"init","conversation_id":"fixture-thread"}`)
		fmt.Println(`{"event":"step_update","step_update":{"conversation_id":"fixture-thread","step_type":"agent_response","text_delta":"fixture task completed"}}`)
		fmt.Println(`{"event":"result","result":{"conversation_id":"fixture-thread","status":"SUCCESS","response":"fixture task completed"}}`)
	case "iflow":
		cwd, _ := os.Getwd()
		homeDir, _ := os.UserHomeDir()
		key := strings.NewReplacer("\\", "-", "/", "-", ":", "-").Replace(cwd)
		dir := filepath.Join(homeDir, ".iflow", "projects", key)
		if err := os.MkdirAll(dir, 0700); err != nil {
			panic(err)
		}
		line := `{"type":"assistant","sessionId":"fixture-thread","message":{"role":"assistant","content":[{"type":"text","text":"fixture task completed"}]}}` + "\n"
		for _, file := range []string{"fixture-thread.jsonl", "session-fixture-thread.jsonl"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(line), 0600); err != nil {
				panic(err)
			}
		}
	default:
		panic("missing successful retry fixture: " + name)
	}
}

func retryFixtureCodexExecThread() string {
	for _, arg := range os.Args {
		if arg == retryCodexThread || arg == retryCodexFreshThread {
			return arg
		}
	}
	return retryCodexFreshThread
}

// Fake native acceptance must persist input even on a model failure. All paths
// are confined to this test's configured home; no real Codex store is used.
func retryFixtureCodexHistory(home, work, id, prompt string) {
	abs := retryFixtureNativeHome(home)
	if id != retryCodexThread && id != retryCodexFreshThread {
		panic("invalid Codex fixture thread UUID")
	}
	dir := filepath.Join(abs, "sessions", "2026", "12", "30")
	if err := os.MkdirAll(dir, 0700); err != nil {
		panic(err)
	}
	file, err := os.OpenFile(filepath.Join(dir, "rollout-2026-12-30T00-00-00-"+id+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		panic(err)
	}
	encoder := json.NewEncoder(file)
	if info.Size() == 0 {
		err = encoder.Encode(map[string]any{"type": "session_meta", "payload": map[string]any{"id": id, "cwd": work, "model_provider": "openai", "source": "cli"}})
	}
	if err == nil && prompt != "" {
		err = encoder.Encode(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "id": fmt.Sprintf("fixture-input-%d", info.Size()), "content": []any{map[string]any{"type": "input_text", "text": prompt}}}})
	}
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		panic(err)
	}
}

func retryFixtureNativeHome(home string) string {
	root, err := filepath.Abs(filepath.Dir(os.Getenv("CC_TEST_RETRY_STATE")))
	if err != nil {
		panic(err)
	}
	abs, err := filepath.Abs(home)
	rel, relErr := filepath.Rel(root, abs)
	if err != nil || relErr != nil || home == "" || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		panic("native fixture home is outside its test directory")
	}
	return abs
}

// Claude persists accepted input before emitting a success or failure result.
func retryFixtureClaudeHistory(raw map[string]any) {
	home := retryFixtureNativeHome(os.Getenv("CLAUDE_CONFIG_DIR"))
	work, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	key := strings.Map(func(r rune) rune {
		if r >= 128 || strings.ContainsRune("/\\:_ ~.@", r) {
			return '-'
		}
		return r
	}, work)
	dir := filepath.Join(home, "projects", key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		panic(err)
	}
	file, err := os.OpenFile(filepath.Join(dir, "fixture-thread.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		panic(err)
	}
	err = json.NewEncoder(file).Encode(map[string]any{"type": "user", "sessionId": "fixture-thread", "uuid": fmt.Sprintf("fixture-input-%d", info.Size()), "cwd": work, "message": raw["message"]})
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		panic(err)
	}
}
