package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type agyStreamResult struct {
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Response       string `json:"response"`
	Error          string `json:"error"`
	Usage          *struct {
		Input      int `json:"input_tokens"`
		Output     int `json:"output_tokens"`
		CacheRead  int `json:"cache_read_tokens"`
		CacheWrite int `json:"cache_write_tokens"`
		Thinking   int `json:"thinking_tokens"`
		Total      int `json:"total_tokens"`
	} `json:"usage"`
}

type agyToolState struct {
	started  bool
	terminal bool
}

type agyStreamStep struct {
	ConversationID string `json:"conversation_id"`
	Index          int    `json:"step_index"`
	Type           string `json:"step_type"`
	State          string `json:"state"`
	Text           string `json:"text_delta"`
	ToolName       string `json:"tool_name"`
	Tool           struct {
		Name       string          `json:"name"`
		Parameters map[string]any  `json:"parameters"`
		Output     json.RawMessage `json:"output"`
		Error      *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"tool_info"`
}

type agyTurnStream struct {
	session    *antigravitySession
	structured bool
	text       strings.Builder
	result     *agyStreamResult
	tools      map[int]agyToolState
}

func (s *agyTurnStream) emit(e core.Event) error {
	select {
	case s.session.events <- e:
		return nil
	case <-s.session.ctx.Done():
		return s.session.ctx.Err()
	}
}

func (s *agyTurnStream) identify(id string) error {
	if id == "" {
		return nil
	}
	previous := s.session.CurrentSessionID()
	if previous != "" && previous != id {
		return errors.New("antigravity: output belongs to a different conversation")
	}
	if previous == "" {
		s.session.chatID.Store(id)
		// Persist identity before a possible upstream error, so retry can resume.
		return s.emit(core.Event{Type: core.EventText, SessionID: id})
	}
	return nil
}

func (s *agyTurnStream) line(line []byte) error {
	if len(line) == 0 {
		return nil
	}
	var frame struct {
		Event          string           `json:"event"`
		ConversationID string           `json:"conversation_id"`
		Step           agyStreamStep    `json:"step_update"`
		Result         *agyStreamResult `json:"result"`
	}
	if json.Unmarshal(line, &frame) != nil || frame.Event == "" {
		if s.structured {
			return errors.New("antigravity: malformed stream output")
		}
		// Keep configured text-only wrappers compatible; never guess their ID.
		return s.emit(core.Event{Type: core.EventText, Content: string(line) + "\n"})
	}
	s.structured = true
	if err := s.identify(frame.ConversationID); err != nil {
		return err
	}
	switch frame.Event {
	case "step_update":
		if err := s.identify(frame.Step.ConversationID); err != nil {
			return err
		}
		if frame.Step.Type == "agent_response" && frame.Step.Text != "" {
			s.text.WriteString(frame.Step.Text)
			return s.emit(core.Event{Type: core.EventText, Content: frame.Step.Text})
		}
		if frame.Step.Type == "tool" {
			return s.toolStep(frame.Step)
		}
	case "result":
		if frame.Result == nil || s.result != nil {
			return errors.New("antigravity: invalid duplicate or empty result")
		}
		if err := s.identify(frame.Result.ConversationID); err != nil {
			return err
		}
		s.result = frame.Result
		if strings.HasPrefix(s.result.Response, s.text.String()) {
			if tail := s.result.Response[s.text.Len():]; tail != "" {
				s.text.WriteString(tail)
				return s.emit(core.Event{Type: core.EventText, Content: tail})
			}
		}
	}
	return nil
}

func (s *agyTurnStream) toolStep(step agyStreamStep) error {
	name := step.ToolName
	if name == "" {
		name = step.Tool.Name
	}
	if name == "" {
		return nil
	}
	if s.tools == nil {
		s.tools = make(map[int]agyToolState)
	}
	state := s.tools[step.Index]
	if state.terminal {
		return nil
	}
	if !state.started {
		if err := s.emit(core.Event{Type: core.EventToolUse, ToolName: name, ToolInput: formatAgyToolInput(step.Tool.Parameters), ToolInputRaw: step.Tool.Parameters}); err != nil {
			return err
		}
		state.started = true
	}
	if step.State == "DONE" || step.State == "ERROR" || step.State == "CANCELLED" {
		success := step.State == "DONE" && step.Tool.Error == nil
		var questionErr error
		if name == "ask_question" && success && agyEmptyQuestionAnswer(step.Tool.Output) {
			success = false
			questionErr = errors.New("antigravity: native ask_question returned no answer; no approval was granted; use cc-connect relay ask for delegated clarification")
		}
		event := core.Event{Type: core.EventToolResult, ToolName: name, ToolSuccess: &success, ToolStatus: "completed"}
		if !success {
			event.ToolStatus = "failed"
		}
		if step.Tool.Error != nil {
			event.ToolResult = step.Tool.Error.Message
		} else if len(step.Tool.Output) > 0 {
			var text string
			if json.Unmarshal(step.Tool.Output, &text) == nil {
				event.ToolResult = text
			} else {
				event.ToolResult = string(step.Tool.Output)
			}
		}
		if questionErr != nil {
			event.ToolResult = questionErr.Error()
		}
		if err := s.emit(event); err != nil {
			return err
		}
		state.terminal = true
		s.tools[step.Index] = state
		if questionErr != nil {
			return questionErr
		}
	}
	s.tools[step.Index] = state
	return nil
}

func agyEmptyQuestionAnswer(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return false // Unknown structured output is not evidence of a blank answer.
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		label, answer, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(answer) != "" || len(label) < 2 || label[0] != 'A' {
			return false
		}
		for _, c := range label[1:] {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

func (s *agyTurnStream) terminal() core.Event {
	e := core.Event{Type: core.EventResult, Done: true, SessionID: s.session.CurrentSessionID()}
	if s.result != nil {
		s.session.usageMu.Lock()
		s.session.usage = nil
		if usage := s.result.Usage; usage != nil {
			e.InputTokens, e.OutputTokens, e.CacheReadInputTokens = usage.Input, usage.Output, usage.CacheRead
			e.CacheCreationInputTokens = usage.CacheWrite
			input := usage.Input
			if usage.Total > 0 && usage.Total == input+usage.CacheRead+usage.CacheWrite+usage.Output {
				input += usage.CacheRead + usage.CacheWrite
			}
			e.TurnUsage = &core.TurnUsage{Input: input, Output: usage.Output, Read: usage.CacheRead, Write: usage.CacheWrite, Reasoning: usage.Thinking, Calls: -1}
			s.session.usage = &core.ContextUsage{
				ObservedAt: time.Now(), TurnOutputTokens: usage.Output,
				InputTokens: usage.Input, OutputTokens: usage.Output,
				CachedInputTokens: usage.CacheRead, CacheCreationInputTokens: usage.CacheWrite,
				ReasoningOutputTokens: usage.Thinking, TotalTokens: usage.Total,
			}
		}
		s.session.usageMu.Unlock()
		if s.result.Status != "SUCCESS" {
			e.Type, e.Done = core.EventError, false
			e.Error = fmt.Errorf("antigravity: %s: %s", s.result.Status, s.result.Error)
		}
	} else if s.structured {
		e.Type, e.Done, e.Error = core.EventError, false, errors.New("antigravity: stream ended without a result")
	}
	return e
}
