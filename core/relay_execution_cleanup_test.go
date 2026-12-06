package core

import (
	"sync/atomic"
	"testing"
)

type relayCleanupSession struct {
	stubAgentSession
	cancelled atomic.Int32
	closed    atomic.Int32
}

func (s *relayCleanupSession) CancelTurn() error { s.cancelled.Add(1); return nil }
func (s *relayCleanupSession) Close() error      { s.closed.Add(1); return nil }

func TestRelayFinishedIsolatedSessionClosesInsteadOfRemainingReusable(t *testing.T) {
	f := newLiveFixture(t)
	session := &relayCleanupSession{}
	key := "relay-execution:completed-task"
	f.b.interactiveMu.Lock()
	f.b.interactiveStates[key] = &interactiveState{agentSession: session, platform: f.pb, replyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	f.b.interactiveMu.Unlock()
	if !f.b.stopInteractiveSessionTask(key, false, nil, true) {
		t.Fatal("isolated state missing")
	}
	if !f.b.awaitSessionClose(key) {
		t.Fatal("close did not finish")
	}
	if session.closed.Load() != 1 || session.cancelled.Load() != 0 {
		t.Fatal("finished isolated process retained as a daily reusable session")
	}
}
