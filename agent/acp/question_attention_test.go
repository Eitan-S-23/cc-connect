package acp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestCursorAskQuestionEmitsAttentionSignalBeforeAcknowledgement(t *testing.T) {
	s, _, requests := newTestSession(t, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.onServerRequest("cursor/ask_question", json.RawMessage(`42`), json.RawMessage(`{"question":"Which database?"}`))
	}()
	var response struct {
		ID     int            `json:"id"`
		Result map[string]any `json:"result"`
	}
	if err := json.NewDecoder(requests).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.ID != 42 || response.Result == nil {
		t.Fatal("question extension acknowledgement changed")
	}
	select {
	case event := <-s.Events():
		if event.Type != core.EventToolUse || event.ToolName != "ask_question" || event.RequestID != "42" || event.ToolInput == "" {
			t.Fatalf("question signal lost: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("cursor question was silently acknowledged without an attention signal")
	}
	<-done
}
