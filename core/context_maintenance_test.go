package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type contextTestAgent struct {
	*encryptedTestAgent
	contextMu                                                sync.Mutex
	plan                                                     ContextCleanupPlan
	analyses, cleanups, maintenanceIDs, maintenanceProviders []string
	cleanErr, maintenanceErr, compactErr                     error
	maintenance                                              *nativeCompressProbe
	onClean                                                  func()
}

func (*contextTestAgent) IsContextWindowExceeded(err error) bool {
	return err != nil && strings.Contains(err.Error(), "context_length_exceeded")
}

func (a *contextTestAgent) AnalyzeSessionContext(_ context.Context, id string) (ContextCleanupPlan, error) {
	a.contextMu.Lock()
	defer a.contextMu.Unlock()
	a.analyses = append(a.analyses, id)
	return a.plan, nil
}

func (a *contextTestAgent) CleanSessionContext(_ context.Context, id, revision string) (ContextCleanupResult, error) {
	a.contextMu.Lock()
	defer a.contextMu.Unlock()
	if revision != a.plan.Revision {
		return ContextCleanupResult{}, errors.New("stale native history")
	}
	a.cleanups = append(a.cleanups, id)
	if a.onClean != nil {
		a.onClean()
	}
	return ContextCleanupResult{ContextCleanupPlan: a.plan, BackupPath: "fixture-context-backup.jsonl"}, a.cleanErr
}

func (a *contextTestAgent) StartContextMaintenance(_ context.Context, id, provider string) (AgentSession, error) {
	a.contextMu.Lock()
	defer a.contextMu.Unlock()
	a.maintenanceIDs = append(a.maintenanceIDs, id)
	a.maintenanceProviders = append(a.maintenanceProviders, provider)
	if a.maintenanceErr != nil {
		return nil, a.maintenanceErr
	}
	as := &nativeCompressProbe{newQueuingSession(id), make(chan struct{}, 1), make(chan error, 1)}
	as.finish <- a.compactErr
	a.maintenance = as
	return as, nil
}

func newContextTestFixture(t *testing.T, events ...[]Event) (*Engine, *encryptedTestPlatform, *contextTestAgent, *Session) {
	t.Helper()
	e, p, _, base, session := newEncryptedTestFixture(t, events...)
	a := &contextTestAgent{encryptedTestAgent: base, plan: ContextCleanupPlan{Revision: "native-revision", DuplicateSnapshots: 3, Messages: 5, TextBytesBefore: 10000, TextBytesAfter: 1000}}
	e.agent = a
	return e, p, a, session
}

func contextFailure() Event {
	return Event{Type: EventError, Error: errors.New("context_length_exceeded")}
}

func TestContextGuardPausesBeforeQueueDrainAndRetainsOriginalThread(t *testing.T) {
	e, p, a, s := newContextTestFixture(t)
	as := newQueuingSession("broken-thread")
	state := &interactiveState{agentSession: as, agent: a, platform: p, busySession: s}
	e.interactiveStates["test:user"] = state
	if err := e.projectState.SetAutoRetryEnabled(true); err != nil {
		t.Fatal(err)
	}
	encryptedSend(e, p, "first real request", "original-window")
	liveWait(t, func() bool { as.sendMu.Lock(); defer as.sendMu.Unlock(); return len(as.sendCalls) == 1 })
	encryptedSend(e, p, "already waiting", "queued-window")
	e.queue.items = []queueItem{
		{queueScope: queueScope{Session: "test:user", Key: "test:user", Conversation: s.ID, Actor: "user"}, ID: "held", Revision: "r", Prompt: "persistent", Total: 1},
		{queueScope: queueScope{Session: "test:user", Key: "test:user", Conversation: s.ID, Actor: "other"}, ID: "manual", Revision: "r", Prompt: "manual pause", Total: 1, Paused: true},
	}
	as.events <- contextFailure()
	liveWait(t, func() bool { return !s.Busy() && s.contextHistoryBlocked() })
	for _, text := range []string{"later real request", "/ps add a detail", "/clean-context pause"} {
		encryptedSend(e, p, text, "original-window")
	}
	as.sendMu.Lock()
	if len(as.sendCalls) != 1 {
		t.Fatal("queued work or automatic retry reached the full context", as.sendCalls)
	}
	as.sendMu.Unlock()
	if len(encryptedPending(t, e, "test:user")) != 2 || s.GetAgentSessionID() != "broken-thread" || e.sessions.GetOrCreateActive("test:user") != s {
		t.Fatal("pending work or original identity was lost")
	}
	e.queue.mu.Lock()
	if !e.queue.items[0].ContextHold || !e.queue.items[0].Paused || e.queue.items[1].ContextHold {
		t.Fatal("context hold failed to preserve explicit pauses")
	}
	e.queue.mu.Unlock()
	text := strings.Join(p.getSent(), "\n")
	if strings.Contains(text, e.i18n.T(MsgPsNoSession)) || !strings.Contains(text, e.i18n.T(MsgContextPaused)) || !strings.Contains(p.lastCard(t).RenderText(), "broken-thread") {
		t.Fatal("the user did not see the specific pause and original thread", text)
	}
}

