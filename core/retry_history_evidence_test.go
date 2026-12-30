package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type evidenceCheckpointSession struct {
	*encryptedTestSession
	captured string
	fail     bool
}

func (s *evidenceCheckpointSession) CaptureRetryHistory(_ context.Context, prompt string) (RetryHistoryCheckpoint, error) {
	s.captured = prompt
	if s.fail {
		return RetryHistoryCheckpoint{}, errors.New("unavailable")
	}
	cp := NewRetryHistoryCheckpoint([]byte("prefix\n"), s.CurrentSessionID(), prompt)
	cp.StoreDigest = RecoveryContextDigest("native-store")
	return cp, nil
}

func TestRetryHistoryLiveFailureProofStaysOutOfPromptAndSurvivesQueueJSON(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	if err := e.projectState.SetRetryCleanup(true); err != nil {
		t.Fatal(err)
	}
	a := &retryMaintenanceAgent{encryptedTestAgent: base}
	as := &evidenceCheckpointSession{encryptedTestSession: &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: session.GetAgentSessionID()}}
	receipt := &sessionQueueReceipt{id: "queue-chain", original: true}
	state := &interactiveState{agent: a, queueReceipt: receipt}
	e.beginRetryHistory(state, &Message{UserID: "user", queueReceipt: receipt})
	prompt := "unchanged original user task"
	e.captureRetryHistory(state, as, prompt, false)
	state.recordQueueResult(false, errors.New("HTTP 429 rate_limit_exceeded"))
	if as.captured != prompt || len(receipt.retryFailures) != 1 || receipt.retryFailures[0].FailureKind != "rate_limit" || !receipt.retryFailures[0].KeepRequest {
		t.Fatal("live native failure/provenance was not recorded")
	}
	data, err := json.Marshal(receipt.retryFailures)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), prompt) || len(data) > 1024 {
		t.Fatal("metadata duplicated the prompt or was unexpectedly large")
	}
	var restored []RetryHistoryCheckpoint
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	receipt.retryFailures, receipt.original = restored, false
	e.beginRetryHistory(state, &Message{UserID: "user", queueReceipt: receipt})
	e.captureRetryHistory(state, as, prompt, false)
	state.recordQueueResult(true)
	if !restored[0].HasBridgeFailureProof(*state.retryHistory.succeeded) || state.retryHistory.succeeded.KeepRequest {
		t.Fatal("same queue chain did not survive persistence")
	}
	if as.captured != prompt {
		t.Fatal("internal metadata entered the model prompt")
	}
}

func TestRetryHistoryCaptureFailureKeepsFirstKnownRequestAndAvoidsStaleLogEvidence(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	_ = e.projectState.SetRetryCleanup(true)
	state := &interactiveState{agent: &retryMaintenanceAgent{encryptedTestAgent: base}}
	as := &evidenceCheckpointSession{encryptedTestSession: &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: session.GetAgentSessionID()}, fail: true}
	e.beginRetryHistory(state, &Message{UserID: "user"})
	e.captureRetryHistory(state, as, "task", false)
	as.fail = false
	e.captureRetryHistory(state, as, "task", false)
	if !state.retryHistory.current.KeepRequest {
		t.Fatal("failed capture consumed the original-request protection")
	}
	state.recordQueueResult(false, errors.New("HTTP 429"))
	if len(state.retryHistoryLogFields("failed", true)) == 0 {
		t.Fatal("terminal failure had no scoped log fields")
	}
	as.fail = true
	e.captureRetryHistory(state, as, "next", false)
	state.recordQueueResult(false, errors.New("HTTP 429"))
	if len(state.retryHistoryLogFields("failed", true)) != 0 {
		t.Fatal("an old checkpoint was attributed to a later uncaptured error")
	}
}

func TestRetryHistoryFailureProofRejectsMissingScopeAndUnknownErrors(t *testing.T) {
	failed := RetryHistoryCheckpoint{ThreadID: "thread", StoreDigest: "store", ChainID: "chain", AttemptID: "failed", FailureKind: "rate_limit"}
	success := failed
	success.AttemptID = "success"
	success.Succeeded = true
	if !failed.HasBridgeFailureProof(success) {
		t.Fatal("valid live proof rejected")
	}
	for _, field := range []string{"thread", "store", "chain", "attempt", "kind", "terminal"} {
		t.Run(field, func(t *testing.T) {
			a, b := failed, success
			switch field {
			case "thread":
				a.ThreadID = "other"
			case "store":
				a.StoreDigest = "other"
			case "chain":
				a.ChainID = "other"
			case "attempt":
				a.AttemptID = b.AttemptID
			case "kind":
				a.FailureKind = "unknown"
			case "terminal":
				b.Succeeded = false
			}
			if a.HasBridgeFailureProof(b) {
				t.Fatal("unbound failure became cleanup proof")
			}
		})
	}
	for _, message := range []string{"sk-private-429-key", "task canceled", "context deadline exceeded", "ordinary unknown error"} {
		if retryHistoryFailureKind(errors.New(message)) != "" {
			t.Fatal("unknown error was classified as a proven provider failure")
		}
	}
	if retryHistoryFailureKind(errors.New("HTTP 503 server_error")) != "server_error" {
		t.Fatal("explicit terminal server failure rejected")
	}
}

func TestRetryHistoryDefaultOffDoesNotCaptureOrAllocateTrace(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	state := &interactiveState{agent: &retryMaintenanceAgent{encryptedTestAgent: base}}
	as := &evidenceCheckpointSession{encryptedTestSession: &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: session.GetAgentSessionID()}}
	e.beginRetryHistory(state, &Message{UserID: "user"})
	e.captureRetryHistory(state, as, "task", false)
	if state.retryHistory != nil || as.captured != "" {
		t.Fatal("default-off cleanup performed capture work")
	}
}

func TestRetryHistoryRefusedCleanupIsNotRetriedAfterEverySuccess(t *testing.T) {
	e, p, _, base, session := newEncryptedTestFixture(t)
	_ = e.projectState.SetRetryCleanup(true)
	calls := 0
	a := &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(context.Context, string, RetryHistoryRequest) (RetryHistoryResult, error) {
		calls++
		return RetryHistoryResult{}, errors.New("refused")
	}}
	as, _ := base.StartSession(context.Background(), session.GetAgentSessionID())
	run := &retryHistoryRun{failed: []RetryHistoryCheckpoint{{Offset: 10}}, succeeded: &RetryHistoryCheckpoint{Offset: 20}}
	state := &interactiveState{agent: a, agentSession: as, platform: p, replyCtx: "original-window", ccSessionKey: "test:user", currentUserID: "user", retryHistory: run, queueReceipt: &sessionQueueReceipt{retryFailures: run.failed}}
	e.interactiveStates["test:user"] = state
	gen, _ := session.TryLock()
	defer session.Unlock(gen)
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	if calls != 1 || len(run.failed) != 0 || len(state.queueReceipt.retryFailures) != 0 {
		t.Fatal("completed chain retained unbounded maintenance work")
	}
	run.succeeded = &RetryHistoryCheckpoint{Offset: 30}
	e.completeRetryHistory(state, session, e.sessions, "test:user", gen)
	if calls != 1 {
		t.Fatal("every successful queued turn retried the same refused cleanup")
	}
}
