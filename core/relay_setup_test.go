package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func setupTestOwner(f *liveFixture) relaypeer.Owner {
	return relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
}

func setupTestOperation(t *testing.T, f *liveFixture) relaySetupOperation {
	t.Helper()
	state, err := f.rm.managementSnapshot()
	if err != nil || len(state.Setups) != 1 {
		t.Fatalf("expected one instruction request: %d, %v", len(state.Setups), err)
	}
	for _, op := range state.Setups {
		return op
	}
	t.Fatal("missing request")
	return relaySetupOperation{}
}

func TestRelaySetupCommandResumesOnceAndRequiresRealAcknowledgement(t *testing.T) {
	f := newLiveFixture(t)
	owner := setupTestOwner(f)
	session := f.b.sessions.GetOrCreateActive(owner.Session)
	session.SetAgentSessionID("stub-session", f.agent.Name())
	f.command(f.b, f.pb, "b-chat", "/relay setup")
	op := setupTestOperation(t, f)
	if op.State != "queued" || !strings.Contains(strings.Join(f.pb.getSent(), "\n"), "Waiting for this conversation") {
		t.Fatal("command did not expose queue status", op.State)
	}
	f.command(f.b, f.pb, "b-chat", "/relay manage setup-inject "+op.ID)
	f.rm.pollRelaySetups()
	prompt := liveAwaitPrompt(t, f.as)
	op = setupTestOperation(t, f)
	if op.State != "submitted" || f.agent.resume != "stub-session" || !strings.Contains(prompt, "--output -") {
		t.Fatal("wrong conversation or guide", op.State, f.agent.resume)
	}
	f.as.events <- Event{Type: EventResult, Content: op.Expected, Done: true}
	liveWait(t, func() bool { return setupTestOperation(t, f).State == "confirmed" && !session.Busy() })
	f.command(f.b, f.pb, "b-chat", "/relay manage setup-inject "+op.ID)
	f.command(f.b, f.pb, "b-chat", "/relay manage setup-status "+op.ID)
	f.rm.pollRelaySetups()
	if f.agent.starts.Load() != 1 || len(f.as.prompts) != 0 || f.b.sessions.ActiveSessionID(owner.Session) != session.ID {
		t.Fatal("duplicate or fresh conversation")
	}
	if !strings.Contains(strings.Join(f.pb.getSent(), "\n"), "Agent confirmed") {
		t.Fatal("confirmation not visible")
	}
}

func TestRelaySetupBusyQueueRejectsSessionSwitchAndRevokedAdministrator(t *testing.T) {
	for _, change := range []string{"session", "authority", "bindings"} {
		t.Run(change, func(t *testing.T) {
			f := newLiveFixture(t)
			owner := setupTestOwner(f)
			session := f.b.sessions.GetOrCreateActive(owner.Session)
			session.SetAgentSessionID("stub-session", f.agent.Name())
			gen, ok := session.TryLock()
			if !ok {
				t.Fatal("lock")
			}
			f.command(f.b, f.pb, "b-chat", "/relay setup")
			f.rm.pollRelaySetups()
			if setupTestOperation(t, f).State != "queued" || f.agent.starts.Load() != 0 {
				t.Fatal("busy session interrupted")
			}
			session.Unlock(gen)
			switch change {
			case "session":
				f.b.sessions.NewSession(owner.Session, "other")
			case "authority":
				f.b.SetAdminFrom("different-admin")
			case "bindings":
				if err := f.rm.updateLive(func(s *relayLiveState) error {
					s.Links[relaySourceKey("b", owner.Session)] = map[string]relayLiveLink{"a": {Source: relayInbox{Platform: "test", SessionKey: owner.Session, UserID: "admin"}}}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			f.rm.pollRelaySetups()
			if setupTestOperation(t, f).State != "failed" || f.agent.starts.Load() != 0 {
				t.Fatal("changed queue was delivered")
			}
		})
	}
}

func TestRelaySetupMissingConversationDoesNotStartFresh(t *testing.T) {
	f := newLiveFixture(t)
	f.command(f.b, f.pb, "b-chat", "/relay setup")
	state, err := f.rm.managementSnapshot()
	if err != nil || len(state.Setups) != 0 || f.agent.starts.Load() != 0 {
		t.Fatal("fresh session was created", err)
	}
	if !strings.Contains(strings.Join(f.pb.getSent(), "\n"), "saved agent conversation") {
		t.Fatal("missing-session explanation absent")
	}
}

func TestRelaySetupRestartNeverReplaysUncertainSubmission(t *testing.T) {
	f := newLiveFixture(t)
	owner := setupTestOwner(f)
	f.b.sessions.GetOrCreateActive(owner.Session).SetAgentSessionID("stub-session", f.agent.Name())
	f.command(f.b, f.pb, "b-chat", "/relay setup")
	op := setupTestOperation(t, f)
	if err := f.rm.updateManagement(func(s *relayManagementState) error {
		op.State, op.Run, op.Updated = "submitted", "previous-process", time.Now()
		s.Setups[op.ID] = op
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.rm.pollRelaySetups()
	op = setupTestOperation(t, f)
	if op.State != "unknown" || op.Problem != "restart" || f.agent.starts.Load() != 0 {
		t.Fatal("uncertain submission replayed", op.State)
	}
}

func TestRelaySetupSyntheticOrDifferentReplyDoesNotProveAgentRead(t *testing.T) {
	for _, synthetic := range []bool{false, true} {
		t.Run(map[bool]string{false: "wrong-reply", true: "synthetic"}[synthetic], func(t *testing.T) {
			f := newLiveFixture(t)
			owner := setupTestOwner(f)
			session := f.b.sessions.GetOrCreateActive(owner.Session)
			session.SetAgentSessionID("stub-session", f.agent.Name())
			f.command(f.b, f.pb, "b-chat", "/relay setup")
			f.rm.pollRelaySetups()
			liveAwaitPrompt(t, f.as)
			op := setupTestOperation(t, f)
			response := "Message sent successfully."
			if synthetic {
				response = op.Expected
			}
			f.as.events <- Event{Type: EventResult, Content: response, Done: true, Synthetic: synthetic}
			liveWait(t, func() bool { return !session.Busy() })
			if setupTestOperation(t, f).State == "confirmed" {
				t.Fatal("delivery acknowledgement became model-read evidence")
			}
		})
	}
}

func TestRelaySetupCancelledQueueCannotBeReactivatedByOldButton(t *testing.T) {
	f := newLiveFixture(t)
	owner := setupTestOwner(f)
	f.b.sessions.GetOrCreateActive(owner.Session).SetAgentSessionID("stub-session", f.agent.Name())
	f.command(f.b, f.pb, "b-chat", "/relay setup")
	op := setupTestOperation(t, f)
	f.command(f.b, f.pb, "b-chat", "/relay manage setup-cancel "+op.ID)
	f.command(f.b, f.pb, "b-chat", "/relay manage setup-inject "+op.ID)
	f.rm.pollRelaySetups()
	if setupTestOperation(t, f).State != "cancelled" || f.agent.starts.Load() != 0 {
		t.Fatal("old button replayed cancelled instruction")
	}
	for range 2 {
		f.command(f.b, f.pb, "b-chat", "/relay manage setup-new "+op.ID)
	}
	state, err := f.rm.managementSnapshot()
	if err != nil || len(state.Setups) != 2 {
		t.Fatal("duplicate new-request callback", len(state.Setups), err)
	}
	next := state.Setups[state.Setups[op.ID].Next]
	if next.State != "draft" || f.agent.starts.Load() != 0 {
		t.Fatal("new instruction submitted without explicit injection")
	}
}
