package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type encryptedTestStart struct {
	id  string
	env []string
}

type encryptedTestAgent struct {
	mu            sync.Mutex
	env           []string
	starts        []encryptedTestStart
	live          []*encryptedTestSession
	cleanupIDs    []string
	listed        []AgentSessionInfo
	nextEvents    [][]Event
	cleanupResult EncryptedContentCleanupResult
	cleanupErr    error
	cleanup       func(context.Context, string) (EncryptedContentCleanupResult, error)
	onClose       func()
	closeErr      error
	resumeErr     error
	resumeID      string
}

type encryptedTestSession struct {
	*cujAgentSession
	id       string
	onClose  func()
	closeErr error
}

func (s *encryptedTestSession) CurrentSessionID() string { return s.id }
func (s *encryptedTestSession) Close() error {
	if s.closeErr != nil {
		return s.closeErr
	}
	err := s.cujAgentSession.Close()
	if s.onClose != nil {
		s.onClose()
	}
	return err
}

func (*encryptedTestAgent) Name() string { return "encrypted-test" }
func (*encryptedTestAgent) Stop() error  { return nil }
func (a *encryptedTestAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AgentSessionInfo(nil), a.listed...), nil
}
func (*encryptedTestAgent) CanRecoverSession(err error) bool {
	return err != nil && strings.Contains(err.Error(), "invalid_encrypted_content")
}
func (*encryptedTestAgent) GetSessionRecoveryContext(context.Context, string) (SessionRecoveryContext, error) {
	return SessionRecoveryContext{Text: "readable original task"}, nil
}
func (a *encryptedTestAgent) SetSessionEnv(env []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.env = append([]string(nil), env...)
}
func (a *encryptedTestAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := len(a.starts)
	a.starts = append(a.starts, encryptedTestStart{id, append([]string(nil), a.env...)})
	if index > 0 && a.resumeErr != nil {
		return nil, a.resumeErr
	}
	if id == "" {
		id = "fresh-thread"
	}
	if index > 0 && a.resumeID != "" {
		id = a.resumeID
	}
	as := &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: id}
	as.reply = "continued original task"
	if index == 0 {
		as.onClose, as.closeErr = a.onClose, a.closeErr
	}
	if index < len(a.nextEvents) && a.nextEvents[index] != nil {
		as.pendingEvents = append([]Event{}, a.nextEvents[index]...)
	}
	a.live = append(a.live, as)
	return as, nil
}
func (a *encryptedTestAgent) CleanSessionEncryptedContent(ctx context.Context, id string) (EncryptedContentCleanupResult, error) {
	a.mu.Lock()
	a.cleanupIDs = append(a.cleanupIDs, id)
	f, result, err := a.cleanup, a.cleanupResult, a.cleanupErr
	a.mu.Unlock()
	if f != nil {
		return f(ctx, id)
	}
	return result, err
}
func (a *encryptedTestAgent) snapshot() ([]encryptedTestStart, []*encryptedTestSession, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]encryptedTestStart(nil), a.starts...), append([]*encryptedTestSession(nil), a.live...), append([]string(nil), a.cleanupIDs...)
}
func (a *encryptedTestAgent) prompts() []string {
	_, sessions, _ := a.snapshot()
	var prompts []string
	for _, as := range sessions {
		prompts = append(prompts, as.getSentPrompts()...)
	}
	return prompts
}

type encryptedTestDelivery struct {
	ctx  any
	text string
	card *Card
}
type encryptedTestPlatform struct {
	*stubPlatformEngine
	mu         sync.Mutex
	deliveries []encryptedTestDelivery
}

