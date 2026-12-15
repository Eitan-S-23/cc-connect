package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestCodexReasoningExecUsesLatestEffortOnOriginalThread(t *testing.T) {
	agent := &Agent{workDir: t.TempDir(), reasoningEffort: "low", activeIdx: -1}
	session, err := agent.StartSession(context.Background(), "original-thread")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	cs := session.(*codexSession)
	if !agent.ReasoningEffortAppliesPerTurn() {
		t.Fatal("Codex still resets its conversation when reasoning changes")
	}
	check := func(want string) {
		t.Helper()
		args := cs.buildExecArgs("continue", nil)
		if !containsSequence(args, []string{"exec", "resume"}) || !containsSequence(args, []string{"-c", fmt.Sprintf("model_reasoning_effort=%q", want)}) || !containsSequence(args, []string{"original-thread", "--json", "-"}) {
			t.Fatalf("next turn did not resume with %s: %v", want, args)
		}
		if cs.CurrentSessionID() != "original-thread" || cs.GetReasoningEffort() != want || !cs.Alive() {
			t.Fatal("thread or effective turn effort changed unexpectedly")
		}
	}
	check("low")
	agent.SetReasoningEffort("high")
	if cs.GetReasoningEffort() != "low" {
		t.Fatal("selection relabeled the already-started turn")
	}
	check("high")
	agent.SetReasoningEffort("high")
	check("high")
	other := &Agent{reasoningEffort: "low"}
	if other.GetReasoningEffort() != "low" {
		t.Fatal("selection escaped the owning agent")
	}
}

func TestCodexReasoningAppServerKeepsActiveTurnAndThread(t *testing.T) {
	agent := &Agent{reasoningEffort: "low"}
	s, stdin := newSendTestSession(t, "")
	s.effort = "low"
	s.nextReasoningEffort = agent.GetReasoningEffort
	request, err := sendAndRespond(t, s, stdin, "first", map[string]any{"turn": map[string]any{"id": "turn-first"}})
	if err != nil || request.Params["effort"] != "low" || request.Params["threadId"] != "thread-1" {
		t.Fatalf("first turn: %+v %v", request, err)
	}
	agent.SetReasoningEffort("high")
	if s.GetReasoningEffort() != "low" || appServerCurrentTurn(s) != "turn-first" {
		t.Fatal("selection changed the active turn")
	}
	stdin.mu.Lock()
	stdin.buf.Reset()
	stdin.mu.Unlock()
	request, err = sendAndRespond(t, s, stdin, "steer", map[string]any{"turnId": "turn-first"})
	if err != nil || request.Method != "turn/steer" || request.Params["effort"] != nil || s.GetReasoningEffort() != "low" {
		t.Fatalf("steering changed effort: %+v %v", request, err)
	}
	s.handleNotification("turn/completed", notificationProbe(t, map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "turn-first", "status": "completed"}}))
	stdin.mu.Lock()
	stdin.buf.Reset()
	stdin.mu.Unlock()
	request, err = sendAndRespond(t, s, stdin, "second", map[string]any{"turn": map[string]any{"id": "turn-second"}})
	if err != nil || request.Method != "turn/start" || request.Params["threadId"] != "thread-1" || request.Params["effort"] != "high" || s.CurrentSessionID() != "thread-1" || s.GetReasoningEffort() != "high" {
		t.Fatalf("next turn did not preserve thread with high effort: %+v %v", request, err)
	}
}

