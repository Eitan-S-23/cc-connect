package claudecode

import (
	"github.com/chenhg5/cc-connect/core"
	"testing"
)

func TestSumFailedResultWithMultipleCalls(t *testing.T) {
	cs := &claudeSession{ctx: t.Context(), events: make(chan core.Event, 8)}
	cs.sessionID.Store("test")
	for _, id := range []string{"one", "one", "two"} {
		cs.handleAssistant(map[string]any{"message": map[string]any{"id": id}})
	}
	cs.handleResult(map[string]any{"is_error": true, "usage": map[string]any{"input_tokens": 20.0, "output_tokens": 5.0, "cache_creation_input_tokens": 10.0, "cache_read_input_tokens": 70.0}})
	ev := <-cs.events
	u := ev.TurnUsage
	if ev.Type != core.EventError || u == nil || u.Calls != 2 || u.Input != 100 || u.Read != 70 || u.Output != 5 {
		t.Fatal(ev, u)
	}
}
