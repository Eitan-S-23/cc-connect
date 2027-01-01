package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func retryLocalFixture() ([]HistoryEntry, RetryHistoryRequest, []RetryHistoryLocalEdit) {
	const prompt = "same retry input and manual instruction"
	const failure = "API error: upstream failed before doing work"
	history := []HistoryEntry{
		{ID: "original", Role: "user", Content: prompt},
		{ID: "automatic", Role: "user", Content: prompt},
		{ID: "failure", Role: "assistant", Content: failure},
		{ID: "manual", Role: "user", Content: prompt},
		{Role: "user", Content: prompt},
		{ID: "successful-input", Role: "user", Content: prompt},
		{ID: "successful-output", Role: "assistant", Content: "useful success"},
		{ID: "partial", Role: "assistant", Content: "useful partial work"},
	}
	for i := range history {
		history[i].Timestamp = time.Unix(int64(i+1), 0)
	}
	failed := RetryHistoryCheckpoint{ThreadID: "native", StoreDigest: "store", ChainID: "chain", AttemptID: "failed",
		LocalInputID: "automatic", LocalInputDigest: RecoveryContextDigest(prompt),
		LocalResultID: "failure", LocalResultDigest: RecoveryContextDigest(failure)}
	first := failed
	first.AttemptID, first.KeepRequest, first.LocalInputID = "original-attempt", true, "original"
	first.LocalResultID, first.LocalResultDigest = "", ""
	request := RetryHistoryRequest{NativeTerminal: true, Failed: []RetryHistoryCheckpoint{first, failed},
		Succeeded: RetryHistoryCheckpoint{ThreadID: "native", StoreDigest: "store", ChainID: "chain", AttemptID: "success", Succeeded: true,
			LocalInputID: "successful-input", LocalResultID: "successful-output"}}
	input, _ := failed.LocalHistoryEdit("user", "sender prefix: "+prompt, "[retry]")
	output, _ := failed.LocalHistoryEdit("assistant", failure, "API error: upstream failed")
	return history, request, []RetryHistoryLocalEdit{input, output}
}

func TestRetryHistoryLocalSyncCandidatePreservesManualUnknownOriginalAndSuccess(t *testing.T) {
	history, request, edits := retryLocalFixture()
	before := slices.Clone(history)
	candidate, changes, err := retryLocalHistoryCandidate(history, request, edits)
	if err != nil || changes != 2 || len(candidate) != len(history)-1 {
		t.Fatal("exact local synchronization failed", changes, candidate, err)
	}
	for _, entry := range candidate {
		if entry.ID == "automatic" {
			t.Fatal("automatic duplicate remained")
		}
		if entry.ID == "failure" {
			if entry.Content != edits[1].Content || !entry.Timestamp.Equal(history[2].Timestamp) {
				t.Fatal("failure synchronization changed identity or timestamp")
			}
			continue
		}
		index := slices.IndexFunc(before, func(old HistoryEntry) bool { return old.ID == entry.ID })
		if index < 0 || entry != before[index] {
			t.Fatal("manual, unknown, useful or successful history changed", entry)
		}
	}
	if !reflect.DeepEqual(history, before) {
		t.Fatal("candidate construction mutated live history")
	}
	again, changes, err := retryLocalHistoryCandidate(candidate, request, edits)
	if err != nil || changes != 0 || !reflect.DeepEqual(again, candidate) {
		t.Fatal("the same committed edit was not idempotent", changes, err)
	}
}

