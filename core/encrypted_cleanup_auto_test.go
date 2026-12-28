package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func runEncryptedCleanupQueuedBudgetJourney(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()}, []Event{})
	encryptedSend(e, p, "/clean-encrypted on", "first-context")
	encryptedSend(e, p, "first original task", "first-context")
	liveWait(t, func() bool { return source.Busy() && len(a.prompts()) == 2 })
	_, sessions, _ := a.snapshot()
	continued := sessions[1]
	continued.mu.Lock()
	continued.pendingEvents = []Event{encryptedFailure()}
	continued.mu.Unlock()
	encryptedSend(e, p, "queued original task", "queued-context")
	continued.events <- Event{Type: EventResult, Content: "first continued task finished", Done: true}
	liveWait(t, func() bool {
		return !source.Busy() && strings.Contains(strings.Join(p.getSent(), "\n"), "continued original task")
	})
	if prompts := a.prompts(); len(prompts) != 4 || prompts[2] != "queued original task" || prompts[3] != encryptedCleanupContinuePrompt {
		t.Fatal("the queued user's new turn did not receive its own bounded repair", prompts, p.getSent())
	}
	_, _, ids := a.snapshot()
	if len(ids) != 2 || source.GetAgentSessionID() != "broken-thread" {
		t.Fatal("queued work reused the original repair budget or replaced the thread")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, delivery := range p.deliveries {
		if strings.Contains(delivery.text, "continued original task") && delivery.ctx != "queued-context" {
			t.Fatal("queued continuation replied to the previous user's context")
		}
	}
}

func TestEncryptedCleanupAutoCanceledOnNewInputStopSwitchAndDisable(t *testing.T) {
	for _, mode := range []string{"new-input", "off", "new", "switch", "stop"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
			var other *Session
			if mode == "switch" {
				other = e.sessions.NewSession("test:user", "other-work")
				other.SetAgentSessionID("other-thread", a.Name())
				a.listed = []AgentSessionInfo{{ID: "other-thread", Summary: "other-work"}}
				if _, err := e.sessions.SwitchSession("test:user", source.ID); err != nil {
					t.Fatal(err)
				}
			}
			actionDone := make(chan struct{})
			var once sync.Once
			a.onClose = func() {
				once.Do(func() {
					defer close(actionDone)
					command := "/clean-encrypted off"
					switch mode {
					case "new-input":
						command = "new user input"
					case "new":
						command = "/new"
					case "switch":
						command = "/switch other-thread"
					case "stop":
						command = "/stop"
					}
					encryptedSend(e, p, command, "new-context")
				})
			}
			encryptedSend(e, p, "/clean-encrypted on", "ctx")
			encryptedSend(e, p, "original task", "ctx")
			select {
			case <-actionDone:
			case <-time.After(3 * time.Second):
				t.Fatal("automatic repair did not close its original runtime")
			}
			waitAttentionSessionIdle(t, e, "test:user")
			if mode == "new-input" {
				if len(a.prompts()) != 1 || !source.encryptedHistoryBlocked() {
					t.Fatal("new input bypassed the encrypted-history barrier")
				}
			}
			_, _, ids := a.snapshot()
			if len(ids) != 0 || strings.Contains(strings.Join(a.prompts(), "\n"), encryptedCleanupContinuePrompt) {
				t.Fatal("canceled repair modified history or sent a stale continuation")
			}
			if source.GetAgentSessionID() != "broken-thread" {
				t.Fatal("canceling automatic repair altered the original native ID")
			}
			active := e.sessions.GetOrCreateActive("test:user")
			if mode == "new" && active == source || mode == "switch" && active != other {
				t.Fatal("automatic repair overrode an explicit selection")
			}
			if mode == "off" && e.projectState.EncryptedCleanupAutoEnabled() {
				t.Fatal("OFF was not persisted during cancellation")
			}
			if mode == "new-input" {
				encryptedSend(e, p, "/clean-encrypted now", "new-context")
				liveWait(t, func() bool { return len(a.prompts()) == 2 && !source.Busy() })
				if a.prompts()[1] != "new user input" {
					t.Fatal("manual repair lost the retained new input", a.prompts())
				}
			}
		})
	}
}

func TestEncryptedCleanupAutoCanceledDuringCleanupRetainsNewInput(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	started := make(chan struct{})
	a.cleanup = func(ctx context.Context, _ string) (EncryptedContentCleanupResult, error) {
		close(started)
		<-ctx.Done()
		return EncryptedContentCleanupResult{}, ctx.Err()
	}
	encryptedSend(e, p, "/clean-encrypted on", "ctx")
	encryptedSend(e, p, "original task", "ctx")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cleanup did not begin")
	}
	// ReceiveMessage cancels the attempt before it waits for pinned file I/O.
	encryptedSend(e, p, "replacement user task", "replacement-context")
	waitAttentionSessionIdle(t, e, "test:user")
	if len(a.prompts()) != 1 || !source.encryptedHistoryBlocked() {
		t.Fatal("canceled cleanup sent a new message into corrupt history")
	}
	a.mu.Lock()
	a.cleanup = nil
	a.mu.Unlock()
	encryptedSend(e, p, "/clean-encrypted now", "replacement-context")
	liveWait(t, func() bool { return !source.Busy() && len(a.prompts()) == 2 })
	if prompts := a.prompts(); prompts[1] != "replacement user task" {
		t.Fatal("canceled cleanup lost the new task", prompts)
	}
	if source.GetAgentSessionID() != "broken-thread" || e.sessions.GetOrCreateActive("test:user") != source {
		t.Fatal("cancellation changed the selected conversation")
	}
}

