package core

import (
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/stretchr/testify/require"
)

func TestContextGuardRetainsChildResultWithoutWakingPausedParent(t *testing.T) {
	f, _, parent, session, id := startRelayPSParent(t, "original-parent-message")
	parent.events <- Event{Type: EventResult, Content: "Waiting for child", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
	session.mu.Lock()
	session.ContextBlockedThreadID = session.AgentSessionID
	session.ContextProtectedThreadID = session.AgentSessionID
	session.mu.Unlock()
	f.a.sessions.Save()
	f.as.events <- Event{Type: EventResult, Content: "Child completed while parent context was paused", Done: true}
	liveWait(t, func() bool { task, err := f.rm.tasks.Get(id); return err == nil && task.Terminal() })
	task, err := f.rm.tasks.Get(id)
	require.NoError(t, err)
	require.True(t, needsRelayWake(task), "keep the undelivered result pending")
	for range 3 {
		f.a.resumeRelayBatch(task.SourceRoute, []relaytask.Task{*task})
	}
	select {
	case prompt := <-parent.prompts:
		t.Fatal("paused parent was repeatedly woken", prompt)
	case <-time.After(30 * time.Millisecond):
	}
	task, err = f.rm.tasks.Get(id)
	require.NoError(t, err)
	require.Empty(t, task.Continuation)
	require.True(t, task.ResumePending)
	require.False(t, session.Busy())
	session.mu.Lock()
	session.ContextBlockedThreadID = ""
	session.mu.Unlock()
	f.a.resumeRelayBatch(task.SourceRoute, []relaytask.Task{*task})
	require.Contains(t, liveAwaitPrompt(t, parent.liveTestSession), "Child completed while parent context was paused")
	parent.events <- Event{Type: EventResult, Content: "Parent received the retained child result", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
}