func TestContextGuardPersistsAndIsolatesOtherConversations(t *testing.T) {
	e, p, a, s := newContextTestFixture(t, []Event{contextFailure()})
	e.queue.path = filepath.Join(t.TempDir(), "queue.json")
	encryptedSend(e, p, "original task", "ctx")
	liveWait(t, func() bool { return s.contextHistoryBlocked() && !s.Busy() })
	restored := NewSessionManager(e.sessions.storePath).GetOrCreateActive("test:user")
	if !restored.contextHistoryBlocked() || restored.ContextRepairReady || restored.ContextProtectedThreadID != "broken-thread" {
		t.Fatal("pause did not survive restart")
	}
	other := e.sessions.GetOrCreateActive("test:other")
	other.SetAgentSessionID("other-thread", a.Name())
	msg := recoveryUserMessage("another independent task")
	msg.SessionKey = "test:other"
	e.ReceiveMessage(p, msg)
	liveWait(t, func() bool { return !other.Busy() && len(a.prompts()) == 2 })
	if other.historyBlocked() || !strings.Contains(a.prompts()[1], "another independent task") {
		t.Fatal("one exhausted thread blocked an unrelated conversation")
	}
	restarted := NewEngine("test", a, []Platform{p}, e.sessions.storePath, LangEnglish)
	t.Cleanup(func() { _ = restarted.Stop() })
	restarted.SetAdminFrom("user")
	encryptedSend(restarted, p, "wait after restart", "ctx")
	if len(a.prompts()) != 2 || len(encryptedPending(t, restarted, "test:user")) != 1 {
		t.Fatal("restart bypassed the persistent barrier")
	}
}

func TestContextCleanupRequiresPreviewActorSelectionAndRevision(t *testing.T) {
	for _, scenario := range []string{"valid", "no-preview", "other-actor", "new-selection", "new-thread", "new-revision", "expired", "disabled", "failure"} {
		t.Run(scenario, func(t *testing.T) {
			e, p, a, s := newContextTestFixture(t)
			encryptedSend(e, p, "/clean-context", "ctx")
			button := encryptedButtons(p.lastCard(t))[0].Value
			if len(button) > 64 || !strings.Contains(p.lastCard(t).RenderText(), "10000") || len(a.cleanups) != 0 || len(a.prompts()) != 0 {
				t.Fatal("analysis wrote history, invoked a model, or omitted the preview")
			}
			state := e.interactiveStates["test:user"]
			msg := recoveryUserMessage(strings.TrimPrefix(button, "cmd:"))
			switch scenario {
			case "no-preview":
				state.contextPreview = nil
			case "other-actor":
				msg.UserID = "other-admin"
				e.SetAdminFrom("user,other-admin")
			case "new-selection":
				s.MarkExplicitlyActivated()
			case "new-thread":
				s.SetAgentSessionID("other-native", a.Name())
			case "new-revision":
				a.plan.Revision = "changed"
			case "expired":
				state.contextPreview.expires = time.Now().Add(-time.Minute)
			case "disabled":
				e.SetDisabledCommands([]string{"clean-context"})
			case "failure":
				a.cleanErr = errors.New("projection write failed")
			}
			e.ReceiveMessage(p, msg)
			if scenario == "valid" {
				if len(a.cleanups) != 1 || len(a.prompts()) != 0 || s.GetAgentSessionID() != "broken-thread" || !strings.Contains(p.lastCard(t).RenderText(), "fixture-context-backup") {
					t.Fatal("confirmed cleanup failed or continued automatically")
				}
				e.ReceiveMessage(p, msg)
				if len(a.cleanups) != 1 {
					t.Fatal("duplicate confirmation replayed the repair")
				}
			} else if scenario != "failure" && len(a.cleanups) != 0 {
				t.Fatal("unsafe confirmation modified history", scenario)
			}
			if len(a.prompts()) != 0 || e.sessions.GetOrCreateActive("test:user") != s {
				t.Fatal("maintenance ran work or changed the chat binding")
			}
		})
	}
}

