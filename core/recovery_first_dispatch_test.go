package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type firstRecoveryRuntime struct {
	*encryptedTestSession
	fresh, accepted bool
	reads           int
	readErr         error
}

func (s *firstRecoveryRuntime) IsFreshRecoverySession(id string) bool {
	return s.fresh && id == s.id
}

func (s *firstRecoveryRuntime) SessionHasRecoveryContext(context.Context, string, string) (bool, error) {
	s.reads++
	return s.accepted, s.readErr
}

func TestRecoveryFirstDispatchDoesNotRequireAnExistingRollout(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base, receiptErr: errors.New("expected exactly one native rollout, found 0")}
	session.RecoveryContext = "handed-off work"
	runtime := &firstRecoveryRuntime{encryptedTestSession: &encryptedTestSession{id: session.GetAgentSessionID()}, fresh: true, readErr: a.receiptErr}
	prepared, err := e.recoveryPrompt(a, session, e.sessions, "current request", runtime)
	if err != nil || !RecoveredHistoryContains(prepared, session.RecoveryContext) || runtime.reads != 0 {
		t.Fatal("a proven fresh thread was blocked before its first input", err)
	}
	loaded := NewSessionManager(e.sessions.StorePath()).GetOrCreateActive("test:user")
	key := session.GetAgentSessionID() + ":" + RecoveryContextDigest(session.RecoveryContext)
	if !loaded.RecoveryAttempts[key] || loaded.RecoveryReceipts[key] {
		t.Fatal("dispatch claim was not durable or was mistaken for acceptance")
	}
	if _, err := e.recoveryPrompt(a, session, e.sessions, "duplicate dispatch", runtime); err == nil {
		t.Fatal("a first dispatch was claimed twice")
	}
	runtime.fresh, runtime.accepted, runtime.readErr = false, true, nil
	e.confirmRecoveryDelivery(a, session, e.sessions, runtime)
	for range 500 {
		prepared, err := e.recoveryPrompt(a, session, e.sessions, "retry current work", runtime)
		if err != nil || prepared != "retry current work" || strings.Contains(prepared, "handed-off work") {
			t.Fatal("failed-turn retry repeated a natively accepted snapshot", err)
		}
	}
}

func TestRecoveryFirstDispatchUnknownAfterRestartDoesNotBlindlyRepeat(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base}
	session.RecoveryContext = "snapshot"
	runtime := &firstRecoveryRuntime{encryptedTestSession: &encryptedTestSession{id: session.GetAgentSessionID()}, fresh: true}
	if _, err := e.recoveryPrompt(a, session, e.sessions, "work", runtime); err != nil {
		t.Fatal(err)
	}
	loaded := NewSessionManager(e.sessions.StorePath())
	restored := loaded.GetOrCreateActive("test:user")
	runtime.fresh, runtime.readErr = false, errors.New("native history is unavailable")
	if _, err := e.recoveryPrompt(a, restored, loaded, "retry", runtime); err == nil || !restored.hasRecoveryContext() {
		t.Fatal("unconfirmed input was repeated after restart")
	}
	runtime.accepted, runtime.readErr = true, nil
	prepared, err := e.recoveryPrompt(a, restored, loaded, "retry", runtime)
	if err != nil || prepared != "retry" || restored.hasRecoveryContext() {
		t.Fatal("native confirmation did not recover the same saved thread", err)
	}
}

func TestRecoveryFirstDispatchFailedClaimDoesNotBlockAProvenUnsentRuntime(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base}
	session.RecoveryContext = "snapshot"
	runtime := &firstRecoveryRuntime{encryptedTestSession: &encryptedTestSession{id: session.GetAgentSessionID()}, fresh: true}
	path := e.sessions.storePath
	e.sessions.storePath = path + "/not-a-directory"
	if _, err := e.recoveryPrompt(a, session, e.sessions, "work", runtime); err == nil {
		t.Fatal("a failed durable claim allowed dispatch")
	}
	e.sessions.storePath = path
	if _, err := e.recoveryPrompt(a, session, e.sessions, "work", runtime); err != nil {
		t.Fatal("a claim that failed before input left a permanent lock", err)
	}
}

func TestRecoveryFirstDispatchWithoutNativeIDDoesNotRepeatUnknownInput(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base}
	session.SetAgentSessionID("", a.Name())
	session.RecoveryContext = "unbound snapshot"
	runtime := &firstRecoveryRuntime{encryptedTestSession: &encryptedTestSession{}, fresh: true}
	if _, err := e.recoveryPrompt(a, session, e.sessions, "first request", runtime); err != nil {
		t.Fatal(err)
	}
	loaded := NewSessionManager(e.sessions.StorePath())
	restored := loaded.GetOrCreateActive("test:user")
	runtime.fresh = false
	if _, err := e.recoveryPrompt(a, restored, loaded, "duplicate request", runtime); !errors.Is(err, errRecoveryUnconfirmed) {
		t.Fatal("input with an unconfirmed native identity was repeated", err)
	}
	if runtime.reads != 0 || !restored.hasRecoveryContext() || restored.GetAgentSessionID() != "" {
		t.Fatal("an unknown identity was read, replaced or lost its snapshot")
	}
	runtime.id, runtime.accepted = "confirmed-native-thread", true
	restored.SetAgentSessionID(runtime.id, a.Name())
	prepared, err := e.recoveryPrompt(a, restored, loaded, "remaining work", runtime)
	if err != nil || prepared != "remaining work" || restored.hasRecoveryContext() {
		t.Fatal("confirmed native acceptance did not consume the original snapshot", err)
	}
	key := runtime.id + ":" + RecoveryContextDigest("unbound snapshot")
	saved := NewSessionManager(e.sessions.StorePath()).GetOrCreateActive("test:user")
	if !saved.RecoveryAttempts[key] || !saved.RecoveryReceipts[key] || saved.RecoveryAttempts[":"+RecoveryContextDigest("unbound snapshot")] {
		t.Fatal("the original unbound claim was not bound to its native identity")
	}
}

func TestRecoveryFirstDispatchUnboundFailedSaveDoesNotBlockUnsentInput(t *testing.T) {
	e, _, _, base, session := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base}
	session.SetAgentSessionID("", a.Name())
	session.RecoveryContext = "snapshot"
	path := e.sessions.storePath
	e.sessions.storePath = path + "/not-a-directory"
	if _, err := e.recoveryPrompt(a, session, e.sessions, "work"); err == nil {
		t.Fatal("an unpersisted unbound claim allowed dispatch")
	}
	e.sessions.storePath = path
	if _, err := e.recoveryPrompt(a, session, e.sessions, "work"); err != nil {
		t.Fatal("a failed unbound claim permanently blocked unsent input", err)
	}
}
