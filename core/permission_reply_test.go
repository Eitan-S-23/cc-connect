package core

import "testing"

func TestExplicitPermissionDecisionRejectsIncidentalAndNegatedConsent(t *testing.T) {
	for _, content := range []string{
		"Do not allow this operation", "don't approve all", "no allow", "allow no",
		`Submit '{"Decision":"allow"}' for the child's exact request, not this tool.`,
		"Please continue the test; allow all is an option, not my selection.",
		"The user said yes in another session", "allow\nnew unrelated instruction",
		"@bot explain allow all please", "allow all things", "'allow'", "approve? no",
	} {
		if got := explicitPermissionDecision(content); got != "" {
			t.Errorf("incidental or ambiguous text granted %q: %q", got, content)
		}
	}
	for content, want := range map[string]string{
		"allow": "allow", "@bot allow!": "allow", "please allow all": "allow-all",
		"allow all @bot": "allow-all", "@bot deny": "deny", "approve all please": "allow-all",
		"YES": "allow", "no": "deny", "  allowall  ": "allow-all",
	} {
		if got := explicitPermissionDecision(content); got != want {
			t.Errorf("explicit decision %q = %q, want %q", content, got, want)
		}
	}
}

func TestHandlePendingPermission_OrdinaryAssignmentDoesNotGrantConsent(t *testing.T) {
	e := newTestEngine()
	t.Cleanup(e.cancel)
	p := &stubPlatformEngine{n: "test"}
	rec := &recordingAgentSession{}
	key := "test:main:admin"
	pending := &pendingPermission{RequestID: "restored-followup", ToolName: "Bash",
		ToolInput: map[string]any{"command": "cc-connect relay query old-task"}, Resolved: make(chan struct{})}
	st := &interactiveState{agentSession: rec, pending: pending, platform: p, replyCtx: "ctx"}
	e.interactiveStates[key] = st
	text := `Continue the root/default acceptance. Use '{"Decision":"allow"}' only for the exact child request. Do not select allow all.`
	msg := &Message{SessionKey: key, UserID: "admin", Content: text, ReplyCtx: "ctx"}
	if e.handlePendingPermission(p, msg, text, key) || rec.calls != 0 || st.approveAll || st.pending != pending {
		t.Fatal("ordinary assignment was consumed as native permission or inherited consent")
	}
	select {
	case <-pending.Resolved:
		t.Fatal("ordinary assignment resolved a pending permission")
	default:
	}
	if !e.handlePendingPermission(p, msg, "allow", key) || rec.calls != 1 || rec.lastResult.Behavior != "allow" {
		t.Fatal("explicit single approval stopped working")
	}
}

func TestCUJ_Relay6_AssignmentQueuesWhileNativePermissionPending(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	key := f.request().SessionKey
	source := f.a.sessions.GetOrCreateActive(key)
	gen, ok := source.TryLock()
	if !ok {
		t.Fatal("cannot lock restored main turn")
	}
	t.Cleanup(func() { source.UnlockWithoutUpdate(gen) })
	main := f.a.agent.(*liveTestAgent).session
	main.permissions = make(chan PermissionResult, 4)
	pending := &pendingPermission{RequestID: "old-followup", ToolName: "Bash", Resolved: make(chan struct{})}
	st := &interactiveState{agentSession: main, agent: f.a.agent, busySession: source,
		pending: pending, platform: f.pa, replyCtx: liveTestContext{key, true}}
	f.a.interactiveStates[key] = st
	ordinary := `Continue the child acceptance; the tool reply may contain "allow" but this message is not approval.`
	f.command(f.a, f.pa, "a-chat", ordinary)
	st.mu.Lock()
	queued := len(st.pendingMessages)
	stillPending := st.pending == pending
	st.mu.Unlock()
	if queued != 1 || !stillPending || len(main.permissions) != 0 {
		t.Fatal("ordinary assignment was not preserved behind pending permission")
	}
	f.command(f.a, f.pa, "a-chat", "allow")
	awaitDecision(t, main, "allow")
	f.command(f.a, f.pa, "a-chat", "/status")
	if len(f.pa.getSent()) == 0 {
		t.Fatal("user did not receive queue or status feedback")
	}
}
