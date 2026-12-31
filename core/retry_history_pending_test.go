package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRetryHistoryPendingReceiptsAreBoundedClonedAndPersistent(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	request := RetryHistoryRequest{Failed: []RetryHistoryCheckpoint{{ThreadID: session.GetAgentSessionID(), Offset: 10}},
		Succeeded: RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID(), Offset: 20}, NativeTerminal: true,
		Settled: &RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID(), Offset: 30}}
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "receipt", "failed", request, MsgRetryCleanupUnconfirmed, "backup"); err != nil {
		t.Fatal(err)
	}
	request.Failed[0].Offset = 999
	request.Settled.Offset = 999
	reloaded := NewSessionManager(e.sessions.StorePath()).FindByID(session.ID)
	receipts := reloaded.retryCleanupReceipts()
	if len(receipts) != 1 || receipts[0].Request.Failed[0].Offset != 10 || receipts[0].Request.Settled.Offset != 30 || receipts[0].Reason != MsgRetryCleanupUnconfirmed {
		t.Fatal("failed maintenance evidence was aliased or lost during reload")
	}
	receipts[0].Request.Failed[0].Offset = 888
	if reloaded.retryCleanupReceipts()[0].Request.Failed[0].Offset != 10 {
		t.Fatal("snapshot exposed mutable checkpoint evidence")
	}
	for _, id := range []string{"two", "three", "four"} {
		if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", id, "failed", request, MsgRetryCleanupFailed, ""); err != nil {
			t.Fatal(err)
		}
	}
	before := session.retryCleanupReceipts()
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "five", "failed", request, MsgRetryCleanupFailed, ""); !errors.Is(err, errRetryCleanupReceiptLimit) {
		t.Fatal("unbounded pending maintenance evidence was accepted", err)
	}
	if !reflect.DeepEqual(before, session.retryCleanupReceipts()) {
		t.Fatal("existing evidence was evicted to create a new receipt")
	}
}

func TestRetryHistoryPendingReceiptSaveFailureRollsBack(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	request := RetryHistoryRequest{Failed: []RetryHistoryCheckpoint{{Offset: 10}}}
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "keep", "failed", request, MsgRetryCleanupFailed, ""); err != nil {
		t.Fatal(err)
	}
	before := session.retryCleanupReceipts()
	e.sessions.storePath = t.TempDir()
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "new", "failed", request, MsgRetryCleanupFailed, ""); err == nil {
		t.Fatal("failed receipt persistence was reported as success")
	}
	if !reflect.DeepEqual(before, session.retryCleanupReceipts()) {
		t.Fatal("failed write changed the existing evidence")
	}
	if err := removeRetryCleanupReceipt(session, e.sessions, "keep"); err == nil || !reflect.DeepEqual(before, session.retryCleanupReceipts()) {
		t.Fatal("failed discard removed retained evidence")
	}
}

func TestRetryHistoryMaintenanceSettlementFailureHoldsQueues(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	if err := e.projectState.SetRetryCleanup(true); err != nil {
		t.Fatal(err)
	}
	badStore := t.TempDir()
	var calls atomic.Int32
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		calls.Add(1)
		// The cleaner is called under the session manager mutex.
		e.sessions.storePath = badStore
		return RetryHistoryResult{Requests: 1, Bytes: 10, BackupPath: "committed-backup"}, nil
	}}
	e.agent = a
	runtime, err := base.StartSession(context.Background(), session.GetAgentSessionID())
	if err != nil {
		t.Fatal(err)
	}
	state := &interactiveState{agent: a, agentSession: runtime, platform: p, replyCtx: "original-window", ccSessionKey: "test:user", currentUserID: "user", busySession: session,
		retryHistory: &retryHistoryRun{failed: []RetryHistoryCheckpoint{{ThreadID: session.GetAgentSessionID(), Offset: 10}}, succeeded: &RetryHistoryCheckpoint{ThreadID: session.GetAgentSessionID(), Offset: 20}}}
	e.interactiveStates["test:user"] = state
	item := testQueueItem(1)
	item.Conversation, item.Total, item.Done = session.ID, 999, 500
	e.queue.items = []queueItem{item}
	gen, locked := session.TryLock()
	if !locked {
		t.Fatal("session lock")
	}
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	session.Unlock(gen)
	state.mu.Lock()
	held := state.recoveryQueueHeld
	state.mu.Unlock()
	receipts := session.retryCleanupReceipts()
	if !held || !e.queue.items[0].Paused || e.queue.items[0].Done != 500 || e.queue.items[0].Total != 999 {
		t.Fatal("receipt settlement failure allowed automatic work past unconfirmed maintenance")
	}
	if len(receipts) != 1 || receipts[0].Status != "committed" || receipts[0].Backup != "committed-backup" {
		t.Fatal("committed cleanup became eligible for replay after receipt I/O failure")
	}
	card := e.retryCleanupMaintenanceCard(p, &Message{Platform: p.Name(), SessionKey: "test:user", UserID: "user", ReplyCtx: "original-window"}, []string{"retry", receipts[0].ID}, a, e.sessions, "test:user")
	if calls.Load() != 1 || strings.Contains(card.RenderText(), e.i18n.T(MsgRetryCleanupRetryStarted)) {
		t.Fatal("unsettled committed cleanup was run again")
	}
}

