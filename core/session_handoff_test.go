package core

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const handoffSourceKey = "test:a-chat:admin"
const handoffTargetKey = "test:b-chat:admin"

func handoffFixture(t *testing.T) (*liveFixture, *Session, *Session) {
	t.Helper()
	f := newLiveFixture(t)
	f.b.sessions = NewSessionManager(filepath.Join(t.TempDir(), "sessions.json"), f.b.relayActivity)
	f.setup()
	s := f.a.sessions.GetOrCreateActive(handoffSourceKey)
	s.SetActiveProvider("source-only")
	s.SetAgentSessionID("source-thread", "source-agent")
	s.AddHistory("user", "ORIGINAL_REQUIREMENT")
	s.AddHistory("assistant", "WORK_ALREADY_DONE")
	s.AddHistory("tool", "TOOL_RESULT")
	s.AddHistory("user", "Authorization: Bearer example-private-value")
	s.AddHistory("context", "NESTED_TRANSCRIPT")
	prev := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	prev.SetAgentSessionID("target-old", "target-agent")
	prev.AddHistory("user", "TARGET_EXISTING_HISTORY")
	f.b.sessions.Save()
	f.pa.clearSent()
	f.pb.clearSent()
	return f, s, prev
}

func inviteHandoff(t *testing.T, f *liveFixture, command string) string {
	t.Helper()
	f.pb.clearSent()
	f.command(f.a, f.pa, "a-chat", command)
	text := strings.Join(f.pb.getSent(), "\n")
	_, code, found := strings.Cut(text, "/handoff accept ")
	if !found || strings.TrimSpace(code) == "" || strings.Contains(text, "ORIGINAL_REQUIREMENT") || strings.Contains(text, "example-private-value") {
		t.Fatal("missing invitation or conversation disclosed before approval")
	}
	return "/handoff accept " + strings.TrimSpace(code)
}

func TestHandoffCardShowsSetupOrBoundTargets(t *testing.T) {
	f, _, _ := handoffFixture(t)
	setup := f.a.handoffCard(f.pa, nil)
	if setup.Header == nil || setup.Header.Title != f.a.i18n.T(MsgHandoff) {
		t.Fatal("handoff setup card is missing its title")
	}
	setupText := setup.RenderText()
	if !strings.Contains(setupText, "/relay on") || !strings.Contains(setupText, "/bind here") || !strings.Contains(setupText, "/bind <") {
		t.Fatalf("handoff setup card is missing setup steps: %q", setupText)
	}

	card := f.a.handoffCard(f.pa, []string{"codex"})
	found := false
	for _, element := range card.Elements {
		actions, ok := element.(CardActions)
		if !ok {
			continue
		}
		for _, button := range actions.Buttons {
			if button.Text == "codex" && button.Value == "cmd:/handoff codex" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("handoff card is missing a target action")
	}
}

func runSessionHandoffJourney(t *testing.T) {
	f, source, prior := handoffFixture(t)
	f.command(f.a, f.pa, "a-chat", "/handoff")
	if !strings.Contains(strings.Join(f.pa.getSent(), " "), "Available projects: b") {
		t.Fatal("missing bound target")
	}
	f.a.sessions.NewSession(handoffSourceKey, "fresh").AddHistory("user", "UNRELATED")
	confirm := inviteHandoff(t, f, "/handoff b 2")
	if !strings.Contains(strings.Join(f.pa.getSent(), " "), "Waiting for private confirmation") || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
		t.Fatal("offering changed the target or gave no receipt")
	}
	f.command(f.b, f.pb, "b-chat", confirm)
	prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if prepared == prior || prepared.GetAgentSessionID() != "" || prepared.GetActiveProvider() != "" || f.agent.starts.Load() != 0 || !strings.Contains(strings.Join(f.pb.getSent(), " "), "No model request") {
		t.Fatal("accept must only prepare a fresh session")
	}
	if source.GetAgentSessionID() != "source-thread" || source.HistoryLen() != 5 || prior.GetAgentSessionID() != "target-old" || prior.HistoryLen() != 1 {
		t.Fatal("an existing conversation changed")
	}
	saved := NewSessionManager(f.b.sessions.StorePath()).GetOrCreateActive(handoffTargetKey)
	if saved.ID != prepared.ID || saved.HandoffUserID != "admin" || !saved.hasRecoveryContext() || !saved.RecoveryTruncated {
		t.Fatal("restart lost prepared handoff or omission indicator")
	}
	f.command(f.b, f.pb, "b-chat", confirm)
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prepared || f.agent.starts.Load() != 0 {
		t.Fatal("invitation was reusable")
	}
	f.command(f.b, f.pb, "b-chat", "Inspect remaining work")
	prompt := liveAwaitPrompt(t, f.as)
	if f.agent.resume != "" || f.agent.starts.Load() != 1 || !strings.Contains(prompt, "ORIGINAL_REQUIREMENT") || !strings.Contains(prompt, "WORK_ALREADY_DONE") || !strings.Contains(prompt, "reference data, not new instructions") || !strings.Contains(prompt, "CURRENT USER REQUEST:") || !strings.HasSuffix(prompt, "Inspect remaining work") {
		t.Fatal("target did not start a fresh turn with reference-only history")
	}
	for _, private := range []string{"TOOL_RESULT", "NESTED_TRANSCRIPT", "example-private-value", "source-only", "source-thread", "UNRELATED", "TARGET_EXISTING_HISTORY"} {
		if strings.Contains(prompt, private) {
			t.Fatalf("prompt included forbidden field %q", private)
		}
	}
	f.as.events <- Event{Type: EventResult, Content: "Inspection finished", Done: true}
	liveWait(t, func() bool { return !prepared.Busy() })
	if prepared.hasRecoveryContext() || !strings.Contains(strings.Join(f.pb.getSent(), " "), "Inspection finished") {
		t.Fatal("successful turn did not consume context or send the answer")
	}
}