func (p *encryptedTestPlatform) record(ctx any, text string, card *Card) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deliveries = append(p.deliveries, encryptedTestDelivery{ctx, text, card})
}
func (p *encryptedTestPlatform) Reply(ctx context.Context, replyCtx any, text string) error {
	p.record(replyCtx, text, nil)
	return p.stubPlatformEngine.Reply(ctx, replyCtx, text)
}
func (p *encryptedTestPlatform) Send(ctx context.Context, replyCtx any, text string) error {
	p.record(replyCtx, text, nil)
	return p.stubPlatformEngine.Send(ctx, replyCtx, text)
}
func (p *encryptedTestPlatform) ReplyCard(ctx context.Context, replyCtx any, card *Card) error {
	p.record(replyCtx, card.RenderText(), card)
	return p.stubPlatformEngine.Reply(ctx, replyCtx, card.RenderText())
}
func (p *encryptedTestPlatform) SendCard(ctx context.Context, replyCtx any, card *Card) error {
	p.record(replyCtx, card.RenderText(), card)
	return p.stubPlatformEngine.Send(ctx, replyCtx, card.RenderText())
}
func (p *encryptedTestPlatform) lastCard(t *testing.T) *Card {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.deliveries) - 1; i >= 0; i-- {
		if p.deliveries[i].card != nil {
			return p.deliveries[i].card
		}
	}
	t.Fatal("no delivered card")
	return nil
}

func encryptedFailure() Event {
	return Event{Type: EventError, Error: errors.New("400 invalid_encrypted_content")}
}
func newEncryptedTestFixture(t *testing.T, events ...[]Event) (*Engine, *encryptedTestPlatform, *stubPlatformEngine, *encryptedTestAgent, *Session) {
	t.Helper()
	a := &encryptedTestAgent{nextEvents: events,
		cleanupResult: EncryptedContentCleanupResult{Removed: 685, BackupPath: filepath.Join(t.TempDir(), "backup.jsonl")}}
	e, base, source := newRecoveryTestEngine(t, a)
	p := &encryptedTestPlatform{stubPlatformEngine: base}
	decoy := &stubPlatformEngine{n: "other-window"}
	e.platforms = []Platform{p, decoy}
	e.SetAdminFrom("user")
	e.SetProjectStateStore(NewProjectStateStore(filepath.Join(t.TempDir(), "state.json")))
	return e, p, decoy, a, source
}
func encryptedSend(e *Engine, p Platform, content string, replyCtx any) {
	msg := recoveryUserMessage(strings.TrimPrefix(content, "cmd:"))
	msg.ReplyCtx = replyCtx
	e.ReceiveMessage(p, msg)
}
func encryptedButtons(card *Card) []CardButton {
	var buttons []CardButton
	for _, element := range card.Elements {
		if row, ok := element.(CardActions); ok {
			buttons = append(buttons, row.Buttons...)
		}
	}
	return buttons
}

func TestEncryptedCleanupMenuDefaultsOffAndPersistsPerProject(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t)
	other, _, _, _, _ := newEncryptedTestFixture(t)
	encryptedSend(e, p, "/clean-encrypted", "ctx")
	card := p.lastCard(t)
	buttons := encryptedButtons(card)
	if len(buttons) != 2 || buttons[0].Value != encryptedCleanupAction("broken-thread", source) ||
		buttons[1].Value != "cmd:/clean-encrypted on" || !strings.Contains(card.RenderText(), e.i18n.T(MsgEncryptedCleanupDisabled)) {
		t.Fatal("menu did not offer immediate cleanup and an OFF-by-default toggle", card.RenderText())
	}
	if len(strings.TrimPrefix(buttons[0].Value, "cmd:")) > 64 {
		t.Fatal("cleanup callback exceeds Telegram's byte limit")
	}
	encryptedSend(e, p, buttons[1].Value, "ctx")
	if !e.encryptedCleanupAutoEnabled() || other.encryptedCleanupAutoEnabled() ||
		!NewProjectStateStore(e.projectState.storePath).EncryptedCleanupAutoEnabled() {
		t.Fatal("automatic policy did not persist per project")
	}
	buttons = encryptedButtons(p.lastCard(t))
	if len(buttons) != 2 || buttons[1].Value != "cmd:/clean-encrypted off" {
		t.Fatal("enabled menu does not offer disabling")
	}
	encryptedSend(e, p, buttons[1].Value, "ctx")
	if e.encryptedCleanupAutoEnabled() || NewProjectStateStore(e.projectState.storePath).EncryptedCleanupAutoEnabled() {
		t.Fatal("OFF policy was not persisted")
	}
	starts, _, ids := a.snapshot()
	if len(starts)+len(ids) != 0 {
		t.Fatal("opening or toggling the menu invoked an agent")
	}
}