func TestRetryHistoryBudgetSettingIsPerBotAndRollsBack(t *testing.T) {
	e, _, _, base, _ := newEncryptedTestFixture(t)
	if e.retryCleanupBudget() != 512<<20 {
		t.Fatal("unexpected default per-thread backup limit")
	}
	e.retryCleanupCommandCard(base, "guest", []string{"budget", "1024"})
	if e.retryCleanupBudget() != 512<<20 {
		t.Fatal("guest changed the backup limit")
	}
	e.retryCleanupCommandCard(base, "user", []string{"budget", "1024"})
	if e.retryCleanupBudget() != 1024<<20 || NewProjectStateStore(e.projectState.storePath).RetryCleanupBackupLimit() != 1024<<20 {
		t.Fatal("per-bot limit did not survive reload")
	}
	e.projectState.storePath = t.TempDir()
	e.retryCleanupCommandCard(base, "user", []string{"budget", "2048"})
	if e.retryCleanupBudget() != 1024<<20 {
		t.Fatal("failed limit save published a new value")
	}
	for _, limit := range []int{-1, 0, 15, 16385} {
		if e.projectState.SetRetryCleanupBackupMiB(limit) == nil {
			t.Fatal("invalid per-thread limit was accepted", limit)
		}
	}
}

func TestRetryHistoryMaintenanceCommandsRejectWrongActorRouteThreadProviderAndBusyState(t *testing.T) {
	for _, mode := range []string{"actor", "route", "thread", "provider", "workspace", "busy", "unsupported", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, base, session := newEncryptedTestFixture(t)
			_ = e.projectState.SetRetryCleanup(true)
			var calls atomic.Int32
			a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
				calls.Add(1)
				return RetryHistoryResult{}, nil
			}}
			e.agent = a
			request := RetryHistoryRequest{Failed: []RetryHistoryCheckpoint{{Offset: 10}}, Succeeded: RetryHistoryCheckpoint{Offset: 20}, NativeTerminal: true}
			if err := e.saveRetryCleanupReceipt(session, e.sessions, a, "test:user", "user", "receipt", "failed", request, MsgRetryCleanupFailed, ""); err != nil {
				t.Fatal(err)
			}
			msg := &Message{Platform: p.Name(), SessionKey: "test:user", UserID: "user", ReplyCtx: "original-window"}
			backend := Agent(a)
			switch mode {
			case "actor":
				msg.UserID = "guest"
			case "route":
				msg.SessionKey = "test:other"
			case "thread":
				session.SetAgentInfo("different-thread", a.Name(), "")
			case "provider":
				session.ActiveProvider = "different-provider"
			case "workspace":
				session.RetryCleanupReceipts[0].WorkDir = "different-workspace"
			case "busy":
				gen, _ := session.TryLock()
				defer session.Unlock(gen)
			case "unsupported":
				backend = base
			case "disabled":
				e.SetDisabledCommands([]string{"queue"})
			}
			before := session.retryCleanupReceipts()
			card := e.retryCleanupMaintenanceCard(p, msg, []string{"retry", "receipt"}, backend, e.sessions, msg.SessionKey)
			if calls.Load() != 0 || !reflect.DeepEqual(before, session.retryCleanupReceipts()) || strings.Contains(card.RenderText(), e.i18n.T(MsgRetryCleanupRetryStarted)) {
				t.Fatal("invalid command started native maintenance or changed evidence")
			}
			starts, _, _ := base.snapshot()
			if len(starts) != 0 {
				t.Fatal("invalid maintenance command started a native runtime")
			}
		})
	}
}

func TestRetryHistoryExplicitReceiptDiscardDoesNotTouchHistoryOrBackups(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	backup := filepath.Join(t.TempDir(), "keep.jsonl")
	if err := os.WriteFile(backup, []byte("retained backup"), 0600); err != nil {
		t.Fatal(err)
	}
	request := RetryHistoryRequest{Failed: []RetryHistoryCheckpoint{{Offset: 10}}}
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "receipt", "failed", request, MsgRetryCleanupFailed, backup); err != nil {
		t.Fatal(err)
	}
	msg := &Message{Platform: p.Name(), SessionKey: "test:user", UserID: "user", ReplyCtx: "original-window"}
	before := session.HistoryLen()
	e.retryCleanupMaintenanceCard(p, msg, []string{"forget", "receipt"}, base, e.sessions, msg.SessionKey)
	if len(session.retryCleanupReceipts()) != 1 {
		t.Fatal("preview discarded maintenance evidence")
	}
	e.retryCleanupMaintenanceCard(p, msg, []string{"forget-confirm", "receipt"}, base, e.sessions, msg.SessionKey)
	data, err := os.ReadFile(backup)
	if err != nil || string(data) != "retained backup" || session.HistoryLen() != before || len(session.retryCleanupReceipts()) != 0 || session.GetAgentSessionID() != "broken-thread" {
		t.Fatal("receipt discard changed native history, backup or ID")
	}
	starts, _, _ := base.snapshot()
	if len(starts) != 0 {
		t.Fatal("receipt discard started model work")
	}
}

