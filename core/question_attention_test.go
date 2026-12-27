package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCUJ_QuestionAttention_AsyncForegroundAndBackground(t *testing.T) {
	p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	s := &asyncInputSession{events: make(chan Event, 16)}
	e := NewEngine("test", &controllableAgent{nextSession: s}, []Platform{p}, "", LangEnglish)
	e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true})
	t.Cleanup(func() { _ = e.Stop() })
	key := "test:chat:alice"
	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "alice", UserName: "Alice", Content: "start", ReplyCtx: "original-chat"})
	waitAsyncInput(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.sent) == 1 })
	question := Event{Type: EventUserInputRequest, RequestID: "q1", Questions: testQuestions()}
	s.events <- question
	got := waitForAttention(t, p, 1)
	if len(got) != 1 || got[0].userID != "alice" || got[0].replyCtx != "original-chat" || !strings.Contains(got[0].text, "question") {
		t.Fatalf("async question must mention its sender: %+v", got)
	}
	// Duplicate delivery must neither ring again nor reset a partially answered form.
	s.events <- question
	s.events <- Event{Type: EventResult, Done: true, Content: "work continues later"}
	waitAsyncInput(t, func() bool {
		e.interactiveMu.Lock()
		state := e.interactiveStates[key]
		e.interactiveMu.Unlock()
		if state == nil {
			return false
		}
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.unsolicitedDone != nil
	})
	s.events <- question // Replay across the foreground/background reader boundary.
	question.RequestID = "q2"
	s.events <- question
	s.events <- question
	s.events <- Event{Type: EventResult, Done: true, Content: "background done"}
	waitAsyncInput(t, func() bool {
		for _, msg := range p.getSent() {
			if strings.Contains(msg, "background done") {
				return true
			}
		}
		return false
	})
	got = p.getNotifications()
	if len(got) != 2 || got[1].userID != "alice" || got[1].replyCtx != "original-chat" {
		t.Fatalf("background questions must mention once in the same chat: %+v", got)
	}
}

func TestQuestionAttention_StructuredQuestionsDoNotDependOnToolName(t *testing.T) {
	for _, tool := range []string{"AskUserQuestion", "extension_select", "", "other_agent_question"} {
		t.Run(tool, func(t *testing.T) {
			p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			agent := &cujAgent{nextSessionEvents: []Event{
				{Type: EventPermissionRequest, RequestID: "ask", ToolName: tool, Questions: testQuestions()},
				{Type: EventResult, Done: true},
			}}
			e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
			e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true})
			t.Cleanup(func() { _ = e.Stop() })
			e.ReceiveMessage(p, &Message{SessionKey: "test:alice", UserID: "alice", Content: "start", ReplyCtx: "ctx"})
			got := waitForAttention(t, p, 1)
			resolvePendingPermission(t, e, "test:alice")
			if len(got) != 1 || got[0].text != e.i18n.T(MsgAttentionBlockedQuestion) || got[0].userID != "alice" {
				t.Fatalf("structured question became an authorization prompt: %+v", got)
			}
		})
	}
}

func TestQuestionAttention_ExplicitToolSignalsAndOptOut(t *testing.T) {
	for _, cfg := range []AttentionNotifyCfg{
		{Enabled: true, OnQuestion: true, MentionUser: true},
		{Enabled: true, OnQuestion: true},
		{Enabled: true, MentionUser: true},
		{OnQuestion: true, MentionUser: true},
	} {
		p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		e := newAttentionTestEngine(t, p, cfg, LangEnglish)
		n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: "alice"}, "ctx", time.Now())
		for i, name := range []string{"ask_user", "ask_question", "request_user_input", "AskUserQuestion", "question", "extension_select"} {
			event := Event{Type: EventToolUse, RequestID: fmt.Sprint(i), ToolName: name, ToolInput: "Choose a database"}
			n.notifyQuestionTool(event)
			n.notifyQuestionTool(event)
		}
		n.notifyQuestionTool(Event{ToolName: "notify_user", ToolInputRaw: map[string]any{"BlockedOnUser": true}})
		for _, event := range []Event{
			{ToolName: "notify_user", ToolInputRaw: map[string]any{"BlockedOnUser": false}},
			{ToolName: "Bash", ToolInput: "echo 'question?'"},
			{Type: EventText, Content: "Is this a question?"},
		} {
			n.notifyQuestionTool(event)
		}
		want := 0
		if cfg.Enabled && cfg.OnQuestion {
			want = 7
		}
		got := p.getNotifications()
		if !cfg.MentionUser {
			if len(got) != 0 || len(p.getSent()) != want {
				t.Fatalf("mention opt-out must use ordinary messages: alerts=%d messages=%d want=%d", len(got), len(p.getSent()), want)
			}
			continue
		}
		if len(got) != want {
			t.Fatalf("config %+v: got %d alerts, want %d", cfg, len(got), want)
		}
		for _, call := range got {
			if (call.userID == "alice") != cfg.MentionUser {
				t.Fatalf("mention opt-out ignored: %+v", call)
			}
		}
	}
}