func TestEncryptedCleanupToggleAuthorizationAndFailureRollback(t *testing.T) {
	for _, mode := range []string{"guest", "disabled", "role-disabled", "save-failure"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, a, _ := newEncryptedTestFixture(t)
			msg := recoveryUserMessage("/clean-encrypted on")
			switch mode {
			case "guest":
				msg.UserID = "guest"
			case "disabled":
				e.SetDisabledCommands([]string{"clean-encrypted"})
			case "role-disabled":
				roles := NewUserRoleManager()
				roles.Configure("", []RoleInput{{Name: "restricted", UserIDs: []string{"user"}, DisabledCommands: []string{"clean_encrypted"}}})
				e.SetUserRoles(roles)
			case "save-failure":
				blocker := filepath.Join(t.TempDir(), "not-a-directory")
				if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
				e.projectState.storePath = filepath.Join(blocker, "state.json")
			}
			e.ReceiveMessage(p, msg)
			if e.projectState.EncryptedCleanupAutoEnabled() || len(p.getSent()) == 0 {
				t.Fatal("rejected toggle changed policy or gave no feedback")
			}
			starts, _, ids := a.snapshot()
			if len(starts)+len(ids) != 0 {
				t.Fatal("rejected toggle invoked the agent")
			}
		})
	}
}

func TestEncryptedCleanupCommandClassifierAndNoNativeSession(t *testing.T) {
	for _, command := range []string{"/clean-encrypted", "/clean_encrypted now", "/clean-encr", "/CLEAN_ENCRYPTED@bot off", "'/clean-encrypted' on", "\"/clean_encrypted\" now"} {
		if !IsEncryptedCleanupCommand(command) {
			t.Errorf("missing privileged classifier for %q", command)
		}
	}
	for _, command := range []string{"", "/c", "/recover", "/clean-encrypted-other"} {
		if IsEncryptedCleanupCommand(command) {
			t.Errorf("unexpected privileged classifier for %q", command)
		}
	}
	e, p, _, a, source := newEncryptedTestFixture(t)
	source.SetAgentSessionID("", a.Name())
	encryptedSend(e, p, "/clean-encrypted", "ctx")
	if buttons := encryptedButtons(p.lastCard(t)); len(buttons) != 1 || buttons[0].Value != "cmd:/clean-encrypted on" {
		t.Fatal("unbound menu offered an unsafe immediate action")
	}
	encryptedSend(e, p, "/clean-encrypted now", "ctx")
	if !strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgEncryptedCleanupNoSession)) {
		t.Fatal("missing unbound-thread explanation")
	}
}

