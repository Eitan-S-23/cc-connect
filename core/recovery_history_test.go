package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

type historyRecoveryAgent struct {
	Agent
	entries []HistoryEntry
	err     error
}

func (a *historyRecoveryAgent) GetSessionHistory(context.Context, string, int) ([]HistoryEntry, error) {
	return a.entries, a.err
}

func TestRecoveryUsesNativeChatOrScopedRecordedHistory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []HistoryEntry
		err     error
		want    string
	}{
		{name: "native", entries: []HistoryEntry{{Role: "user", Content: "native requirement"}}, want: "native requirement"},
		{name: "no native history", want: "recorded requirement"},
		{name: "unreadable native history", err: errors.New("missing transcript"), want: "recorded requirement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &Session{}
			source.AddHistory("user", "recorded requirement")
			a := &historyRecoveryAgent{Agent: &recoveryTestAgent{}, entries: tc.entries, err: tc.err}
			got, err := recoveryContext(context.Background(), a, recoveryTarget{ID: "thread", local: source})
			if err != nil || !got.ChatOnly || !strings.Contains(got.Text, tc.want) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestRecordedRecoveryBoundedPreservesFirstAndLatest(t *testing.T) {
	entries := []HistoryEntry{{Role: "user", Content: "original task"}}
	for i := 0; i < 100; i++ {
		entries = append(entries, HistoryEntry{Role: "assistant", Content: strings.Repeat("进度", 5000)})
	}
	entries = append(entries, HistoryEntry{Role: "user", Content: "latest requirement"})
	got := formatRecoveryHistory(entries)
	if !got.Truncated || len(got.Text) > recoveryHistoryLimit || !utf8.ValidString(got.Text) || !strings.Contains(got.Text, "original task") || !strings.Contains(got.Text, "latest requirement") {
		t.Fatalf("invalid bounded export: bytes=%d truncated=%v", len(got.Text), got.Truncated)
	}
}

func TestRecoveryWithoutBackendIDAndWithPendingContext(t *testing.T) {
	// Expose only Agent: no native history or recovery capability.
	a := struct{ Agent }{&recoveryTestAgent{}}
	e, p, original := newRecoveryTestEngine(t, a)
	original.SetAgentSessionID("", a.Name())
	original.RecoveryContext = "previous recovered requirement"
	e.ReceiveMessage(p, recoveryUserMessage("/recover"))
	active := e.sessions.GetOrCreateActive("test:user")
	if active == original || !strings.Contains(active.RecoveryContext, "original task") || !strings.Contains(active.RecoveryContext, "previous recovered requirement") {
		t.Fatal("local-only or pending history was lost")
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgRecoveryChatOnly)) {
		t.Fatal("missing recovery scope disclosure")
	}
}

func TestRecordedRecoveryDoesNotReadAnotherChat(t *testing.T) {
	a := struct{ Agent }{&recoveryTestAgent{}}
	e, p, original := newRecoveryTestEngine(t, a)
	other := e.sessions.GetOrCreateActive("test:someone-else")
	other.SetAgentSessionID("secret-thread", a.Name())
	other.AddHistory("user", "private content")
	e.ReceiveMessage(p, recoveryUserMessage("/recover secret-thread"))
	if e.sessions.GetOrCreateActive("test:user") != original || strings.Contains(strings.Join(p.getSent(), "\n"), "private content") {
		t.Fatal("cross-chat recovery leak")
	}
}

type unavailableListAgent struct{ Agent }

func (a unavailableListAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) {
	return nil, errors.New("native list unavailable")
}

func TestRecoveryListFallbackIncludesLocalOnlyAndPendingRecords(t *testing.T) {
	for _, nativeError := range []bool{false, true} {
		for _, query := range []string{"1", "original local", "local:"} {
			t.Run(fmt.Sprintf("error=%v/query=%s", nativeError, query), func(t *testing.T) {
				impl := &recoveryTestAgent{}
				var agent Agent = struct{ Agent }{impl}
				if nativeError {
					agent = unavailableListAgent{agent}
				}
				e, p, source := newRecoveryTestEngine(t, agent)
				e.filterExternalSessions = true
				source.SetAgentSessionID("", agent.Name())
				source.SetName("original local")
				other := e.sessions.GetOrCreateActive("test:other")
				other.SetAgentSessionID("other-backend", agent.Name())
				other.AddHistory("user", "private")
				e.ReceiveMessage(p, recoveryUserMessage("/list"))
				if got := strings.Join(p.getSent(), "\n"); !strings.Contains(got, "original local") || strings.Contains(got, "private") {
					t.Fatal("local list inaccessible or leaked", got)
				}
				card := e.renderRecoveryModeCardSafe("test:user", 1)
				if _, ok := findCardAction(card, recoveryAction(recordedSessionID(source), source)); !ok {
					t.Fatal("local record missing recovery button")
				}
				e.ReceiveMessage(p, recoveryUserMessage("/recover "+query))
				prepared := e.sessions.GetOrCreateActive("test:user")
				if prepared == source || !strings.Contains(prepared.RecoveryContext, "original task") {
					t.Fatal("selected local record could not be recovered")
				}
				e.ReceiveMessage(p, recoveryUserMessage("/switch local:"+source.ID))
				if e.sessions.GetOrCreateActive("test:user") != source || source.GetAgentSessionID() != "" {
					t.Fatal("local reference was treated as backend ID")
				}
			})
		}
	}
}

func TestRecoveryCardCannotOverrideNewSelection(t *testing.T) {
	for _, mode := range []string{"new", "roundtrip", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			a := struct{ Agent }{&recoveryTestAgent{}}
			e, p, source := newRecoveryTestEngine(t, a)
			command := strings.TrimPrefix(recoveryAction("broken-thread", source), "cmd:")
			if mode == "duplicate" {
				e.ReceiveMessage(p, recoveryUserMessage(command))
			} else {
				e.ReceiveMessage(p, recoveryUserMessage("/new newer selection"))
				if mode == "roundtrip" {
					e.ReceiveMessage(p, recoveryUserMessage("/switch broken-thread"))
				}
			}
			selected := e.sessions.GetOrCreateActive("test:user")
			e.ReceiveMessage(p, recoveryUserMessage(command))
			if e.sessions.GetOrCreateActive("test:user") != selected {
				t.Fatal("stale card overrode selection")
			}
			if !strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgRecoveryStale)) {
				t.Fatal("stale action was not explained")
			}
		})
	}
}

