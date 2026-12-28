package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func encryptedPending(t *testing.T, e *Engine, key string) []queuedMessage {
	t.Helper()
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if state == nil {
		t.Fatal("missing queue owner")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return append([]queuedMessage(nil), state.pendingMessages...)
}

func runEncryptedCleanupPendingQueueJourney(t *testing.T) {
	for _, mode := range []string{"automatic", "off", "cleanup-fails", "error-repeats"} {
		t.Run(mode, func(t *testing.T) {
			events := [][]Event{[]Event{}}
			if mode == "error-repeats" {
				events = append(events, []Event{encryptedFailure()})
			}
			e, p, _, a, source := newEncryptedTestFixture(t, events...)
			if mode != "off" {
				encryptedSend(e, p, "/clean-encrypted on", "original-context")
			}
			entered, release := make(chan struct{}), make(chan struct{})
			a.cleanup = func(ctx context.Context, _ string) (EncryptedContentCleanupResult, error) {
				close(entered)
				select {
				case <-release:
					if mode == "cleanup-fails" {
						return a.cleanupResult, errors.New("replacement failed")
					}
					return a.cleanupResult, nil
				case <-ctx.Done():
					return EncryptedContentCleanupResult{}, ctx.Err()
				}
			}
			encryptedSend(e, p, "original task", "original-context")
			liveWait(t, func() bool { return len(a.prompts()) == 1 && source.Busy() })
			for i := 1; i <= 3; i++ {
				encryptedSend(e, p, fmt.Sprintf("pending task %d", i), fmt.Sprintf("pending-context-%d", i))
			}
			_, runtimes, _ := a.snapshot()
			runtimes[0].events <- encryptedFailure()
			if mode != "off" {
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("pre-existing pending messages prevented automatic cleanup")
				}
				if len(a.prompts()) != 1 || len(encryptedPending(t, e, "test:user")) != 3 {
					t.Fatal("pending prompts were consumed before cleanup completed")
				}
				close(release)
			}
			waitAttentionSessionIdle(t, e, "test:user")
			if mode == "automatic" {
				liveWait(t, func() bool { return len(a.prompts()) == 5 && !source.Busy() })
				if prompts := a.prompts(); prompts[1] != encryptedCleanupContinuePrompt ||
					strings.Join(prompts[2:], "|") != "pending task 1|pending task 2|pending task 3" {
					t.Fatal("cleanup changed the queue order or continuation", prompts)
				}
				if source.encryptedHistoryBlocked() || len(encryptedPending(t, e, "test:user")) != 0 {
					t.Fatal("successful repair left the queue frozen")
				}
			} else {
				expected := 1
				if mode == "error-repeats" {
					expected = 2
				}
				if len(a.prompts()) != expected || !source.encryptedHistoryBlocked() ||
					len(encryptedPending(t, e, "test:user")) != 3 {
					t.Fatal("disabled or failed repair consumed pending messages", a.prompts())
				}
				if !NewSessionManager(e.sessions.storePath).GetOrCreateActive("test:user").encryptedHistoryBlocked() {
					t.Fatal("encrypted-history barrier did not survive restart")
				}
				encryptedSend(e, p, "pending task 4", "pending-context-4")
				if len(a.prompts()) != expected || len(encryptedPending(t, e, "test:user")) != 4 {
					t.Fatal("new input bypassed the failed-history barrier")
				}
				a.mu.Lock()
				a.cleanup = nil
				a.mu.Unlock()
				encryptedSend(e, p, "/clean-encrypted now", "manual-context")
				liveWait(t, func() bool { return len(a.prompts()) == expected+4 && !source.Busy() })
				if got := strings.Join(a.prompts()[expected:], "|"); got != "pending task 1|pending task 2|pending task 3|pending task 4" {
					t.Fatal("manual repair dropped or reordered retained messages", got)
				}
				if source.encryptedHistoryBlocked() {
					t.Fatal("manual cleanup did not release the barrier")
				}
			}
			if source.GetAgentSessionID() != "broken-thread" || e.sessions.GetOrCreateActive("test:user") != source {
				t.Fatal("queue handling silently selected a new thread")
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			for _, delivery := range p.deliveries {
				if delivery.text == "continued original task" {
					if _, ok := delivery.ctx.(string); !ok || !strings.HasPrefix(delivery.ctx.(string), "pending-context-") &&
						delivery.ctx != "original-context" {
						t.Fatal("queued reply was rerouted to the cleanup window")
					}
				}
			}
		})
	}
}

func TestEncryptedCleanupNativeQueuePersistsBlockedStateAndResumesAfterRepair(t *testing.T) {
	e, _, _, a, source := newEncryptedTestFixture(t, []Event{})
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}, cards: make(chan *Card, 64)}
	data := t.TempDir()
	e.dataDir = data
	e.platforms = []Platform{p}
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	encryptedSend(e, p, "original task", "original-context")
	liveWait(t, func() bool { return len(a.prompts()) == 1 && source.Busy() })
	for i := 1; i <= 3; i++ {
		encryptedSend(e, p, fmt.Sprintf("native queued task %d", i), "original-context")
	}
	_, runtimes, _ := a.snapshot()
	runtimes[0].events <- encryptedFailure()
	waitAttentionSessionIdle(t, e, "test:user")
	scope := queueScope{"test", "test:user", "test:user", source.ID, "user"}
	items := e.queue.view(scope)
	if len(items) != 3 || len(a.prompts()) != 1 {
		t.Fatal("native queue advanced after the encrypted error")
	}
	for _, item := range items {
		if !item.Paused || !item.EncryptedHold || item.Done != 0 || item.Claim != "" {
			t.Fatal("native queued task was consumed instead of held", item)
		}
	}
	if _, reason := e.queueAction(scope, items, []string{"resumeall", queueStamp(items)}, &CardFormSubmission{}); reason != MsgEncryptedQueuePaused {
		t.Fatal("resume-all bypassed known invalid encrypted history")
	}
	if err := e.Stop(); err != nil {
		t.Fatal(err)
	}
	restarted := NewEngine(e.name, a, []Platform{p}, e.sessions.storePath, LangEnglish)
	restarted.dataDir = data
	restarted.SetAdminFrom("user")
	t.Cleanup(func() { _ = restarted.Stop() })
	if err := restarted.Start(); err != nil {
		t.Fatal(err)
	}
	active := restarted.sessions.GetOrCreateActive("test:user")
	if !active.encryptedHistoryBlocked() || len(restarted.queue.view(scope)) != 3 {
		t.Fatal("restart lost the blocked session or its durable queue")
	}
	encryptedSend(restarted, p, "native queued task 4", "original-context")
	if len(a.prompts()) != 1 || len(restarted.queue.view(scope)) != 4 {
		t.Fatal("new input after restart reached the broken agent")
	}
	encryptedSend(restarted, p, "/clean-encrypted now", "original-context")
	liveWait(t, func() bool { return len(a.prompts()) == 5 && !active.Busy() && len(restarted.queue.view(scope)) == 0 })
	if strings.Join(a.prompts()[1:], "|") != "native queued task 1|native queued task 2|native queued task 3|native queued task 4" ||
		active.GetAgentSessionID() != "broken-thread" || active.encryptedHistoryBlocked() {
		t.Fatal("manual cleanup replayed the failed prompt or changed native queue order")
	}
}