func TestRetryHistoryLocalSyncCandidateRejectsUnsafeReferences(t *testing.T) {
	for _, mode := range []string{"thread", "store", "chain", "attempt", "empty-attempt", "original", "original-alias", "success", "digest", "role", "unknown", "duplicate-id", "conflicting-edits", "conflicting-checkpoints", "longer", "compacted", "recovered", "terminal"} {
		t.Run(mode, func(t *testing.T) {
			history, request, edits := retryLocalFixture()
			switch mode {
			case "thread":
				request.Failed[1].ThreadID = "other"
			case "store":
				request.Failed[1].StoreDigest = "other"
			case "chain":
				request.Failed[1].ChainID = "other"
			case "attempt":
				edits[0].AttemptID = "other"
			case "empty-attempt":
				request.Failed[1].AttemptID, edits[0].AttemptID = "", ""
			case "original":
				edits[0].EntryID, edits[0].AttemptID = "original", "original-attempt"
			case "original-alias":
				request.Failed[1].LocalInputID, edits[0].EntryID = "original", "original"
			case "success":
				request.Failed[1].LocalInputID = request.Succeeded.LocalInputID
				edits[0].EntryID = request.Succeeded.LocalInputID
			case "digest":
				history[1].Content += " manually edited"
			case "role":
				edits[0].Role = "assistant"
			case "unknown":
				edits[0].EntryID = "not-in-this-history"
			case "duplicate-id":
				history[3].ID = history[1].ID
			case "conflicting-edits":
				conflict := edits[0]
				conflict.Content = "invented text"
				edits = append(edits, conflict)
			case "conflicting-checkpoints":
				conflict := request.Failed[1]
				conflict.AttemptID = "different-attempt"
				request.Failed = append(request.Failed, conflict)
			case "longer":
				edits[1].Content = strings.Repeat("unverified replacement", 10)
			case "compacted":
				history[1].Compacted = true
			case "recovered":
				history[1].Content = recoveredHistoryStart + "Source session ID: native. " + recoveredHistoryBody + "snapshot" + recoveredHistoryEnd + "current request"
				request.Failed[1].LocalInputDigest = RecoveryContextDigest(history[1].Content)
				edits[0].BeforeDigest = request.Failed[1].LocalInputDigest
			case "terminal":
				request.NativeTerminal = false
			}
			before := slices.Clone(history)
			if _, _, err := retryLocalHistoryCandidate(history, request, edits); err == nil {
				t.Fatal("unsafe synchronization was accepted")
			}
			if !reflect.DeepEqual(before, history) {
				t.Fatal("rejected synchronization changed history")
			}
		})
	}
}

func TestRetryHistoryLocalSyncRollbackPreservesConcurrentBackgroundAppend(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	history, request, edits := retryLocalFixture()
	for i := range request.Failed {
		request.Failed[i].ThreadID = session.GetAgentSessionID()
	}
	request.Succeeded.ThreadID = session.GetAgentSessionID()
	session.History = history
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "committed", "committed", request, MsgRetryCleanupReceiptCommitted, "backup", RetryHistoryResult{LocalHistoryEdits: edits}); err != nil {
		t.Fatal(err)
	}
	blocker := &Session{ID: "snapshot-blocker"}
	blocker.mu.Lock()
	var unblock sync.Once
	release := func() { unblock.Do(blocker.mu.Unlock) }
	defer release()
	e.sessions.mu.Lock()
	e.sessions.sessions[blocker.ID] = blocker
	e.sessions.storePath = t.TempDir()
	e.sessions.mu.Unlock()
	done := make(chan struct{})
	var settleErr error
	go func() {
		_, settleErr = settleRetryCleanupReceipt(session, e.sessions, "committed")
		close(done)
	}()
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("local settlement did not exit after releasing the snapshot")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for session.HistoryLen() != len(history)-1 {
		if time.Now().After(deadline) {
			t.Fatal("local candidate was not published before the blocked snapshot")
		}
		time.Sleep(time.Millisecond)
	}
	session.AddHistory("assistant", "background output appended during persistence")
	release()
	<-done
	after := session.GetHistory(0)
	if settleErr == nil || len(after) != len(history)+1 || !reflect.DeepEqual(after[:len(history)], history) || after[len(history)].Content != "background output appended during persistence" || len(session.retryCleanupReceipts()) != 1 {
		t.Fatal("failed settlement lost prior history, concurrent output, or its committed receipt", after, settleErr)
	}
}

