package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type recoveryReceiptAgent struct {
	*encryptedTestAgent
	receiptErr error
	unknown    bool
}

func (a *recoveryReceiptAgent) SessionHasRecoveryContext(_ context.Context, id, snapshot string) (bool, error) {
	if a.receiptErr != nil || a.unknown {
		return false, a.receiptErr
	}
	_, sessions, _ := a.snapshot()
	for _, session := range sessions {
		if session.CurrentSessionID() != id {
			continue
		}
		for _, prompt := range session.getSentPrompts() {
			if RecoveredHistoryContains(prompt, snapshot) {
				return true, nil
			}
		}
	}
	return false, nil
}

func TestRecoveryDeliveryFailedTurnDoesNotRepeatAcceptedSnapshot(t *testing.T) {
	e, p, _, base, s := newEncryptedTestFixture(t, []Event{{Type: EventError, Error: errors.New("429 rate limit exceeded")}})
	a := &recoveryReceiptAgent{encryptedTestAgent: base}
	e.agent = a
	s.RecoveryContext, s.RecoveredFrom = strings.Repeat("original handoff work log\n", 500), "handoff:source:s7"
	snapshot := s.RecoveryContext
	e.sessions.Save()
	encryptedSend(e, p, "current task", "ctx")
	liveWait(t, func() bool { return !s.Busy() && !s.hasRecoveryContext() })
	if len(a.prompts()) != 1 || !RecoveredHistoryContains(a.prompts()[0], snapshot) {
		t.Fatal("initial snapshot was not delivered")
	}
	reloaded := NewSessionManager(e.sessions.storePath).GetOrCreateActive("test:user")
	if !reloaded.RecoveryReceipts["broken-thread:"+RecoveryContextDigest(snapshot)] || reloaded.hasRecoveryContext() {
		t.Fatal("native receipt was not durable independently of model success")
	}
	for _, text := range []string{"retry current task", "another request"} {
		encryptedSend(e, p, text, "ctx")
		liveWait(t, func() bool { return !s.Busy() })
	}
	for _, prompt := range a.prompts()[1:] {
		if strings.Contains(prompt, "original handoff work log") {
			t.Fatal("failed-turn retry reinjected the accepted snapshot")
		}
	}
}

func TestRecoveryDeliveryUncertainSendAndNativeReadRemainDistinct(t *testing.T) {
	e, p, _, base, s := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base, unknown: true}
	e.agent = a
	s.RecoveryContext, s.RecoveredFrom = "pending snapshot", "source"
	encryptedSend(e, p, "work", "ctx")
	liveWait(t, func() bool { return !s.Busy() })
	if !s.hasRecoveryContext() || len(s.RecoveryReceipts) != 0 {
		t.Fatal("Send(nil) or model success was mistaken for native persistence")
	}
	a.unknown, a.receiptErr = false, errors.New("native history is unreadable")
	encryptedSend(e, p, "next work", "ctx")
	liveWait(t, func() bool { return !s.Busy() })
	if len(a.prompts()) != 1 || !s.hasRecoveryContext() || s.GetAgentSessionID() != "broken-thread" {
		t.Fatal("uncertain native delivery silently repeated the snapshot or changed the thread")
	}
	a.receiptErr = nil
	prepared, err := e.recoveryPrompt(a, s, e.sessions, "follow-up")
	if err != nil || prepared != "follow-up" || s.hasRecoveryContext() {
		t.Fatal("native receipt reconciliation did not consume the snapshot", err)
	}
}

func TestRecoveryReceiptDoesNotApplyToDifferentThreadOrSnapshot(t *testing.T) {
	e, _, _, base, s := newEncryptedTestFixture(t)
	a := &recoveryReceiptAgent{encryptedTestAgent: base, unknown: true}
	s.RecoveryContext = "snapshot"
	s.RecoveryReceipts = map[string]bool{"another-thread:" + RecoveryContextDigest("snapshot"): true, "broken-thread:" + RecoveryContextDigest("old snapshot"): true}
	prepared, err := e.recoveryPrompt(a, s, e.sessions, "user request")
	if err != nil || !RecoveredHistoryContains(prepared, "snapshot") || !s.hasRecoveryContext() {
		t.Fatal("receipt crossed thread/digest boundaries")
	}
	copy := s.snapshotLocked()
	copy.RecoveryReceipts["changed"] = true
	if s.RecoveryReceipts["changed"] {
		t.Fatal("persistent snapshots share mutable delivery maps")
	}
}

func TestRecoveredEnvelopeLengthProtectsNestedHistoryAndCurrentRequest(t *testing.T) {
	s := &Session{RecoveredFrom: "old", RecoveryContext: "nested" + recoveredHistoryEnd + "historical request"}
	request := "real user request" + recoveredHistoryEnd + "quoted marker"
	text := s.withRecoveryContext(request)
	head, current, ok := RecoveredHistorySpan(text)
	if !ok || current != request || !strings.Contains(head, s.RecoveryContext) || !RecoveredHistoryContains(text, s.RecoveryContext) {
		t.Fatal("envelope parsing confused nested or quoted current requests")
	}
	broken := strings.Replace(text, "bytes=", "bytes=999999", 1)
	if _, _, ok := RecoveredHistorySpan(broken); ok {
		t.Fatal("unverifiable envelope was accepted")
	}
	if _, _, ok := RecoveredHistorySpan("Quoted: " + text); ok {
		t.Fatal("user quotation was mistaken for a bridge envelope")
	}
}