func TestEncryptedCleanupNativeQueueExplicitPausesRemainPaused(t *testing.T) {
	e, _, _, a, source := newEncryptedTestFixture(t, []Event{})
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}, cards: make(chan *Card, 64)}
	e.platforms = []Platform{p}
	e.dataDir = t.TempDir()
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	encryptedSend(e, p, "/clean-encrypted on", "ctx")
	encryptedSend(e, p, "original task", "ctx")
	liveWait(t, func() bool { return len(a.prompts()) == 1 && source.Busy() })
	for i := 1; i <= 3; i++ {
		encryptedSend(e, p, fmt.Sprintf("native task %d", i), "ctx")
	}
	scope := queueScope{"test", "test:user", "test:user", source.ID, "user"}
	items := e.queue.view(scope)
	if _, reason := e.queueAction(scope, items, []string{"pause", items[1].ID, items[1].Revision}, &CardFormSubmission{}); reason != "" {
		t.Fatal(reason)
	}
	_, runtimes, _ := a.snapshot()
	runtimes[0].events <- encryptedFailure()
	liveWait(t, func() bool { return len(a.prompts()) == 4 && !source.Busy() && len(e.queue.view(scope)) == 1 })
	remaining := e.queue.view(scope)[0]
	if remaining.Prompt != "native task 2" || !remaining.Paused || remaining.EncryptedHold ||
		strings.Join(a.prompts(), "|") != "original task|"+encryptedCleanupContinuePrompt+"|native task 1|native task 3" {
		t.Fatal("repair resumed an explicitly paused task or changed task order", a.prompts())
	}
}