func TestRetryHistoryLocalSyncCompleteWriteFailureCanSettleWithoutNativeReplay(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	if err := e.projectState.SetRetryCleanup(true); err != nil {
		t.Fatal(err)
	}
	history, request, edits := retryLocalFixture()
	for i := range request.Failed {
		request.Failed[i].ThreadID = session.GetAgentSessionID()
	}
	request.Succeeded.ThreadID = session.GetAgentSessionID()
	session.History = history
	store, badStore := e.sessions.StorePath(), t.TempDir()
	calls := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		calls++
		e.sessions.storePath = badStore
		return RetryHistoryResult{Requests: 1, Failures: 1, BackupPath: "committed-backup", LocalHistoryEdits: edits}, nil
	}}
	e.agent = a
	runtime, err := base.StartSession(context.Background(), session.GetAgentSessionID())
	if err != nil {
		t.Fatal(err)
	}
	state := &interactiveState{agent: a, agentSession: runtime, platform: p, replyCtx: "original-window", ccSessionKey: "test:user", currentUserID: "user", busySession: session,
		retryHistory: &retryHistoryRun{failed: request.Failed, succeeded: &request.Succeeded}}
	e.interactiveStates["test:user"] = state
	item := testQueueItem(1)
	item.Conversation, item.Total, item.Done = session.ID, 9, 3
	e.queue.items = []queueItem{item}
	gen, locked := session.TryLock()
	if !locked {
		t.Fatal("session lock")
	}
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	session.Unlock(gen)
	receipts := session.retryCleanupReceipts()
	if calls != 1 || len(receipts) != 1 || receipts[0].Status != "committed" || len(receipts[0].LocalHistoryEdits) != 2 || !reflect.DeepEqual(session.GetHistory(0), history) || !e.queue.items[0].Paused {
		t.Fatal("failed local settlement lost committed evidence or allowed automatic work")
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgRetryCleanupLocalSyncFailed)) {
		t.Fatal("user did not see the separate local synchronization failure")
	}
	beforeQueue := e.queue.items[0]
	starts, _, _ := base.snapshot()
	e.sessions.mu.Lock()
	e.sessions.storePath = store
	e.sessions.mu.Unlock()
	encryptedSend(e, p, "/queue cleanup settle "+receipts[0].ID, "original-window")
	afterStarts, _, _ := base.snapshot()
	if calls != 1 || len(afterStarts) != len(starts) || len(base.prompts()) != 0 || len(session.retryCleanupReceipts()) != 0 || len(session.GetHistory(0)) != len(history)-1 || !reflect.DeepEqual(e.queue.items[0], beforeQueue) {
		t.Fatal("metadata-only settlement replayed native work or changed queue state")
	}
	reloaded := NewSessionManager(store).FindByID(session.ID)
	if reloaded == nil || len(reloaded.GetHistory(0)) != len(history)-1 || len(reloaded.retryCleanupReceipts()) != 0 || reloaded.GetAgentSessionID() != "broken-thread" {
		t.Fatal("metadata-only settlement was not atomically persisted in the same thread")
	}
}

func TestRetryHistoryLocalSyncLegacyAndUnchangedNativeRetainHistory(t *testing.T) {
	history, request, _ := retryLocalFixture()
	for i := range request.Failed {
		request.Failed[i].LocalInputID, request.Failed[i].LocalResultID = "", ""
	}
	got, changes, err := retryLocalHistoryCandidate(history, request, nil)
	if err != nil || changes != 0 || !reflect.DeepEqual(got, history) {
		t.Fatal("legacy or unproven native records were guessed from repeated text")
	}
	cp := RetryHistoryCheckpoint{AttemptID: "attempt"}
	if _, ok := cp.LocalHistoryEdit("user", "same text", "[retry]"); ok {
		t.Fatal("a legacy checkpoint manufactured a local identity")
	}
	cp.LocalResultID, cp.LocalResultDigest = "result", RecoveryContextDigest("different partial output")
	if _, ok := cp.LocalHistoryEdit("assistant", "API error: failed", ""); ok {
		t.Fatal("native failure removed different useful local output")
	}
}

