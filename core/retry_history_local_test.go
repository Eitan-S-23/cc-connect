package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func retrySyncJSON[T any](t *testing.T, value any) T {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// The JSON fixture also runs on the pre-fix code, where the new evidence is
// ignored and /history still exposes the cleaned automatic input.
func TestRetryHistoryLocalSyncCommittedMaintenance(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	if err := e.projectState.SetRetryCleanup(true); err != nil {
		t.Fatal(err)
	}
	const prompt = "identical retry prompt"
	session.History = retrySyncJSON[[]HistoryEntry](t, []map[string]any{
		{"id": "original", "role": "user", "content": prompt},
		{"id": "automatic-copy", "role": "user", "content": prompt},
		{"id": "manual-copy", "role": "user", "content": prompt},
		{"id": "success", "role": "assistant", "content": "useful successful reply"},
	})
	thread := session.GetAgentSessionID()
	failed := retrySyncJSON[RetryHistoryCheckpoint](t, map[string]any{
		"thread_id": thread, "offset": 10, "store_digest": RecoveryContextDigest("store"),
		"chain_id": "chain", "attempt_id": "automatic-attempt", "failure_kind": "rate_limit",
		"prompt_digest":  RecoveryContextDigest("sender prefix: " + prompt),
		"local_input_id": "automatic-copy", "local_input_digest": RecoveryContextDigest(prompt),
	})
	success := RetryHistoryCheckpoint{ThreadID: thread, Offset: 20, StoreDigest: failed.StoreDigest,
		ChainID: "chain", AttemptID: "successful-attempt", Succeeded: true}
	result := retrySyncJSON[RetryHistoryResult](t, map[string]any{
		"Requests": 1, "Bytes": 10, "BackupPath": "retained-native-backup",
		"local_history_edits": []map[string]any{{"attempt_id": "automatic-attempt", "entry_id": "automatic-copy",
			"role": "user", "before_digest": RecoveryContextDigest(prompt), "content": ""}},
	})
	calls := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		calls++
		return result, nil
	}}
	e.agent = a
	runtime, err := base.StartSession(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	state := &interactiveState{agent: a, agentSession: runtime, platform: p, replyCtx: "original-window",
		ccSessionKey: "test:user", currentUserID: "user", busySession: session,
		retryHistory: &retryHistoryRun{failed: []RetryHistoryCheckpoint{failed}, succeeded: &success}}
	e.interactiveStates["test:user"] = state
	gen, locked := session.TryLock()
	if !locked {
		t.Fatal("session lock")
	}
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	session.Unlock(gen)
	history := session.GetHistory(0)
	if len(history) != 3 || history[0].Content != prompt || history[1].Content != prompt || history[2].Content != "useful successful reply" {
		t.Fatalf("committed native cleanup left the automatic copy in local history: %+v", history)
	}
	if calls != 1 || session.GetAgentSessionID() != thread || len(session.retryCleanupReceipts()) != 0 || len(base.prompts()) != 0 {
		t.Fatal("local synchronization replayed work, changed the thread, or failed to settle")
	}
	reloaded := NewSessionManager(e.sessions.StorePath()).FindByID(session.ID)
	if reloaded == nil || len(reloaded.GetHistory(0)) != 3 {
		t.Fatal("local synchronization did not survive reload")
	}
	encryptedSend(e, p, "/history 20", "original-window")
	if text := p.getSent()[len(p.getSent())-1]; strings.Count(text, prompt) != 2 {
		t.Fatal("/history still displayed the automatic copy or lost the identical manual input", text)
	}
	recovered, err := recoveryContext(context.Background(), &stubAgent{}, recoveryTarget{ID: "local:" + session.ID, local: session})
	if err != nil || strings.Count(recovered.Text, prompt) != 2 {
		t.Fatal("local recovery reintroduced the cleaned automatic input", recovered.Text, err)
	}
}
