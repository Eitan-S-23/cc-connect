package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type nativeCompressProbe struct {
	*queuingAgentSession
	started chan struct{}
	finish  chan error
}

func (s *nativeCompressProbe) CompactContext(ctx context.Context) error {
	s.started <- struct{}{}
	select {
	case err := <-s.finish:
		return err
	case <-ctx.Done():
		close(s.finish)
		return ctx.Err()
	}
}

type idleNativeAgent struct{ *stubModelModeAgent }

func (*idleNativeAgent) SupportsNativeCompression() bool { return true }

func TestNativeCompressIdle(t *testing.T) {
	e, a, p := preferenceTestEngine(t, t.TempDir())
	e.agent = &idleNativeAgent{a}
	e.cmdCompress(p, &Message{SessionKey: "plain:user", Content: "/compact", ReplyCtx: "ctx"})
	if got := p.getSent(); len(got) != 1 || got[0] != e.i18n.T(MsgCompressNoSession) {
		t.Fatalf("unexpected idle response: %v", got)
	}
}

func TestNativeCompressStopRetainsThread(t *testing.T) {
	e, _, p := preferenceTestEngine(t, t.TempDir())
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("thread", "stub")
	s.AddHistory("user", "original")
	as := &nativeCompressProbe{newQueuingSession("thread"), make(chan struct{}, 1), make(chan error, 1)}
	e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p, busySession: s}
	t.Cleanup(func() { e.cleanupInteractiveState(key) })
	for _, cmd := range []string{"/compact", "/stop"} {
		e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", Content: cmd, ReplyCtx: "ctx"})
		if cmd == "/compact" {
			select {
			case <-as.started:
			case <-time.After(time.Second):
				t.Fatal("compression did not start")
			}
		}
	}
	select {
	case <-as.finish:
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel compression")
	}
	text := strings.Join(p.getSent(), " ")
	if s.Busy() || s.GetAgentSessionID() != "thread" || s.HistoryLen() != 1 || !strings.Contains(text, e.i18n.T(MsgExecutionStopped)) || strings.Contains(text, e.i18n.T(MsgCompressDone)) {
		t.Fatalf("unexpected stop result: %s", text)
	}
}

func TestNativeCompressUnsupportedKeepsRetry(t *testing.T) {
	e, _, p := preferenceTestEngine(t, t.TempDir())
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	retry := e.beginAutoRetry(key, s, e.sessions)
	for _, cmd := range []string{"/compact", "/compress"} {
		e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", Content: cmd, ReplyCtx: "ctx"})
	}
	if retry.ctx.Err() != nil || !strings.Contains(strings.Join(p.getSent(), " "), e.i18n.T(MsgCompressNotSupported)) {
		t.Fatal("unsupported command canceled retry or was sent as a prompt")
	}
}

func TestNativeCompressExactCommandsAndQueue(t *testing.T) {
	for _, cmd := range []string{"/compact", "/compress"} {
		t.Run(cmd, func(t *testing.T) {
			e, _, p := preferenceTestEngine(t, t.TempDir())
			const key = "plain:user"
			s := e.sessions.GetOrCreateActive(key)
			s.SetAgentSessionID("thread", "stub")
			s.AddHistory("user", "keep")
			as := &nativeCompressProbe{newQueuingSession("thread"), make(chan struct{}, 2), make(chan error, 1)}
			state := &interactiveState{agentSession: as, platform: p, busySession: s}
			e.interactiveStates[key] = state
			t.Cleanup(func() { e.cleanupInteractiveState(key) })
			send := func(text string) {
				e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", Content: text, ReplyCtx: "ctx"})
			}
			for _, bad := range []string{"/compac", "/compact what?", "/compress x"} {
				send(bad)
			}
			if s.Busy() || len(as.started) != 0 {
				t.Fatal("invalid command triggered compression")
			}
			send(cmd)
			select {
			case <-as.started:
			case <-time.After(time.Second):
				t.Fatal("no native request")
			}
			send(cmd)
			send("/ps extra")
			if strings.Count(strings.Join(p.getSent(), " "), e.i18n.T(MsgCompressBusy)) != 2 {
				t.Fatalf("expected busy responses to duplicate compact and /ps: %v", p.getSent())
			}
			send("follow-up")
			if len(as.started) != 0 || !s.Busy() {
				t.Fatal("duplicate request or premature unlock")
			}
			var failure error
			if cmd == "/compress" {
				failure = errors.New("private server message")
			}
			as.finish <- failure
			liveWait(t, func() bool { as.sendMu.Lock(); defer as.sendMu.Unlock(); return len(as.sendCalls) > 0 })
			as.events <- Event{Type: EventResult, Done: true, Content: "ok"}
			liveWait(t, func() bool { return !s.Busy() })
			text := strings.Join(p.getSent(), " ")
			if strings.Contains(text, e.i18n.T(MsgCompressDone)) != (failure == nil) || strings.Contains(text, "private server") || s.GetAgentSessionID() != "thread" || s.HistoryLen() == 0 {
				t.Fatalf("unexpected completion: %s", text)
			}
			as.sendMu.Lock()
			defer as.sendMu.Unlock()
			if len(as.sendCalls) != 1 || !strings.Contains(as.sendCalls[0], "follow-up") {
				t.Fatalf("unexpected prompts: %v", as.sendCalls)
			}
		})
	}
}

func TestNativeCompressRejectsIndirectAndStaleCommands(t *testing.T) {
	for _, test := range []struct{ name, text, extra, saved string }{
		{"alias", "shortcut", "", "thread"},
		{"quote", "/compact", "quoted message", "thread"},
		{"stale", "/compact", "", "other-thread"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, _, p := preferenceTestEngine(t, t.TempDir())
			const key = "plain:user"
			e.AddAlias("shortcut", "/compact")
			s := e.sessions.GetOrCreateActive(key)
			s.SetAgentSessionID(test.saved, "stub")
			as := &nativeCompressProbe{newQueuingSession("thread"), make(chan struct{}, 1), make(chan error, 1)}
			e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p, busySession: s}
			t.Cleanup(func() { e.cleanupInteractiveState(key) })
			retry := e.beginAutoRetry(key, s, e.sessions)
			e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", Content: test.text, ExtraContent: test.extra, ReplyCtx: "ctx"})
			if s.Busy() || retry.ctx.Err() != nil || len(as.started) != 0 {
				t.Fatal("invalid request started compression or canceled retry")
			}
		})
	}
}

func TestNativeCompressTimeoutRetainsThread(t *testing.T) {
	e, _, p := preferenceTestEngine(t, t.TempDir())
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("thread", "stub")
	s.AddHistory("user", "original")
	as := &nativeCompressProbe{newQueuingSession("thread"), make(chan struct{}, 1), make(chan error, 1)}
	e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p, busySession: s}
	t.Cleanup(func() { e.cleanupInteractiveState(key) })
	e.eventIdleTimeout = 30 * time.Millisecond
	e.cmdCompress(p, &Message{SessionKey: key, Content: "/compact", ReplyCtx: "ctx"})
	liveWait(t, func() bool { return !s.Busy() })
	text := strings.Join(p.getSent(), " ")
	if !strings.Contains(text, e.i18n.T(MsgCompressTimeout)) || strings.Contains(text, e.i18n.T(MsgCompressDone)) || s.GetAgentSessionID() != "thread" || s.HistoryLen() != 1 {
		t.Fatal(text)
	}
}