func TestRetryHistoryLocalSyncReceiptRollbackReloadAndMetadataOnlyRetry(t *testing.T) {
	e, p, decoy, base, session := newEncryptedTestFixture(t)
	history, request, edits := retryLocalFixture()
	for i := range request.Failed {
		request.Failed[i].ThreadID = session.GetAgentSessionID()
	}
	request.Succeeded.ThreadID = session.GetAgentSessionID()
	session.History = history
	result := RetryHistoryResult{Requests: 1, Failures: 1, LocalHistoryEdits: edits}
	if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "committed", "committed", request, MsgRetryCleanupReceiptCommitted, "native-backup", result); err != nil {
		t.Fatal(err)
	}
	result.LocalHistoryEdits[0].EntryID = "mutated-caller"
	if session.retryCleanupReceipts()[0].LocalHistoryEdits[0].EntryID != "automatic" {
		t.Fatal("committed local evidence aliases the cleaner's result")
	}
	path := e.sessions.StorePath()
	e.sessions.storePath = t.TempDir()
	if _, err := settleRetryCleanupReceipt(session, e.sessions, "committed"); err == nil || !reflect.DeepEqual(history, session.GetHistory(0)) || len(session.retryCleanupReceipts()) != 1 {
		t.Fatal("failed local persistence removed history or the committed receipt", err)
	}
	e.sessions = NewSessionManager(path)
	session = e.sessions.FindByID(session.ID)
	if session == nil || len(session.retryCleanupReceipts()[0].LocalHistoryEdits) != 2 {
		t.Fatal("reload lost the exact committed local edits")
	}
	item := testQueueItem(1)
	item.Conversation, item.Paused, item.Done, item.Total = session.ID, true, 3, 9
	e.queue.items = []queueItem{item}
	encryptedSend(e, p, "/queue cleanup pending", "original-window")
	if !strings.Contains(p.lastCard(t).RenderText(), e.i18n.T(MsgRetryCleanupLocalSync)) {
		t.Fatal("committed receipt did not offer metadata-only synchronization")
	}
	encryptedSend(e, p, "/queue cleanup settle committed", "original-window")
	if !strings.Contains(p.lastCard(t).RenderText(), e.i18n.Tf(MsgRetryCleanupLocalSynced, 2)) || len(session.GetHistory(0)) != len(history)-1 || len(session.retryCleanupReceipts()) != 0 {
		t.Fatal("metadata-only synchronization did not settle exact local history")
	}
	if len(base.prompts()) != 0 || !reflect.DeepEqual(e.queue.items, []queueItem{item}) || len(decoy.getSent()) != 0 {
		t.Fatal("local synchronization sent model work, resumed the queue, or changed the route")
	}
	encryptedSend(e, p, "/queue cleanup settle committed", "original-window")
	if len(base.prompts()) != 0 || len(session.GetHistory(0)) != len(history)-1 {
		t.Fatal("duplicate synchronization changed history or dispatched work")
	}
}

func TestRetryHistoryLocalSyncCardRejectsWrongScopeAndBusyState(t *testing.T) {
	for _, mode := range []string{"actor", "route", "thread", "provider", "workspace", "busy", "disabled", "uncommitted"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, base, session := newEncryptedTestFixture(t)
			history, request, edits := retryLocalFixture()
			for i := range request.Failed {
				request.Failed[i].ThreadID = session.GetAgentSessionID()
			}
			request.Succeeded.ThreadID = session.GetAgentSessionID()
			session.History = history
			if err := e.saveRetryCleanupReceipt(session, e.sessions, base, "test:user", "user", "receipt", "committed", request, MsgRetryCleanupReceiptCommitted, "backup", RetryHistoryResult{LocalHistoryEdits: edits}); err != nil {
				t.Fatal(err)
			}
			msg := &Message{Platform: p.Name(), SessionKey: "test:user", UserID: "user", ReplyCtx: "original-window"}
			switch mode {
			case "actor":
				msg.UserID = "guest"
			case "route":
				msg.SessionKey = "test:other"
			case "thread":
				session.SetAgentInfo("other-thread", base.Name(), "")
			case "provider":
				session.ActiveProvider = "other"
			case "workspace":
				session.RetryCleanupReceipts[0].WorkDir = "other"
			case "busy":
				gen, _ := session.TryLock()
				defer session.Unlock(gen)
			case "disabled":
				e.SetDisabledCommands([]string{"queue"})
			case "uncommitted":
				session.RetryCleanupReceipts[0].Status = "failed"
			}
			before := session.retryCleanupReceipts()
			card := e.retryCleanupMaintenanceCard(p, msg, []string{"settle", "receipt"}, base, e.sessions, msg.SessionKey)
			if !reflect.DeepEqual(before, session.retryCleanupReceipts()) || !reflect.DeepEqual(history, session.GetHistory(0)) || strings.Contains(card.RenderText(), e.i18n.Tf(MsgRetryCleanupLocalSynced, 2)) {
				t.Fatal("invalid metadata-only action changed retained evidence")
			}
		})
	}
}