func TestCodexReasoningAppServerStartSessionTracksSelection(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{cmd: bin, cliExtraArgs: []string{"-test.run=^TestCodexReasoningCLIHelper$", "--"},
		workDir: t.TempDir(), backend: "app_server", appServerURL: "stdio://", reasoningEffort: "low", activeIdx: -1,
		configEnv: []string{"CC_CONNECT_REASONING_HELPER=app_server", "GORACE=atexit_sleep_ms=0"}}
	s, err := agent.StartSession(context.Background(), "original-thread")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, effort := range []string{"high", "medium"} {
		agent.SetReasoningEffort(effort)
		if err := s.Send("next", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		var output string
		finished := false
		deadline := time.After(3 * time.Second)
		for !finished {
			select {
			case event := <-s.Events():
				output += event.Content
				finished = event.Type == core.EventResult
				if event.Type == core.EventError {
					t.Fatal(event.Content)
				}
			case <-deadline:
				t.Fatal("app-server turn did not finish")
			}
		}
		if !strings.Contains(output, "THREAD=original-thread EFFORT="+effort) || s.CurrentSessionID() != "original-thread" {
			t.Fatalf("app-server resumed thread or effort differs: %s", output)
		}
	}
}

type reasoningPlatform struct {
	mu   sync.Mutex
	sent []string
	nav  core.CardNavigationHandler
}

var _ core.CardNavigable = (*reasoningPlatform)(nil)

func (*reasoningPlatform) Name() string                    { return "reasoning-test" }
func (*reasoningPlatform) Start(core.MessageHandler) error { return nil }
func (*reasoningPlatform) Stop() error                     { return nil }
func (p *reasoningPlatform) Reply(_ context.Context, _ any, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, text)
	return nil
}
func (p *reasoningPlatform) Send(ctx context.Context, target any, text string) error {
	return p.Reply(ctx, target, text)
}
func (p *reasoningPlatform) SetCardNavigationHandler(fn core.CardNavigationHandler) { p.nav = fn }

