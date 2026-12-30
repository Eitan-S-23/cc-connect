package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type retryMaintenanceAgent struct {
	*encryptedTestAgent
	clean func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error)
}

func (a *retryMaintenanceAgent) CleanRetryHistory(ctx context.Context, id string, r RetryHistoryRequest) (RetryHistoryResult, error) {
	return a.clean(ctx, id, r)
}

func TestRetryHistoryMaintenanceClosesOnlyMatchingRuntimeAndKeepsChatQueue(t *testing.T) {
	e, p, decoy, base, session := newEncryptedTestFixture(t)
	if err := e.projectState.SetRetryCleanup(true); err != nil {
		t.Fatal(err)
	}
	closed := false
	base.onClose = func() { closed = true }
	as, err := base.StartSession(context.Background(), session.GetAgentSessionID())
	if err != nil {
		t.Fatal(err)
	}
	other := &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: "other-thread"}
	e.interactiveStates["test:other"] = &interactiveState{agentSession: other, agent: base, platform: decoy, replyCtx: "other-window"}
	cleaned := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(_ context.Context, id string, r RetryHistoryRequest) (RetryHistoryResult, error) {
		cleaned++
		if !closed || as.Alive() || !other.Alive() || id != session.GetAgentSessionID() || !r.NativeTerminal || len(r.Failed) != 1 {
			t.Error("unsafe maintenance lifecycle")
		}
		return RetryHistoryResult{Requests: 1, Failures: 2, Bytes: 500, BackupPath: "fixture-backup"}, nil
	}}
	e.agent = a
	run := &retryHistoryRun{failed: []RetryHistoryCheckpoint{{ThreadID: session.GetAgentSessionID(), Offset: 10}}, succeeded: &RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID(), Offset: 20}}
	state := &interactiveState{agentSession: as, agent: a, platform: p, replyCtx: "original-window", ccSessionKey: "test:user", currentUserID: "user", busySession: session, retryHistory: run, pendingMessages: []queuedMessage{{content: "manual supplement", replyCtx: "original-window", platform: p}}}
	e.interactiveStates["test:user"] = state
	gen, ok := session.TryLock()
	if !ok {
		t.Fatal("session lock")
	}
	defer session.Unlock(gen)
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	state.mu.Lock()
	runtime, pending, actor := state.agentSession, len(state.pendingMessages), state.currentUserID
	state.mu.Unlock()
	if cleaned != 1 || runtime == nil || runtime == as || runtime.CurrentSessionID() != session.GetAgentSessionID() || pending != 1 || actor != "user" || !other.Alive() || !session.contextIdentityProtected() {
		t.Fatal("maintenance changed thread/chat/pending queue")
	}
	if len(decoy.getSent()) != 0 || !strings.Contains(strings.Join(p.getSent(), "\n"), "fixture-backup") {
		t.Fatal("receipt left originating chat or was missing")
	}
	starts, _, _ := base.snapshot()
	if len(starts) != 2 || starts[1].id != session.GetAgentSessionID() || !strings.Contains(strings.Join(starts[1].env, "\n"), "CC_SESSION_KEY=test:user") {
		t.Fatal("resume lost original source route", starts)
	}
}

func TestRetryHistoryMaintenanceQueuedTurnReadsTheResumedRuntime(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	_ = e.projectState.SetRetryCleanup(true)
	cleaned := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		cleaned++
		return RetryHistoryResult{Requests: 1, Failures: 1, Bytes: 500, BackupPath: "fixture-backup"}, nil
	}}
	e.agent = a
	as, _ := base.StartSession(context.Background(), session.GetAgentSessionID())
	state := &interactiveState{agentSession: as, agent: a, platform: p, replyCtx: "original-window", ccSessionKey: "test:user", currentUserID: "user", busySession: session,
		retryHistory:    &retryHistoryRun{failed: []RetryHistoryCheckpoint{{ThreadID: session.GetAgentSessionID(), Offset: 10}}, current: &RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID(), Offset: 20}},
		pendingMessages: []queuedMessage{{content: "next queued work", replyCtx: "original-window", platform: p, userID: "user", msgPlatform: "test", msgSessionKey: "test:user", messageID: "queued-message"}}}
	e.interactiveStates["test:user"] = state
	gen, _ := session.TryLock()
	defer session.Unlock(gen)
	as.(*encryptedTestSession).events <- Event{Type: EventResult, Done: true, Content: "first successful turn", SessionID: session.GetAgentSessionID()}
	done := make(chan struct{})
	go func() {
		e.processInteractiveEvents(state, session, e.sessions, "test:user", "first-message", time.Now(), nil, nil, "original-window", gen)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("queued turn waited on the closed pre-cleanup runtime")
	}
	text := strings.Join(p.getSent(), "\n")
	if cleaned != 1 || !strings.Contains(text, "first successful turn") || !strings.Contains(text, "continued original task") || strings.Contains(text, "agent process exited") {
		t.Fatal("cleanup stranded the next original-window queued turn", text)
	}
	_, live, _ := base.snapshot()
	if len(live) != 2 || len(live[1].getSentPrompts()) != 1 || !strings.Contains(live[1].getSentPrompts()[0], "next queued work") {
		t.Fatal("next work did not use the resumed original ID")
	}
}