func TestEncryptedCleanupManualClosesOnlyTargetAndPreservesHistory(t *testing.T) {
	e, p, decoy, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	other := &encryptedTestSession{cujAgentSession: newCUJAgentSession(), id: "other-thread"}
	e.interactiveStates["test:other"] = &interactiveState{agentSession: other, agent: a, platform: decoy, replyCtx: "other-ctx"}
	encryptedSend(e, p, "retry original task", "ctx")
	waitAttentionSessionIdle(t, e, "test:user")
	history := fmt.Sprint(source.GetHistory(100))
	_, live, _ := a.snapshot()
	a.cleanup = func(context.Context, string) (EncryptedContentCleanupResult, error) {
		if live[0].Alive() || !other.Alive() {
			t.Error("cleanup did not close only its matching runtime")
		}
		return a.cleanupResult, nil
	}
	encryptedSend(e, p, "/clean-encrypted", "ctx")
	action := encryptedButtons(p.lastCard(t))[0].Value
	encryptedSend(e, p, action, "ctx")
	starts, _, ids := a.snapshot()
	if len(ids) != 1 || ids[0] != "broken-thread" || len(starts) != 1 || other.Alive() == false ||
		e.sessions.GetOrCreateActive("test:user") != source || source.GetAgentSessionID() != "broken-thread" ||
		fmt.Sprint(source.GetHistory(100)) != history {
		t.Fatal("manual cleanup changed another conversation, history, or replayed work")
	}
	if text := p.lastCard(t).RenderText(); !strings.Contains(text, "685") || !strings.Contains(text, a.cleanupResult.BackupPath) {
		t.Fatal("missing cleanup and backup receipt", text)
	}
}

func TestEncryptedCleanupRejectsBusyStaleAndDisabledRequests(t *testing.T) {
	for _, mode := range []string{"busy", "other-thread", "old-selection", "disabled", "guest", "invalid-args"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _, a, source := newEncryptedTestFixture(t)
			command := "/clean-encrypted now"
			msg := recoveryUserMessage(command)
			switch mode {
			case "busy":
				gen, ok := source.TryLock()
				if !ok {
					t.Fatal("lock")
				}
				defer source.Unlock(gen)
			case "other-thread":
				msg.Content += " someone-elses-thread"
			case "old-selection":
				msg.Content = strings.TrimPrefix(encryptedCleanupAction("broken-thread", source), "cmd:")
				source.MarkExplicitlyActivated()
			case "disabled":
				e.SetDisabledCommands([]string{"clean-encrypted"})
			case "guest":
				msg.UserID = "guest"
			case "invalid-args":
				msg.Content += " extra arguments"
			}
			e.ReceiveMessage(p, msg)
			starts, _, ids := a.snapshot()
			if len(starts)+len(ids) != 0 || e.sessions.GetOrCreateActive("test:user") != source || source.GetAgentSessionID() != "broken-thread" {
				t.Fatal("rejected cleanup changed the conversation or ran")
			}
			if len(p.getSent()) == 0 {
				t.Fatal("rejected cleanup produced no explanation")
			}
		})
	}
}

func TestEncryptedCleanupUnsupportedAndUnsafeClose(t *testing.T) {
	e, base, source := newRecoveryTestEngine(t, &recoveryTestAgent{})
	e.SetAdminFrom("user")
	e.ReceiveMessage(base, recoveryUserMessage("/clean-encrypted now"))
	if !strings.Contains(strings.Join(base.getSent(), "\n"), e.i18n.T(MsgEncryptedCleanupUnsupported)) || source.GetAgentSessionID() != "broken-thread" {
		t.Fatal("unsupported adapter was not rejected")
	}
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	a.closeErr = ErrSessionResumeUnsafe
	encryptedSend(e, p, "original task", "ctx")
	waitAttentionSessionIdle(t, e, "test:user")
	encryptedSend(e, p, "/clean-encrypted now", "ctx")
	_, _, ids := a.snapshot()
	if len(ids) != 0 || source.GetAgentSessionID() != "broken-thread" ||
		!strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.Tf(MsgEncryptedCleanupFailed, ErrSessionResumeUnsafe)) {
		t.Fatal("unsafe teardown allowed a repair or changed the native binding")
	}
}