func TestRecoveryPreservesContextForRepeatedRecoveryAfterSuccess(t *testing.T) {
	a := struct{ Agent }{&recoveryTestAgent{}}
	e, p, _ := newRecoveryTestEngine(t, a)
	e.ReceiveMessage(p, recoveryUserMessage("/recover"))
	prepared := e.sessions.GetOrCreateActive("test:user")
	prepared.mu.Lock()
	prepared.RecoveryTruncated = true
	prepared.mu.Unlock()
	e.ReceiveMessage(p, recoveryUserMessage("finish current task"))
	waitAttentionSessionIdle(t, e, "test:user")
	if prepared.hasRecoveryContext() {
		t.Fatal("successful turn retained pending injection")
	}
	reloaded := NewSessionManager(e.sessions.storePath).GetOrCreateActive("test:user")
	got, err := recoveryContext(context.Background(), a, recoveryTarget{ID: reloaded.GetAgentSessionID(), local: reloaded})
	if err != nil || !got.Truncated || !strings.Contains(got.Text, "original task") || !strings.Contains(got.Text, "finish current task") {
		t.Fatalf("second recovery lost provenance/context: %+v %v", got, err)
	}
}

func TestRecoveryLongIDButtonFitsCallbackAndResolvesExactTarget(t *testing.T) {
	id := strings.Repeat("long-session-", 10)
	a := &recoveryTestAgent{contexts: map[string]SessionRecoveryContext{id: {Text: "long target history"}}, sessions: []AgentSessionInfo{{ID: id, Summary: "target"}}}
	e, p, source := newRecoveryTestEngine(t, a)
	card := e.renderRecoveryModeCardSafe("test:user", 1)
	action := recoveryAction(id, source)
	if len(action) > 64 {
		t.Fatal("callback exceeds transport limit", len(action))
	}
	if _, ok := findCardAction(card, action); !ok {
		t.Fatal("missing target recovery button")
	}
	e.ReceiveMessage(p, recoveryUserMessage(strings.TrimPrefix(action, "cmd:")))
	fresh := e.sessions.GetOrCreateActive("test:user")
	if fresh == source || fresh.RecoveredFrom != id || fresh.RecoveryContext != "long target history" {
		t.Fatal("compact callback did not recover the exact long ID")
	}
}

type lateRecoverySession struct {
	*attentionControlledSession
	RetrySupport
	emitError bool
}

func (s *lateRecoverySession) CurrentSessionID() string { return "broken-thread" }
func (s *lateRecoverySession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.BeginRetryWork()
	defer s.EndRetryWork()
	s.events <- Event{Type: EventResult, Done: true, Content: "premature success"}
	for i := 0; i < 150; i++ {
		s.events <- Event{Type: EventThinking, Content: "producer finishing"}
	}
	if s.emitError {
		s.events <- Event{Type: EventError, Error: errors.New("late process failure")}
		return nil
	}
	return errors.New("late Send failure")
}

type lateRecoveryAgent struct {
	Agent
	session *lateRecoverySession
}

func (a *lateRecoveryAgent) StartSession(context.Context, string) (AgentSession, error) {
	return a.session, nil
}

func TestRecoveryRetainsPendingContextAfterLateFailure(t *testing.T) {
	for _, emitted := range []bool{false, true} {
		t.Run(fmt.Sprint(emitted), func(t *testing.T) {
			s := &lateRecoverySession{attentionControlledSession: newAttentionControlledSession(), emitError: emitted}
			a := &lateRecoveryAgent{Agent: &recoveryTestAgent{}, session: s}
			e, p, source := newRecoveryTestEngine(t, a)
			source.RecoveryContext = "pending initial requirement"
			e.ReceiveMessage(p, recoveryUserMessage("continue"))
			waitAttentionSessionIdle(t, e, "test:user")
			if !source.hasRecoveryContext() {
				t.Fatal("late failure consumed the pending context")
			}
			if strings.Contains(strings.Join(p.getSent(), "\n"), "premature success") {
				t.Fatal("announced success before producer completed")
			}
		})
	}
}