func TestContextCompressMaintenanceAliasHonorsDisabledCommand(t *testing.T) {
	for _, command := range []string{"/compress", "/clean-context compress", "/clean_context compress", "/clean-context compress @"} {
		t.Run(command, func(t *testing.T) {
			e, p, a, s := newContextTestFixture(t)
			e.SetDisabledCommands([]string{"compress"})
			if strings.HasSuffix(command, "@") {
				command += recoverySelectionToken(s)
			}
			encryptedSend(e, p, command, "original-window")
			text := strings.Join(p.getSent(), "\n")
			if !strings.Contains(text, e.i18n.Tf(MsgCommandDisabled, "/compress")) {
				t.Fatal("maintenance alias bypassed the disabled compression command", text)
			}
			a.contextMu.Lock()
			started := len(a.maintenanceIDs)
			a.contextMu.Unlock()
			if started != 0 || len(a.prompts()) != 0 || s.GetAgentSessionID() != "broken-thread" {
				t.Fatal("a disabled maintenance command reached the native thread")
			}
		})
	}
}

func TestContextCompressResumesSavedIDWithoutWorkPromptOrFallback(t *testing.T) {
	for _, scenario := range []string{"success", "start-failure", "compact-failure"} {
		t.Run(scenario, func(t *testing.T) {
			e, p, a, s := newContextTestFixture(t)
			s.ContextBlockedThreadID, s.ContextProtectedThreadID = "broken-thread", "broken-thread"
			if scenario == "start-failure" {
				a.maintenanceErr = ErrSessionResumeUnsafe
			}
			if scenario == "compact-failure" {
				a.compactErr = errors.New("failed compact")
			}
			encryptedSend(e, p, "/compress", "original-window")
			liveWait(t, func() bool {
				a.contextMu.Lock()
				defer a.contextMu.Unlock()
				return len(a.maintenanceIDs) == 1 && !s.Busy()
			})
			a.contextMu.Lock()
			if a.maintenanceIDs[0] != "broken-thread" || a.maintenanceProviders[0] != "original-provider" {
				t.Fatal("maintenance did not pin the saved native ID and provider")
			}
			as := a.maintenance
			a.contextMu.Unlock()
			if len(a.prompts()) != 0 || s.GetAgentSessionID() != "broken-thread" || !s.contextHistoryBlocked() || s.ContextRepairReady != (scenario == "success") {
				t.Fatal("compress sent work, fell back to a new thread, or resumed queues")
			}
			if as != nil {
				as.sendMu.Lock()
				defer as.sendMu.Unlock()
				if len(as.sendCalls) != 0 {
					t.Fatal("an ordinary prompt preceded native compaction")
				}
			}
		})
	}
}