func TestEncryptedCleanupAutoOffAndUnrelatedTurnsIgnored(t *testing.T) {
	for _, mode := range []string{"default-off", "other-error", "heartbeat", "disabled", "role-disabled"} {
		t.Run(mode, func(t *testing.T) {
			event := encryptedFailure()
			if mode == "other-error" {
				event.Error = errors.New("401 unauthorized")
			}
			e, p, _, a, source := newEncryptedTestFixture(t, []Event{event})
			if mode != "default-off" {
				if err := e.projectState.SetEncryptedCleanupAuto(true); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "disabled" {
				e.SetDisabledCommands([]string{"clean-encrypted"})
			}
			if mode == "role-disabled" {
				roles := NewUserRoleManager()
				roles.Configure("", []RoleInput{{Name: "restricted", UserIDs: []string{"user"}, DisabledCommands: []string{"clean-encrypted"}}})
				e.SetUserRoles(roles)
			}
			msg := recoveryUserMessage("original task")
			msg.FromHeartbeat = mode == "heartbeat"
			e.ReceiveMessage(p, msg)
			waitAttentionSessionIdle(t, e, "test:user")
			starts, _, ids := a.snapshot()
			if len(ids) != 0 || len(starts) != 1 || source.GetAgentSessionID() != "broken-thread" {
				t.Fatal("ineligible turn automatically repaired or switched threads")
			}
		})
	}
}

func runEncryptedCleanupContinuationJourney(t *testing.T) {
	e, p, decoy, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()})
	route := struct{ robot, chat, topic, reply string }{"original-robot", "original-chat", "original-topic", "original-reply"}
	encryptedSend(e, p, "/clean-encrypted", route)
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "OFF (default)") {
		t.Fatal("user did not see the default-OFF menu")
	}
	encryptedSend(e, p, "/clean-encrypted on", route)
	if !strings.Contains(p.lastCard(t).RenderText(), "ON") {
		t.Fatal("user did not see the enabled policy")
	}
	encryptedSend(e, p, "finish the original task", route)
	liveWait(t, func() bool {
		return !source.Busy() && strings.Contains(strings.Join(p.getSent(), "\n"), "continued original task")
	})
	encryptedSend(e, p, "/history", route)
	if text := strings.Join(p.getSent(), "\n"); !strings.Contains(text, "finish the original task") ||
		!strings.Contains(text, encryptedCleanupContinuePrompt) || !strings.Contains(text, "685") {
		t.Fatal("same-window continuation or readable history is missing", text)
	}
	starts, _, ids := a.snapshot()
	if len(starts) != 2 || len(ids) != 1 || ids[0] != "broken-thread" || len(a.prompts()) != 2 ||
		a.prompts()[1] != encryptedCleanupContinuePrompt || e.sessions.GetOrCreateActive("test:user") != source ||
		source.GetAgentSessionID() != "broken-thread" || source.GetActiveProvider() != "original-provider" {
		t.Fatal("automatic repair did not preserve the original native thread and exact prompt")
	}
	for _, start := range starts {
		if start.id != "broken-thread" || !strings.Contains(strings.Join(start.env, "\n"), "CC_SESSION_KEY=test:user") {
			t.Fatal("resume changed the native or injected chat binding")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, delivery := range p.deliveries {
		if delivery.ctx != route {
			t.Fatal("output left the original robot/chat/topic/reply context")
		}
	}
	if len(decoy.getSent()) != 0 {
		t.Fatal("automatic continuation selected another platform/window")
	}
}

func TestEncryptedCleanupAutoSingleAttemptEvenAfterProgress(t *testing.T) {
	e, p, _, a, source := newEncryptedTestFixture(t, []Event{encryptedFailure()},
		[]Event{{Type: EventText, Content: "made progress"}, encryptedFailure()})
	encryptedSend(e, p, "/clean-encrypted on", "ctx")
	encryptedSend(e, p, "original task", "ctx")
	liveWait(t, func() bool {
		return !source.Busy() && strings.Contains(strings.Join(p.getSent(), "\n"), e.i18n.T(MsgEncryptedCleanupAutoExhausted))
	})
	starts, _, ids := a.snapshot()
	if len(ids) != 1 || len(starts) != 2 || len(a.prompts()) != 2 {
		t.Fatal("progress reset the encrypted repair budget or caused an infinite loop")
	}
}