func TestCUJ_QuestionAttention_ExplicitToolEvents(t *testing.T) {
	for _, event := range []Event{
		{Type: EventToolUse, ToolName: "ask_user", ToolInput: "Which database?"},
		{Type: EventToolUse, ToolName: "notify_user", ToolInputRaw: map[string]any{"BlockedOnUser": true}},
	} {
		p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
		a := &cujAgent{nextSessionEvents: []Event{event, event, {Type: EventResult, Done: true, Content: "Please choose."}}}
		e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
		e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true})
		t.Cleanup(func() { _ = e.Stop() })
		e.ReceiveMessage(p, &Message{SessionKey: "test:alice", UserID: "alice", Content: "start", ReplyCtx: "ctx"})
		waitAttentionSessionIdle(t, e, "test:alice")
		if got := p.getNotifications(); len(got) != 1 || got[0].userID != "alice" {
			t.Fatalf("question tool did not mention exactly once: %+v", got)
		}
	}
}

func TestQuestionAttention_AsyncDuplicatePreservesPartialAnswers(t *testing.T) {
	p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	e := newAttentionTestEngine(t, p, AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true}, LangEnglish)
	state := &interactiveState{platform: p, currentUserID: "alice"}
	n := e.newAttentionTurn(state, "ctx", time.Now())
	event := Event{RequestID: "one", Questions: append(testQuestions(), UserQuestion{Question: "Deployment?"})}
	e.showAsyncUserInput(state, p, "ctx", event, n)
	state.pendingUserInput.current = 1
	state.pendingUserInput.answers[0] = "SQLite"
	e.showAsyncUserInput(state, p, "ctx", event, n)
	if state.pendingUserInput.current != 1 || state.pendingUserInput.answers[0] != "SQLite" || len(p.getNotifications()) != 1 {
		t.Fatal("duplicate request reset the form or mentioned the user twice")
	}
	state.pendingUserInput = nil
	e.showAsyncUserInput(state, p, "ctx", event, e.newAttentionTurn(state, "ctx", time.Now()))
	if state.pendingUserInput != nil || len(p.getNotifications()) != 1 {
		t.Fatal("answered request was resurrected by a replay")
	}
	newer := event
	newer.RequestID = "two"
	e.showAsyncUserInput(state, p, "ctx", newer, e.newAttentionTurn(state, "ctx", time.Now()))
	e.showAsyncUserInput(state, p, "ctx", event, e.newAttentionTurn(state, "ctx", time.Now()))
	if state.pendingUserInput.id != "dHdv" || len(p.getNotifications()) != 2 {
		t.Fatal("an older request displaced the current question")
	}
}

func TestCUJ_QuestionAttention_BackgroundNativeQuestionCanBeAnswered(t *testing.T) {
	p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true})
	t.Cleanup(func() { _ = e.Stop() })
	s := &permRecordingSession{controllableAgentSession: controllableAgentSession{
		sessionID: "original-thread", alive: true, events: make(chan Event, 8), closed: make(chan struct{}),
	}}
	key := "test:alice"
	state := &interactiveState{agentSession: s, platform: p, replyCtx: "ctx", currentUserID: "alice", approveAll: true}
	e.interactiveStates[key] = state
	e.startUnsolicitedReader(state, e.sessions.GetOrCreateActive(key), e.sessions, key, "")
	s.events <- Event{Type: EventPermissionRequest, RequestID: "ask-background", Questions: testQuestions()}
	if got := waitForAttention(t, p, 1); len(got) != 1 || got[0].userID != "alice" || got[0].text != e.i18n.T(MsgAttentionBlockedQuestion) {
		t.Fatalf("background question did not alert: %+v", got)
	}
	s.mu.Lock()
	calls := s.permCalls
	s.mu.Unlock()
	if calls != 0 {
		t.Fatal("approve-all answered a question without consulting the user")
	}
	e.ReceiveMessage(p, &Message{SessionKey: key, UserID: "alice", ReplyCtx: "ctx", Content: "2"})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.permCalls != 1 || s.lastPermResult.Behavior != "allow" || s.lastPermResult.UpdatedInput == nil {
		t.Fatalf("background answer lost native response: %+v", s.lastPermResult)
	}
}
