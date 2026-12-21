package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestAgyEmptyNativeQuestionAnswerIsNotReportedAsSuccess(t *testing.T) {
	for _, output := range []string{"", "  ", "A1:", "A1: \nA2: "} {
		s, err := newAntigravitySession(t.Context(), "unused", nil, t.TempDir(), "", "plan", "fixture", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(output)
		step := agyStreamStep{Index: 1, State: "DONE", ToolName: "ask_question"}
		step.Tool.Output = raw
		stream := agyTurnStream{session: s}
		if err := stream.toolStep(step); err == nil || !strings.Contains(err.Error(), "returned no answer") {
			t.Fatalf("blank native answer was accepted: %q: %v", output, err)
		}
		use, result := <-s.Events(), <-s.Events()
		if use.Type != core.EventToolUse || result.ToolSuccess == nil || *result.ToolSuccess || result.ToolStatus != "failed" {
			t.Fatal("empty question response was reported as successful", use, result)
		}
		_ = s.Close()
	}
	for _, answer := range []string{"A1: main", "Use the core tests"} {
		raw, _ := json.Marshal(answer)
		if agyEmptyQuestionAnswer(raw) {
			t.Fatal("nonempty native answer rejected", answer)
		}
	}
}

func TestAgyStreamConversationSurvivesFailedTurnAndRestart(t *testing.T) {
	if mode := os.Getenv("CC_AGY_STREAM_FIXTURE"); mode != "" {
		if i := slices.Index(os.Args, "--output-format"); i < 0 || os.Args[i+1] != "stream-json" {
			os.Exit(2)
		}
		if os.Args[len(os.Args)-1] == "retry" {
			if i := slices.Index(os.Args, "--conversation"); i < 0 || os.Args[i+1] != "exact-conversation" {
				os.Exit(2)
			}
			fmt.Println(`{"event":"init","conversation_id":"exact-conversation"}`)
			fmt.Println(`{"event":"step_update","step_update":{"conversation_id":"exact-conversation","step_type":"agent_response","text_delta":"continued"}}`)
			fmt.Println(`{"event":"result","result":{"conversation_id":"exact-conversation","status":"SUCCESS","response":"continued","usage":{"input_tokens":3,"output_tokens":2,"cache_read_tokens":1}}}`)
			os.Exit(0)
		}
		fmt.Println(`{"event":"init","conversation_id":"exact-conversation"}`)
		fmt.Println(`{"event":"result","result":{"conversation_id":"exact-conversation","status":"ERROR","error":"upstream EOF"}}`)
		if mode == "exit-error" {
			os.Exit(3)
		}
		os.Exit(0)
	}
	for _, mode := range []string{"exit-error", "result-error"} {
		t.Run(mode, func(t *testing.T) {
			create := func(id string) *antigravitySession {
				s, err := newAntigravitySession(context.Background(), os.Args[0], []string{"-test.run=^TestAgyStreamConversationSurvivesFailedTurnAndRestart$", "--"}, t.TempDir(), "", "plan", id, []string{"CC_AGY_STREAM_FIXTURE=" + mode}, 5*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				return s
			}
			s := create("")
			if err := s.Send("first", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			terminal := collectTurnTerminalEvents(t, s)
			if len(terminal) != 1 || terminal[0].Type != core.EventError || terminal[0].SessionID != "exact-conversation" || s.CurrentSessionID() != "exact-conversation" {
				t.Fatalf("lost native identity on failure: %+v, session=%q", terminal, s.CurrentSessionID())
			}
			restarted := create(s.CurrentSessionID())
			if err := restarted.Send("retry", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			var text strings.Builder
			deadline := time.After(5 * time.Second)
			for {
				select {
				case e := <-restarted.Events():
					if e.Type == core.EventText {
						text.WriteString(e.Content)
					}
					if e.Type == core.EventError {
						t.Fatal(e.Error)
					}
					if e.Type == core.EventResult {
						if text.String() != "continued" || e.InputTokens != 3 || e.OutputTokens != 2 || e.CacheReadInputTokens != 1 {
							t.Fatalf("incorrect stream result: %q %+v", text.String(), e)
						}
						return
					}
				case <-deadline:
					t.Fatal("retry did not complete")
				}
			}
		})
	}
}

func TestAgyStreamRejectsTruncationAndWrongConversation(t *testing.T) {
	s, err := newAntigravitySession(context.Background(), "unused", nil, t.TempDir(), "", "plan", "expected", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	stream := agyTurnStream{session: s}
	if err := stream.line([]byte(`{"event":"init","conversation_id":"expected"}`)); err != nil {
		t.Fatal(err)
	}
	if got := stream.terminal(); got.Type != core.EventError {
		t.Fatal("truncated stream reported success")
	}
	if err := stream.line([]byte(`{"event":"step_update","step_update":{"conversation_id":"other","step_type":"agent_response","text_delta":"private text"}}`)); err == nil {
		t.Fatal("accepted a different conversation")
	}
	select {
	case e := <-s.Events():
		t.Fatalf("unexpected foreign output: %+v", e)
	default:
	}
}

func TestAgyNativeToolStepsReachRichCardsWithoutDuplicateEvents(t *testing.T) {
	s, err := newAntigravitySession(context.Background(), "unused", nil, t.TempDir(), "", "plan", "fixture", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	stream := agyTurnStream{session: s}
	// Shape captured from the native CLI against a synthetic model endpoint.
	active := `{"event":"step_update","step_update":{"conversation_id":"fixture","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"list_dir","tool_info":{"name":"list_dir","parameters":{"DirectoryPath":"fixture"}}}}`
	failed := `{"event":"step_update","step_update":{"conversation_id":"fixture","step_index":2,"state":"ERROR","step_type":"tool","tool_name":"list_dir","tool_info":{"name":"list_dir","parameters":{"DirectoryPath":"fixture"},"error":{"type":"TOOL_ERROR","message":"unknown tool"}}}}`
	for _, line := range []string{active, active, failed, failed, active} {
		if err := stream.line([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	next := func() core.Event {
		t.Helper()
		select {
		case event := <-s.Events():
			return event
		case <-time.After(time.Second):
			t.Fatal("native tool event was discarded")
			return core.Event{}
		}
	}
	use, result := next(), next()
	if use.Type != core.EventToolUse || use.ToolName != "list_dir" || !strings.Contains(use.ToolInput, "DirectoryPath") || use.ToolInputRaw["DirectoryPath"] == nil {
		t.Fatal("tool start was not forwarded", use)
	}
	if result.Type != core.EventToolResult || result.ToolSuccess == nil || *result.ToolSuccess || result.ToolStatus != "failed" || result.ToolResult != "unknown tool" {
		t.Fatal("native tool failure was not forwarded", result)
	}
	select {
	case extra := <-s.Events():
		t.Fatal("repeated step update duplicated a tool", extra)
	default:
	}
	if err := stream.line([]byte(`{"event":"step_update","step_update":{"conversation_id":"fixture","step_index":3,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"output":"public fixture"}}}`)); err != nil {
		t.Fatal(err)
	}
	use, result = next(), next()
	if use.ToolName != "read_file" || result.ToolSuccess == nil || !*result.ToolSuccess || result.ToolResult != "public fixture" {
		t.Fatal("terminal-only tool update lost its outcome", use, result)
	}
}

func TestAgyNativeUsageRemainsAvailableToFinalCardWithZeroCache(t *testing.T) {
	s, err := newAntigravitySession(context.Background(), "unused", nil, t.TempDir(), "", "plan", "fixture", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if s.GetContextUsage() != nil {
		t.Fatal("usage was invented before a native report")
	}
	stream := agyTurnStream{session: s}
	if err := stream.line([]byte(`{"event":"result","result":{"conversation_id":"fixture","status":"SUCCESS","usage":{"input_tokens":4,"output_tokens":6,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":10}}}`)); err != nil {
		t.Fatal(err)
	}
	if event := stream.terminal(); event.Type != core.EventResult {
		t.Fatal("native turn did not finish", event)
	}
	usage := s.GetContextUsage()
	if usage == nil || usage.InputTokens != 4 || usage.OutputTokens != 6 || usage.CachedInputTokens != 0 || usage.ContextWindow != 0 {
		t.Fatal("footer lost usage or invented context capacity", usage)
	}
	usage.InputTokens = 999
	if s.GetContextUsage().InputTokens != 4 {
		t.Fatal("caller mutated the stored usage snapshot")
	}
}