func runContextMaintenanceRepairJourney(t *testing.T) {
	e, p, a, s := newContextTestFixture(t, []Event{contextFailure()})
	const route = "original-robot-chat-topic"
	encryptedSend(e, p, "finish the original task", route)
	liveWait(t, func() bool { return !s.Busy() && s.contextHistoryBlocked() })
	encryptedSend(e, p, "queued request", route)
	encryptedSend(e, p, "/clean-context continue", route)
	if len(a.prompts()) != 1 {
		t.Fatal("continue was allowed before repair")
	}
	encryptedSend(e, p, "/clean-context", route)
	action := encryptedButtons(p.lastCard(t))[0].Value
	encryptedSend(e, p, action, route)
	if len(a.prompts()) != 1 || !s.contextHistoryBlocked() || !s.ContextRepairReady {
		t.Fatal("successful cleanup drained the queue or replayed the failed request")
	}
	actions := encryptedButtons(p.lastCard(t))
	if len(actions) != 2 {
		t.Fatal("repair did not offer two distinct resume choices")
	}
	encryptedSend(e, p, actions[0].Value, route)
	liveWait(t, func() bool { return !s.Busy() && len(a.prompts()) == 2 })
	if !strings.Contains(a.prompts()[1], e.i18n.T(MsgContextContinuePrompt)) || len(encryptedPending(t, e, "test:user")) != 1 || !s.contextHistoryBlocked() {
		t.Fatal("one continuation drained queued work or left the original thread")
	}
	encryptedSend(e, p, "/clean-context resume", route)
	liveWait(t, func() bool { return !s.Busy() && len(a.prompts()) == 3 })
	if !strings.Contains(a.prompts()[2], "queued request") || s.contextHistoryBlocked() || !s.contextIdentityProtected() {
		t.Fatal("resume lost sequential queued work or original-identity protection")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, delivery := range p.deliveries {
		if delivery.ctx != route {
			t.Fatal("maintenance/continuation output left the original chat", delivery.ctx)
		}
	}
}

func TestContextRepairFailureAndRepeatedExhaustionKeepQueuePaused(t *testing.T) {
	e, p, a, s := newContextTestFixture(t, []Event{contextFailure()}, []Event{contextFailure()})
	encryptedSend(e, p, "first", "ctx")
	liveWait(t, func() bool { return !s.Busy() && s.contextHistoryBlocked() })
	encryptedSend(e, p, "keep queued", "ctx")
	a.cleanErr = errors.New("native write failed")
	encryptedSend(e, p, "/clean-context", "ctx")
	encryptedSend(e, p, encryptedButtons(p.lastCard(t))[0].Value, "ctx")
	if s.ContextRepairReady || !s.contextHistoryBlocked() || len(a.prompts()) != 1 {
		t.Fatal("failed repair released pending work")
	}
	a.cleanErr = nil
	encryptedSend(e, p, "/clean-context", "ctx")
	encryptedSend(e, p, encryptedButtons(p.lastCard(t))[0].Value, "ctx")
	encryptedSend(e, p, "/clean-context continue", "ctx")
	liveWait(t, func() bool { return !s.Busy() && len(a.prompts()) == 2 })
	if !s.contextHistoryBlocked() || s.ContextRepairReady || len(encryptedPending(t, e, "test:user")) != 1 {
		t.Fatal("a second exhaustion did not reestablish the barrier")
	}
}

func TestContextQueueActionsCannotBypassPausedNativeThread(t *testing.T) {
	e, _, _, s := newContextTestFixture(t)
	s.ContextBlockedThreadID = "broken-thread"
	scope := queueScope{Session: "test:user", Key: "test:user", Conversation: s.ID, Actor: "user"}
	v := queueItem{queueScope: scope, ID: "job", Revision: "revision", Total: 1, ContextHold: true, Paused: true}
	e.queue.items = []queueItem{v}
	for _, op := range []string{"resume", "resumeall", "retry", "ps", "send"} {
		_, reason := e.queueAction(scope, []queueItem{v}, []string{op, v.ID, v.Revision}, &CardFormSubmission{})
		if reason != MsgContextPaused {
			t.Fatal("queue action bypassed context pause", op, reason)
		}
	}
	if err := e.queue.contextHold(scope.Key, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if e.queue.items[0].Paused {
		t.Fatal("automatic hold did not release")
	}
	if e.queue.hasReady(scope.Key, s.ID) && !s.contextHistoryBlocked() {
		t.Fatal("bad barrier fixture")
	}
}

func TestContextGuardSuppressesAutomaticEncryptedRepairDuringOneContinuation(t *testing.T) {
	e, p, a, s := newContextTestFixture(t, []Event{encryptedFailure()})
	s.ContextBlockedThreadID, s.ContextProtectedThreadID, s.ContextRepairReady = "broken-thread", "broken-thread", true
	if err := e.projectState.SetEncryptedCleanupAuto(true); err != nil {
		t.Fatal(err)
	}
	encryptedSend(e, p, "/clean-context continue", "original-window")
	liveWait(t, func() bool { return !s.Busy() && len(a.prompts()) == 1 })
	_, _, cleanups := a.snapshot()
	if len(cleanups) != 0 || !s.contextHistoryBlocked() || !s.encryptedHistoryBlocked() {
		t.Fatal("automatic encrypted recovery bypassed the context pause")
	}
}

func TestContextResumeQueueVerifiesOriginalThreadBeforeReleasingSavedWork(t *testing.T) {
	e, p, a, s := newContextTestFixture(t)
	s.ContextBlockedThreadID, s.ContextProtectedThreadID, s.ContextRepairReady = "broken-thread", "broken-thread", true
	v := queueItem{queueScope: queueScope{Session: "test:user", Key: "test:user", Conversation: s.ID, Actor: "user"}, ID: "pending", Revision: "revision", Total: 1, Paused: true, ContextHold: true}
	e.queue.items = []queueItem{v}
	a.maintenanceErr = ErrSessionResumeUnsafe
	encryptedSend(e, p, "/clean-context resume", "original-window")
	if !s.contextHistoryBlocked() || !e.queue.items[0].Paused || len(a.prompts()) != 0 {
		t.Fatal("failed native resume released saved work")
	}
	if len(a.maintenanceIDs) != 1 || a.maintenanceIDs[0] != "broken-thread" {
		t.Fatal("saved queue resume did not verify the original ID")
	}
	a.maintenanceErr = nil
	encryptedSend(e, p, "/clean-context resume", "original-window")
	if s.contextHistoryBlocked() || e.queue.items[0].Paused || !s.contextIdentityProtected() || len(a.prompts()) != 0 {
		t.Fatal("explicit resume changed identity or sent an ordinary startup prompt")
	}
}

func TestContextPendingCountExcludesTheFailedOriginalClaim(t *testing.T) {
	e, _, _, s := newContextTestFixture(t)
	scope := queueScope{Session: "test:user", Key: "test:user", Conversation: s.ID, Actor: "user"}
	e.queue.items = []queueItem{{queueScope: scope, Total: 1, Claim: "run"}, {queueScope: scope, Total: 3, Claim: "run"}, {queueScope: scope, Total: 1, Paused: true}}
	queued, _ := e.contextPendingCounts("test:user", s)
	if queued != 2 {
		t.Fatal("the failed original was presented as queued work that will be replayed", queued)
	}
}

func TestContextMaintenanceTranslationsAndMobileRows(t *testing.T) {
	for key, translations := range contextMaintenanceMessages {
		for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
			if translations[lang] == "" || NewI18n(lang).T(key) == string(key) {
				t.Errorf("missing %s in %s", key, lang)
			}
		}
	}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		if !strings.Contains(NewI18n(lang).T(MsgHelp), "/clean-context") {
			t.Error("missing cleanup help", lang)
		}
	}
	e, _, _, s := newContextTestFixture(t)
	for _, card := range []*Card{e.contextPauseCard("test:user", s, ""), e.contextRepairCard(s, "done")} {
		for _, element := range card.Elements {
			if row, ok := element.(CardActions); ok && len(row.Buttons) != 1 {
				t.Fatal("long maintenance buttons share a mobile row")
			}
		}
	}
	for _, command := range []string{"/clean-context", "/clean_context confirm abc", "/CLEAN-CONTEXT@bot pause", `"/clean-context" analyze`} {
		if !IsContextMaintenanceCommand(command) {
			t.Fatal("unverified callback classifier", command)
		}
	}
	if IsContextMaintenanceCommand("/clean") || IsContextMaintenanceCommand("/compress") {
		t.Fatal("ambiguous maintenance classifier")
	}
	if got := fmt.Sprint(e.contextPauseCard("test:user", s, "").RenderText()); strings.Contains(got, "%!") {
		t.Fatal(got)
	}
}