func runRetryLocalHistorySyncJourney(t *testing.T) {
	t.Helper()
	e, p, _, base, session := newEncryptedTestFixture(t, []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}})
	a := &retryJourneyAgent{retryMaintenanceAgent: &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(_ context.Context, _ string, request RetryHistoryRequest) (RetryHistoryResult, error) {
		if len(request.Failed) != 2 || request.Failed[1].LocalInputID == "" {
			t.Error("live dispatch did not capture an exact local input identity")
		}
		edit, ok := request.Failed[1].LocalHistoryEdit("user", "native input", "[retry]")
		if !ok {
			t.Error("cleaned native input did not yield its local dispatch reference")
		}
		return RetryHistoryResult{Requests: 1, Bytes: 10, BackupPath: "native-backup", LocalHistoryEdits: []RetryHistoryLocalEdit{edit}}, nil
	}}}
	e.agent = a
	encryptedSend(e, p, "/queue cleanup on", "original-window")
	item := testQueueItem(1)
	item.Platform, item.Session, item.Conversation, item.Actor = p.Name(), "test:user", session.ID, "user"
	item.Prompt, item.Total, item.Continue, item.Claim = "original retry task", 4, true, "run"
	e.queue.items = []queueItem{item}
	send := func() {
		t.Helper()
		v := e.queue.items[0]
		msg := v.message("original-window")
		e.ReceiveMessage(p, msg)
		waitAttentionSessionIdle(t, e, "test:user")
		if err := e.queue.finish(v.ID, msg.queueReceipt.result.Load(), msg.queueReceipt); err != nil {
			t.Fatal(err)
		}
	}
	send()
	_, live, _ := base.snapshot()
	live[0].mu.Lock()
	live[0].pendingEvents = []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}}
	live[0].mu.Unlock()
	for i := 0; i < 2; i++ {
		if ok, err := e.queue.claim(e.queue.items[0], "run"); err != nil || !ok {
			t.Fatal("automatic queue claim", err)
		}
		send()
	}
	encryptedSend(e, p, "/history 20", "original-window")
	text := p.getSent()[len(p.getSent())-1]
	if strings.Count(text, item.Prompt) != 2 || !strings.Contains(text, "continued original task") {
		t.Fatal("history did not preserve only the original and successful requests", text)
	}
	before := len(base.prompts())
	encryptedSend(e, p, "new distinct follow-up", "original-window")
	waitAttentionSessionIdle(t, e, "test:user")
	prompts := base.prompts()
	if len(prompts) != before+1 || prompts[len(prompts)-1] != "new distinct follow-up" || session.GetAgentSessionID() != "broken-thread" {
		t.Fatal("ordinary continuation reinjected local history or changed the native thread", prompts)
	}
	for _, prompt := range prompts {
		if strings.Contains(prompt, "local_input") || strings.Contains(prompt, "attempt_id") {
			t.Fatal("internal history metadata reached the model")
		}
	}
	if got := e.queue.items[0]; got.Done != 3 || got.Failed != 2 || got.Total != 4 {
		t.Fatal("history synchronization changed queue accounting", fmt.Sprint(got))
	}
}