func TestEncryptedCleanupNativeQueuePersistenceFailureCannotDispatch(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t)
	source.mu.Lock()
	source.EncryptedBlockedThreadID = "broken-thread"
	source.mu.Unlock()
	scope := queueScope{"test", "test:user", "test:user", source.ID, "user"}
	v := testQueueItem(1)
	v.queueScope = scope
	e.queue.items = []queueItem{v}
	// Even an unpaused/old persisted item cannot bypass the session barrier.
	native := &queueTestPlatform{stubPlatformEngine: p.stubPlatformEngine, cards: make(chan *Card, 8)}
	e.platforms = []Platform{native}
	e.tryQueueTurn(v)
	if len(a.prompts()) != 0 || e.queue.items[0].Done != 0 || e.queue.items[0].Claim != "" {
		t.Fatal("native dispatch ignored the persisted encrypted-history barrier")
	}
	if _, reason := e.queueAction(scope, []queueItem{v}, []string{"resume", v.ID, v.Revision}, &CardFormSubmission{}); reason != MsgEncryptedQueuePaused {
		t.Fatal("individual resume bypassed the barrier")
	}
}

func TestEncryptedCleanupWorkspaceUsesOriginalSessionKey(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	if err := e.projectState.SetEncryptedCleanupAuto(true); err != nil {
		t.Fatal(err)
	}
	const key = "workspace:test:user"
	gen, ok := source.TryLock()
	if !ok {
		t.Fatal("lock")
	}
	go e.processInteractiveMessageWith(p, recoveryUserMessage("workspace original task"), source, a, e.sessions, key, "", "test:user", gen)
	liveWait(t, func() bool { return len(a.prompts()) == 2 && !source.Busy() })
	starts, _, ids := a.snapshot()
	if len(ids) != 1 || ids[0] != "broken-thread" || e.sessions.ActiveSessionID(key) != "" {
		t.Fatal("workspace cleanup created or selected a synthetic conversation")
	}
	for _, start := range starts {
		if start.id != "broken-thread" || !strings.Contains(strings.Join(start.env, "|"), "CC_SESSION_KEY=test:user") {
			t.Fatal("workspace repair lost the original public chat key")
		}
	}
}

func TestEncryptedCleanupHoldDoesNotModifyOtherConversationOrManualPause(t *testing.T) {
	q := &sessionQueue{}
	one, two, paused := testQueueItem(1), testQueueItem(2), testQueueItem(3)
	two.Conversation = "s2"
	paused.Paused = true
	q.items = []queueItem{one, two, paused}
	if err := q.encryptedHold(one.Key, one.Conversation, true); err != nil {
		t.Fatal(err)
	}
	if !q.items[0].EncryptedHold || q.items[1].Paused || q.items[2].EncryptedHold {
		t.Fatal("encrypted pause crossed conversation or explicit-pause boundaries")
	}
	if err := q.encryptedHold(one.Key, one.Conversation, false); err != nil {
		t.Fatal(err)
	}
	if q.items[0].Paused || q.items[0].EncryptedHold || q.items[1].Paused || !q.items[2].Paused {
		t.Fatal("release did not preserve the original pause states")
	}
	q.path = filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(q.path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := q.encryptedHold(one.Key, one.Conversation, true); err == nil || q.items[0].Paused {
		t.Fatal("queue save failure published a partial state")
	}
}