func TestEncryptedCleanupAutoFailureRetainsBindingWithoutContinuation(t *testing.T) {
	for _, mode := range []string{"cleanup", "close", "resume", "different-resume-id"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
			switch mode {
			case "cleanup":
				a.cleanupErr = errors.New("backup or replacement failed")
			case "close":
				a.closeErr = ErrSessionResumeUnsafe
			case "resume":
				a.resumeErr = errors.New("cannot resume original thread")
			case "different-resume-id":
				a.resumeID = "wrong-thread"
			}
			encryptedSend(e, p, "/clean-encrypted on", "ctx")
			encryptedSend(e, p, "original task", "ctx")
			waitAttentionSessionIdle(t, e, "test:user")
			starts, _, ids := a.snapshot()
			if mode == "close" && len(ids) != 0 || mode != "close" && len(ids) != 1 {
				t.Fatal("unsafe close or failed repair invoked the wrong cleanup count", ids)
			}
			for _, start := range starts {
				if start.id != "broken-thread" {
					t.Fatal("failure silently started a fresh native thread", starts)
				}
			}
			if len(a.prompts()) != 1 || source.GetAgentSessionID() != "broken-thread" ||
				e.sessions.GetOrCreateActive("test:user") != source {
				t.Fatal("failed automatic repair replayed work or replaced the original binding")
			}
			if text := strings.Join(p.getSent(), "\n"); !strings.Contains(text, "cleanup failed") {
				t.Fatal("missing automatic failure receipt", text)
			}
		})
	}
}

func TestEncryptedCleanupAutoCurrentGuards(t *testing.T) {
	for _, mode := range []string{"canceled", "off", "activation", "native-id", "selection", "generation",
		"stopped", "attention-stop", "new-message", "heartbeat", "relay", "setup", "runtime", "state-removed"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, a, source := newEncryptedTestFixture(t)
			if err := e.projectState.SetEncryptedCleanupAuto(true); err != nil {
				t.Fatal(err)
			}
			gen, ok := source.TryLock()
			if !ok {
				t.Fatal("lock")
			}
			defer source.Unlock(gen)
			runtime := &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: "broken-thread"}
			state := &interactiveState{agentSession: runtime, agent: a, platform: p, replyCtx: "ctx",
				busySession: source, currentUserID: "user", ccSessionKey: "test:user"}
			e.interactiveStates["test:user"] = state
			r := e.beginAutoRetry("test:user", source, e.sessions, "test:user")
			defer r.cancel()
			selection := source.GetExplicitActivatedAt()
			check := func() bool {
				return e.encryptedCleanupCurrent(r, state, source, e.sessions, "test:user", gen,
					"broken-thread", selection, runtime)
			}
			if !check() {
				t.Fatal("valid original turn was rejected")
			}
			switch mode {
			case "canceled":
				e.cancelAutoRetry("test:user")
			case "off":
				if err := e.projectState.SetEncryptedCleanupAuto(false); err != nil {
					t.Fatal(err)
				}
			case "activation":
				source.MarkExplicitlyActivated()
			case "native-id":
				source.SetAgentSessionID("different-thread", a.Name())
			case "selection":
				e.sessions.NewSession("test:user", "new selection")
			case "generation":
				source.ForceUnlock()
			case "stopped":
				state.markStopped()
			case "attention-stop":
				state.attentionStopRequested = true
			case "new-message":
				state.pendingMessages = []queuedMessage{{content: "new task", platform: p, replyCtx: "ctx"}}
			case "heartbeat":
				state.fromHeartbeat = true
			case "relay":
				state.activeRelayTurn = &relayTurn{}
			case "setup":
				state.activeSetup = &relaySetupDelivery{}
			case "runtime":
				state.agentSession = nil
			case "state-removed":
				delete(e.interactiveStates, "test:user")
			}
			if check() {
				t.Fatal("automatic cleanup ignored guard", mode)
			}
		})
	}
}

func TestEncryptedCleanupAutoNextOriginalTurnGetsNewBudget(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	encryptedSend(e, p, "/clean-encrypted on", "ctx")
	encryptedSend(e, p, "first original task", "ctx")
	waitAttentionSessionIdle(t, e, "test:user")
	_, live, _ := a.snapshot()
	if len(live) != 2 {
		t.Fatal("initial automatic continuation was not attempted")
	}
	live[1].mu.Lock()
	live[1].pendingEvents = []Event{encryptedFailure()}
	live[1].mu.Unlock()
	encryptedSend(e, p, "second original task", "ctx")
	liveWait(t, func() bool { return !source.Busy() && len(a.prompts()) == 4 })
	starts, _, ids := a.snapshot()
	if len(starts) != 3 || len(ids) != 2 || a.prompts()[3] != encryptedCleanupContinuePrompt {
		t.Fatal("a previous turn exhausted a new user turn's repair budget")
	}
}