func runRetryPendingMaintenanceJourney(t *testing.T) {
	t.Helper()
	e, p, decoy, base, source := newEncryptedTestFixture(t, []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}})
	var calls atomic.Int32
	a := &retryJourneyAgent{retryMaintenanceAgent: &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(_ context.Context, id string, request RetryHistoryRequest) (RetryHistoryResult, error) {
		if id != source.GetAgentSessionID() || len(request.Failed) != 2 || request.Settled == nil {
			t.Error("manual maintenance lost original thread or settled evidence")
		}
		if calls.Add(1) == 1 {
			return RetryHistoryResult{}, ErrRetryHistorySuccessUnconfirmed
		}
		return RetryHistoryResult{Requests: 1, Bytes: 10, BackupPath: "retained-maintenance-backup"}, nil
	}}}
	e.agent = a
	route := struct{ chat, reply string }{"original-chat", "original-reply"}
	encryptedSend(e, p, "/queue cleanup on", route)
	item := testQueueItem(1)
	item.Platform, item.Session, item.Conversation, item.Actor = p.Name(), "test:user", source.ID, "user"
	item.Total, item.Continue, item.Claim, item.Prompt = 4, true, "run", "original repeated task"
	e.queue.items = []queueItem{item}
	send := func() {
		t.Helper()
		e.queue.mu.Lock()
		v := e.queue.items[0]
		e.queue.mu.Unlock()
		msg := v.message(route)
		e.ReceiveMessage(p, msg)
		waitAttentionSessionIdle(t, e, "test:user")
		if err := e.queue.finish(v.ID, msg.queueReceipt.result.Load(), msg.queueReceipt); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() {
		t.Helper()
		e.queue.mu.Lock()
		v := e.queue.items[0]
		e.queue.mu.Unlock()
		if ok, err := e.queue.claim(v, "run"); !ok || err != nil {
			t.Fatal("next queue claim failed", err)
		}
	}
	send()
	_, live, _ := base.snapshot()
	live[0].mu.Lock()
	live[0].pendingEvents = []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}}
	live[0].mu.Unlock()
	claim()
	send()
	claim()
	send()
	if calls.Load() != 1 || len(source.retryCleanupReceipts()) != 1 {
		t.Fatal("refused cleanup did not retain one maintenance receipt")
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgRetryCleanupUnconfirmed)) {
		t.Fatal("user did not see the specific refusal reason")
	}
	e.sessions = NewSessionManager(e.sessions.StorePath())
	source = e.sessions.FindByID(source.ID)
	receipts := source.retryCleanupReceipts()
	if len(receipts) != 1 || len(receipts[0].Request.Failed) != 2 {
		t.Fatal("restart lost failed maintenance provenance")
	}
	e.queue.mu.Lock()
	e.queue.items[0].Paused = true
	beforeQueue := e.queue.items[0]
	e.queue.mu.Unlock()
	prompts := len(base.prompts())
	history := source.HistoryLen()
	encryptedSend(e, p, "/queue cleanup pending", route)
	if !strings.Contains(p.lastCard(t).RenderText(), receipts[0].ID) {
		t.Fatal("retained cleanup receipt was not visible")
	}
	encryptedSend(e, p, "/queue cleanup retry "+receipts[0].ID, route)
	waitAttentionSessionIdle(t, e, "test:user")
	if calls.Load() != 2 || len(source.retryCleanupReceipts()) != 0 || len(base.prompts()) != prompts || source.HistoryLen() != history {
		t.Fatal("maintenance retry replayed model work or failed to settle the receipt")
	}
	e.queue.mu.Lock()
	afterQueue := e.queue.items[0]
	e.queue.mu.Unlock()
	if !reflect.DeepEqual(beforeQueue, afterQueue) || source.GetAgentSessionID() != "broken-thread" {
		t.Fatal("maintenance retry changed queue counts, pause or native ID")
	}
	encryptedSend(e, p, "/queue cleanup retry "+receipts[0].ID, route)
	if calls.Load() != 2 || len(decoy.getSent()) != 0 {
		t.Fatal("duplicate receipt replayed maintenance or replied in another chat")
	}
}
