package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

type agyStreamResult struct {
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Response       string `json:"response"`
	Error          string `json:"error"`
	Usage          struct {
		Input     int `json:"input_tokens"`
		Output    int `json:"output_tokens"`
		CacheRead int `json:"cache_read_tokens"`
	} `json:"usage"`
}

type agyTurnStream struct {
	session    *antigravitySession
	structured bool
	text       strings.Builder
	result     *agyStreamResult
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
		Event          string `json:"event"`
		ConversationID string `json:"conversation_id"`
		Step           struct {
			ConversationID string `json:"conversation_id"`
			Type           string `json:"step_type"`
			Text           string `json:"text_delta"`
		} `json:"step_update"`
		Result *agyStreamResult `json:"result"`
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

func (s *agyTurnStream) terminal() core.Event {
	e := core.Event{Type: core.EventResult, Done: true, SessionID: s.session.CurrentSessionID()}
	if s.result != nil {
		e.InputTokens, e.OutputTokens, e.CacheReadInputTokens = s.result.Usage.Input, s.result.Usage.Output, s.result.Usage.CacheRead
		if s.result.Status != "SUCCESS" {
			e.Type, e.Done = core.EventError, false
			e.Error = fmt.Errorf("antigravity: %s: %s", s.result.Status, s.result.Error)
		}
	} else if s.structured {
		e.Type, e.Done, e.Error = core.EventError, false, errors.New("antigravity: stream ended without a result")
	}
	return e
}