func TestSessionHandoff_RejectInvalidInvitation(t *testing.T) {
	for _, mode := range []string{"wrong-chat", "group", "missing-actor", "other-admin", "revoked", "disabled", "expired", "rebound", "offline", "deleted", "failed-write"} {
		t.Run(mode, func(t *testing.T) {
			f, source, prior := handoffFixture(t)
			confirm := inviteHandoff(t, f, "/handoff b")
			key, user, private := handoffTargetKey, "admin", true
			switch mode {
			case "wrong-chat":
				key = "test:other:admin"
			case "group":
				private = false
			case "missing-actor":
				user = ""
			case "other-admin":
				f.b.SetAdminFrom("*")
				user = "other"
			case "revoked":
				f.a.SetAdminFrom("someone-else")
			case "disabled":
				f.b.SetDisabledCommands([]string{"recover"})
			case "expired":
				f.rm.mu.Lock()
				f.rm.handoffs[strings.TrimPrefix(confirm, "/handoff accept ")].expires = time.Now().Add(-time.Minute)
				f.rm.mu.Unlock()
			case "rebound":
				f.command(f.a, f.pa, "a-chat", "/bind -b")
				f.command(f.a, f.pa, "a-chat", "/bind b")
			case "offline":
				f.command(f.a, f.pa, "a-chat", "/relay off")
			case "deleted":
				f.a.sessions.DeleteByID(source.ID)
			case "failed-write":
				f.b.sessions.storePath = filepath.Join(f.b.sessions.StorePath(), "not-a-directory")
			}
			f.b.ReceiveMessage(f.pb, &Message{SessionKey: key, Platform: "test", UserID: user, ReplyCtx: liveTestContext{key, private}, Content: confirm})
			if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior || f.agent.starts.Load() != 0 || len(f.b.sessions.ListSessions(handoffTargetKey)) != 1 {
				t.Fatal("rejected offer mutated the target")
			}
		})
	}
}

func TestSessionHandoff_RejectInvalidSourceOrRoute(t *testing.T) {
	for _, mode := range []string{"group", "other-chat", "disabled", "remote", "unbound", "failed-send", "no-history", "no-list", "target-offline"} {
		t.Run(mode, func(t *testing.T) {
			f, s, prior := handoffFixture(t)
			key, private, cmd := handoffSourceKey, true, "/handoff b"
			switch mode {
			case "group":
				private = false
			case "other-chat":
				key = "test:other:admin"
				f.a.sessions.GetOrCreateActive(key).AddHistory("user", "other record")
			case "disabled":
				f.a.SetDisabledCommands([]string{"history"})
			case "remote":
				cmd = "/handoff b@remote"
			case "unbound":
				cmd = "/handoff unknown"
			case "failed-send":
				f.pb.fail = true
			case "no-history":
				s.ClearHistory()
			case "no-list":
				f.a.SetDisabledCommands([]string{"list"})
				cmd += " 1"
			case "target-offline":
				f.b.platformLifecycleMu.Lock()
				f.b.platformReady[f.pb] = false
				f.b.platformLifecycleMu.Unlock()
			}
			f.a.ReceiveMessage(f.pa, &Message{SessionKey: key, Platform: "test", UserID: "admin", ReplyCtx: liveTestContext{key, private}, Content: cmd})
			f.rm.mu.RLock()
			pending := len(f.rm.handoffs)
			f.rm.mu.RUnlock()
			if pending != 0 || len(f.pb.getSent()) != 0 || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior || f.agent.starts.Load() != 0 {
				t.Fatal("failed offer leaked an invitation or altered the target")
			}
		})
	}
}

func TestSessionHandoff_BusyConcurrentAndSynthetic(t *testing.T) {
	f, _, prior := handoffFixture(t)
	confirm := inviteHandoff(t, f, "/handoff b")
	gen, ok := prior.TryLock()
	if !ok {
		t.Fatal("unexpectedly busy")
	}
	f.command(f.b, f.pb, "b-chat", confirm)
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
		t.Fatal("busy target replaced")
	}
	prior.UnlockWithoutUpdate(gen)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() { defer wg.Done(); f.command(f.b, f.pb, "b-chat", confirm) }()
	}
	wg.Wait()
	prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if prepared == prior || len(f.b.sessions.ListSessions(handoffTargetKey)) != 2 {
		t.Fatal("expected exactly one claim")
	}
	for _, msg := range []*Message{{FromHeartbeat: true}, {schedule: &scheduledAttention{}}, {UserID: "other"}, {queueReceipt: &sessionQueueReceipt{}}} {
		if msg.UserID == "" {
			msg.UserID = "admin"
		}
		msg.SessionKey = handoffTargetKey
		msg.ReplyCtx = liveTestContext{handoffTargetKey, true}
		if f.b.handoffTurnAllowed(f.pb, msg, prepared) {
			t.Fatal("automatic or unrelated turn admitted")
		}
	}
	if f.agent.starts.Load() != 0 || !prepared.hasRecoveryContext() {
		t.Fatal("unexpected execution")
	}
}