func TestRetryHistoryRecordsNativeSuccessAndKeepsQueueCountAndPauses(t *testing.T) {
	q := &sessionQueue{}
	v := testQueueItem(1)
	v.Total = 999
	v.Done = 500
	v.Failed = 500
	v.Continue = true
	v.Claim = "run"
	v.Paused = true
	cp := RetryHistoryCheckpoint{ThreadID: "native", Offset: 20}
	run := &retryHistoryRun{failed: []RetryHistoryCheckpoint{{ThreadID: "native", Offset: 10}}, current: &cp}
	receipt := &sessionQueueReceipt{id: v.ID}
	state := &interactiveState{retryHistory: run, queueReceipt: receipt}
	state.recordQueueResult(true)
	if receipt.result.Load() != queueSucceeded || run.succeeded == nil || len(receipt.retryFailures) != 1 {
		t.Fatal("native success/provenance was lost")
	}
	q.items = []queueItem{v}
	if err := q.finish(v.ID, queueSucceeded, receipt); err != nil {
		t.Fatal(err)
	}
	if q.items[0].Done != 501 || q.items[0].Failed != 500 || !q.items[0].Paused || q.items[0].Total != 999 {
		t.Fatal("cleanup changed execution count or explicit pause", q.items[0])
	}
	state.retryHistory = nil
	state.recordQueueResult(true)
	if len(receipt.retryFailures) != 0 {
		t.Fatal("normal repeated success retained a failed-chain cleanup candidate")
	}
}

func TestRetryHistoryRejectsStoppedAndNonterminalMaintenance(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	_ = e.projectState.SetRetryCleanup(true)
	called := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		called++
		return RetryHistoryResult{}, nil
	}}
	as, _ := base.StartSession(context.Background(), session.GetAgentSessionID())
	state := &interactiveState{agent: a, agentSession: as, platform: p, ccSessionKey: "test:user", retryHistory: &retryHistoryRun{failed: []RetryHistoryCheckpoint{{ThreadID: session.GetAgentSessionID()}}}}
	e.interactiveStates["test:user"] = state
	gen, _ := session.TryLock()
	defer session.Unlock(gen)
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	state.stopped = true
	state.retryHistory.succeeded = &RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID()}
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	if called != 0 || !as.Alive() {
		t.Fatal("nonterminal/stopped work cleaned history")
	}
}

func TestCUJ_Retry1_OpenEnableReloadDisableSettingsWithoutCleaning(t *testing.T) {
	p := &encryptedTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}}
	a := &stubAgent{}
	e := NewEngine("retry", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	e.SetProjectStateStore(NewProjectStateStore(filepath.Join(t.TempDir(), "project.json")))
	e.SetAdminFrom("owner")
	t.Cleanup(func() { _ = e.Stop() })
	send := func(text string) {
		e.ReceiveMessage(p, &Message{Platform: "test", SessionKey: "test:owner", UserID: "owner", Content: text, ReplyCtx: "ctx"})
	}
	send("/queue settings")
	if !strings.Contains(p.lastCard(t).RenderText(), "OFF") || e.retryCleanupEnabled() {
		t.Fatal("cleanup default was not off")
	}
	send("/queue cleanup on")
	if !e.retryCleanupEnabled() || !strings.Contains(p.lastCard(t).RenderText(), "Saved for this bot") {
		t.Fatal("toggle did not save")
	}
	e.SetProjectStateStore(NewProjectStateStore(e.projectState.storePath))
	send("/queue settings")
	if !strings.Contains(strings.ToLower(p.lastCard(t).RenderText()), "success: on") {
		t.Fatal("reload lost per-bot settings")
	}
	send("/autoretry cleanup off")
	if e.retryCleanupEnabled() || e.autoRetryEnabled() {
		t.Fatal("cleanup/automatic retry switches were coupled")
	}
}

func TestRetryHistorySettingsRejectUnauthorizedAndFailedPersistence(t *testing.T) {
	e, _, _, base, _ := newEncryptedTestFixture(t)
	_ = e.retryCleanupCommandCard(base, "guest", []string{"on"})
	if e.retryCleanupEnabled() {
		t.Fatal("guest enabled cleanup")
	}
	current := e.projectState.storePath
	e.projectState.Save()
	e.projectState.storePath = current + "/invalid"
	card := e.retryCleanupCommandCard(base, "user", []string{"on"})
	if e.retryCleanupEnabled() || !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifySaveFailed)) {
		t.Fatal("failed save published setting")
	}
}

func TestRecoveryUnconfirmedPausesQueuesAndKeepsNativeIdentity(t *testing.T) {
	e, _, _, a, session := newEncryptedTestFixture(t)
	state := &interactiveState{pendingMessages: []queuedMessage{{content: "queued manual request"}}, queueReceipt: &sessionQueueReceipt{}}
	item := testQueueItem(1)
	item.Conversation = session.ID
	item.Total = 999
	item.Done = 500
	item.Claim = "run"
	e.queue.items = []queueItem{item}
	session.RecoveryContext = "snapshot"
	session.RecoveryAttempts = map[string]bool{session.GetAgentSessionID() + ":" + RecoveryContextDigest("snapshot"): true}
	if !e.holdRecoveryQueueFailure(state, session, errors.Join(errRecoveryUnconfirmed, errors.New("history unavailable"))) || !state.recoveryQueueHeld || len(state.pendingMessages) != 1 || state.queueReceipt.result.Load() != queueNotSent {
		t.Fatal("unknown recovery dropped pending input")
	}
	if !e.queue.items[0].Paused || e.queue.items[0].Done != 500 || !session.contextIdentityProtected() || session.GetAgentSessionID() != "broken-thread" {
		t.Fatal("unknown recovery changed execution count or original ID")
	}
	if e.holdRecoveryQueueFailure(state, session, errors.New("ordinary provider error")) {
		t.Fatal("ordinary errors were mistaken for uncertain delivery")
	}
	_ = a
}