func TestCodexReasoningEnginePreservesHistoryAndNextExecTurn(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	agent := &Agent{cmd: bin, cliExtraArgs: []string{"-test.run=^TestCodexReasoningCLIHelper$", "--"},
		workDir: dir, reasoningEffort: "low", mode: "suggest", activeIdx: -1,
		configEnv: []string{"CC_CONNECT_REASONING_HELPER=exec", "GORACE=atexit_sleep_ms=0"}}
	p := &reasoningPlatform{}
	sessionsPath, statePath := filepath.Join(dir, "sessions.json"), filepath.Join(dir, "state.json")
	e := core.NewEngine("reasoning", agent, []core.Platform{p}, sessionsPath, core.LangEnglish)
	e.SetProjectStateStore(core.NewProjectStateStore(statePath))
	e.SetStreamPreviewCfg(core.StreamPreviewCfg{})
	e.SetReplyFooterEnabled(false)
	e.SetAttentionNotify(core.AttentionNotifyCfg{})
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Stop() })
	const key = "reasoning-test:chat:admin"
	s := e.GetSessions().GetOrCreateActive(key)
	s.SetAgentSessionID("original-thread", "codex")
	s.AddHistory("user", "preserved question")
	s.AddHistory("assistant", "preserved answer")
	e.GetSessions().Save()
	check := func(effort string) {
		t.Helper()
		if s.GetAgentSessionID() != "original-thread" || s.HistoryLen() != 2 || e.GetSessions().GetOrCreateActive(key).ID != s.ID || agent.GetReasoningEffort() != effort {
			t.Fatal("reasoning selection changed the saved conversation/history")
		}
		stored := core.NewSessionManager(sessionsPath).GetOrCreateActive(key)
		if stored.ID != s.ID || stored.GetAgentSessionID() != "original-thread" || stored.HistoryLen() != 2 {
			t.Fatal("reasoning selection changed the persisted conversation/history")
		}
	}
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: key, UserID: "admin", ReplyCtx: "chat", Content: "/reasoning high"})
	check("high")
	if p.nav == nil || p.nav("act:/reasoning medium", key) == nil {
		t.Fatal("reasoning card callback unavailable")
	}
	check("medium")
	p.nav("act:/reasoning medium", key)
	check("medium")
	if saved := core.NewProjectStateStore(statePath).AgentPreferences("codex", ""); saved.ReasoningEffort != "medium" {
		t.Fatalf("preference not persisted: %+v", saved)
	}
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: key, UserID: "admin", ReplyCtx: "chat", Content: "next turn"})
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		text := strings.Join(p.sent, "\n")
		p.mu.Unlock()
		if strings.Contains(text, "THREAD=original-thread EFFORT=medium") && !s.Busy() {
			if s.GetAgentSessionID() != "original-thread" || s.HistoryLen() < 4 || s.GetHistory(0)[0].Content != "preserved question" {
				t.Fatal("next model turn replaced the conversation or its history")
			}
			restoredAgent := &Agent{workDir: dir, reasoningEffort: "low", activeIdx: -1}
			restarted := core.NewEngine("reasoning", restoredAgent, nil, sessionsPath, core.LangEnglish)
			restarted.SetProjectStateStore(core.NewProjectStateStore(statePath))
			t.Cleanup(func() { _ = restarted.Stop() })
			restoredSession := restarted.GetSessions().GetOrCreateActive(key)
			if restoredAgent.GetReasoningEffort() != "medium" || restoredSession.ID != s.ID || restoredSession.GetAgentSessionID() != "original-thread" || restoredSession.HistoryLen() != s.HistoryLen() {
				t.Fatal("engine restart lost reasoning or original conversation history")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("next actual exec turn did not return the original thread and new effort")
}

func TestCodexReasoningCLIHelper(t *testing.T) {
	mode := os.Getenv("CC_CONNECT_REASONING_HELPER")
	if mode == "app_server" {
		encoder := json.NewEncoder(os.Stdout)
		scanner := bufio.NewScanner(os.Stdin)
		turn := 0
		for scanner.Scan() {
			var request clientRequestProbe
			if json.Unmarshal(scanner.Bytes(), &request) != nil {
				os.Exit(2)
			}
			if request.ID == nil {
				continue
			}
			result := map[string]any{}
			switch request.Method {
			case "thread/resume":
				result = map[string]any{"thread": map[string]any{"id": request.Params["threadId"]}, "reasoningEffort": "low"}
			case "thread/start":
				os.Exit(4)
			case "turn/start":
				turn++
				result = map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn-%d", turn)}}
			}
			if encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}) != nil {
				os.Exit(3)
			}
			if request.Method == "turn/start" {
				threadID, turnID := request.Params["threadId"], fmt.Sprintf("turn-%d", turn)
				text := fmt.Sprintf("THREAD=%v EFFORT=%v TIER=%v", threadID, request.Params["effort"], request.Params["serviceTier"])
				for _, event := range []any{
					map[string]any{"method": "turn/started", "params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "inProgress"}}},
					map[string]any{"method": "item/completed", "params": map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"type": "agentMessage", "text": text}}},
					map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "completed"}}},
				} {
					if encoder.Encode(event) != nil {
						os.Exit(3)
					}
				}
			}
		}
		os.Exit(0)
	}
	if mode != "exec" {
		return
	}
	if _, err := io.ReadAll(os.Stdin); err != nil {
		os.Exit(2)
	}
	thread, effort := "unexpected-new-thread", "missing"
	for _, arg := range os.Args {
		if arg == "original-thread" {
			thread = arg
		}
		if strings.HasPrefix(arg, "model_reasoning_effort=") {
			effort = strings.Trim(strings.TrimPrefix(arg, "model_reasoning_effort="), "\"")
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, event := range []any{
		map[string]any{"type": "thread.started", "thread_id": thread},
		map[string]any{"type": "item.completed", "item": map[string]any{"type": "agent_message", "text": "THREAD=" + thread + " EFFORT=" + effort}},
		map[string]any{"type": "turn.completed", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}},
	} {
		if encoder.Encode(event) != nil {
			os.Exit(3)
		}
	}
	os.Exit(0)
}
