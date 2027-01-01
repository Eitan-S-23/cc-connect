package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
	if !strings.Contains(strings.Join(f.pa.getSent(), " "), "1. [ ] b") {
		t.Fatal("missing bound target")
	}
	f.a.sessions.NewSession(handoffSourceKey, "fresh").AddHistory("user", "UNRELATED")
	confirm := inviteHandoff(t, f, "/handoff b 2")
	if !strings.Contains(strings.Join(f.pa.getSent(), " "), "Waiting for the recipient to accept") || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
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

// handoffCardPlatform 模拟支持交互卡片的接收端平台，仅捕获卡片投递，
// 用于验证交接邀请以卡片形式发送且必须点击按钮才会切换会话。
type handoffCardPlatform struct {
	*liveTestPlatform
	cards    []*Card
	cardKeys []string
}

func (p *handoffCardPlatform) SendCard(ctx context.Context, rctx any, card *Card) error {
	if p.beforeSend != nil {
		if err := p.beforeSend(ctx); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return errors.New("delivery unavailable")
	}
	// Peer-pairing notices are setup traffic, not handoff invitations.
	if !isTestHandoffInvitationCard(card) {
		return nil
	}
	p.cards = append(p.cards, card)
	if c, ok := rctx.(liveTestContext); ok {
		p.cardKeys = append(p.cardKeys, c.key)
	}
	return nil
}

func isTestHandoffInvitationCard(card *Card) bool {
	if card == nil {
		return false
	}
	for _, element := range card.Elements {
		if actions, ok := element.(CardActions); ok {
			for _, button := range actions.Buttons {
				if strings.HasPrefix(button.Value, "cmd:/handoff accept ") {
					return true
				}
			}
		}
	}
	return false
}

func TestHandoffCardCaptureIgnoresPeerSetup(t *testing.T) {
	p := &handoffCardPlatform{liveTestPlatform: &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	peer := NewCard().Title("Peer pairing", "blue").ButtonsEqual(DefaultBtn("Review", "cmd:/relay manage peers")).Build()
	invite := NewCard().Title("Handoff", "blue").ButtonsEqual(DefaultBtn("Accept", "cmd:/handoff accept invitation token")).Build()
	peerContext := liveTestContext{"test:peer-chat:admin", true}
	require.NoError(t, p.SendCard(context.Background(), peerContext, peer))
	require.Empty(t, p.inviteCards())
	require.Empty(t, p.inviteKeys())
	require.NoError(t, p.SendCard(context.Background(), liveTestContext{handoffTargetKey, true}, invite))
	require.NoError(t, p.SendCard(context.Background(), peerContext, peer), "late setup notices cannot affect invitation counts")
	require.Equal(t, []*Card{invite}, p.inviteCards())
	require.Equal(t, []string{handoffTargetKey}, p.inviteKeys())
	p.fail = true
	require.ErrorContains(t, p.SendCard(context.Background(), peerContext, peer), "delivery unavailable", "filtering must preserve transport failure behavior")
}

func (p *handoffCardPlatform) ReplyCard(ctx context.Context, rctx any, card *Card) error {
	return p.SendCard(ctx, rctx, card)
}

func (p *handoffCardPlatform) inviteCards() []*Card {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*Card(nil), p.cards...)
}

func (p *handoffCardPlatform) inviteKeys() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.cardKeys...)
}

type handoffCardFixture struct {
	rm    *RelayManager
	a, b  *Engine
	pa    *liveTestPlatform
	pb    *handoffCardPlatform
	agent *liveTestAgent
	as    *liveTestSession
}

func newHandoffCardFixture(t *testing.T) *handoffCardFixture {
	t.Helper()
	f := &handoffCardFixture{rm: NewRelayManager(t.TempDir())}
	f.pa = &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	f.pb = &handoffCardPlatform{liveTestPlatform: &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	f.as = &liveTestSession{events: make(chan Event, 20), prompts: make(chan string, 10), permissions: make(chan PermissionResult, 4)}
	f.agent = &liveTestAgent{session: f.as}
	f.a = NewEngine("a", &liveTestAgent{session: &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 10)}}, []Platform{f.pa}, "", LangEnglish)
	f.b = NewEngine("b", f.agent, []Platform{f.pb}, "", LangEnglish)
	for _, e := range []*Engine{f.a, f.b} {
		e.SetAdminFrom("admin")
		e.SetRelayManager(f.rm)
		f.rm.RegisterEngine(e.name, e)
		e.platformReady[e.platforms[0]] = true
		e.SetStreamPreviewCfg(StreamPreviewCfg{})
		t.Cleanup(e.cancel)
	}
	t.Cleanup(func() { _ = f.rm.Close() })
	return f
}

func (f *handoffCardFixture) command(e *Engine, p Platform, chat, text string) {
	key := "test:" + chat + ":admin"
	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "admin", Content: text, ReplyCtx: liveTestContext{key, true}})
}

func handoffCardSetup(t *testing.T, f *handoffCardFixture) (*Session, *Session) {
	t.Helper()
	f.b.sessions = NewSessionManager(filepath.Join(t.TempDir(), "sessions.json"), f.b.relayActivity)
	f.command(f.b, f.pb, "b-chat", "/bind here")
	f.command(f.a, f.pa, "a-chat", "/relay on")
	f.command(f.a, f.pa, "a-chat", "/bind b")
	s := f.a.sessions.GetOrCreateActive(handoffSourceKey)
	s.SetActiveProvider("source-only")
	s.SetAgentSessionID("source-thread", "source-agent")
	s.AddHistory("user", "ORIGINAL_REQUIREMENT")
	s.AddHistory("assistant", "WORK_ALREADY_DONE")
	prev := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	prev.SetAgentSessionID("target-old", "target-agent")
	prev.AddHistory("user", "TARGET_EXISTING_HISTORY")
	f.b.sessions.Save()
	f.pa.clearSent()
	f.pb.clearSent()
	return s, prev
}

func handoffAcceptAction(t *testing.T, card *Card) string {
	t.Helper()
	for _, element := range card.Elements {
		actions, ok := element.(CardActions)
		if !ok {
			continue
		}
		for _, button := range actions.Buttons {
			if strings.HasPrefix(button.Value, "cmd:/handoff accept ") && button.Text != "" {
				return button.Value
			}
		}
	}
	t.Fatal("handoff invitation card has no accept button")
	return ""
}

func (f *handoffCardFixture) click(action string) {
	f.b.ReceiveMessage(f.pb, &Message{
		SessionKey: handoffTargetKey, Platform: "test", UserID: "admin",
		Content: strings.TrimPrefix(action, "cmd:"), ReplyCtx: liveTestContext{handoffTargetKey, true},
	})
}

// 回归：接收端收到的是带“同意交接”按钮的交互卡片，点击即同意并自动切换到
// 交接会话；每次发送端发起交接都必须重新点击一次，不能未经同意自动切换。
func TestHandoffInviteCardSwitchesOnlyAfterClickEachOffer(t *testing.T) {
	f := newHandoffCardFixture(t)
	source, prior := handoffCardSetup(t, f)

	f.command(f.a, f.pa, "a-chat", "/handoff b")
	cards := f.pb.inviteCards()
	if len(cards) != 1 {
		t.Fatalf("invite cards=%d, want 1 (plain sent=%v)", len(cards), f.pb.getSent())
	}
	if keys := f.pb.inviteKeys(); len(keys) != 1 || keys[0] != handoffTargetKey {
		t.Fatalf("invite card keys=%v, want [%s]", keys, handoffTargetKey)
	}
	card := cards[0]
	if card.Header == nil || !strings.Contains(card.Header.Title, "a") || !strings.Contains(card.RenderText(), "Accept handoff") {
		t.Fatalf("invite card missing expected title/action copy: %+v", card)
	}
	if strings.Contains(card.RenderText(), "ORIGINAL_REQUIREMENT") || strings.Contains(card.RenderText(), "source-only") {
		t.Fatal("invite card disclosed source content before consent")
	}
	if !strings.Contains(strings.Join(f.pa.getSent(), "\n"), "Waiting for the recipient to accept") {
		t.Fatalf("sender receipt did not describe card confirmation: %v", f.pa.getSent())
	}
	action := handoffAcceptAction(t, card)
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior || len(f.b.sessions.ListSessions(handoffTargetKey)) != 1 || f.agent.starts.Load() != 0 {
		t.Fatal("sending an offer switched the recipient before consent")
	}

	f.click(action)
	prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if prepared == prior || prepared.GetAgentSessionID() != "" || prepared.HandoffUserID != "admin" ||
		!prepared.hasRecoveryContext() || !strings.Contains(prepared.RecoveryContext, "ORIGINAL_REQUIREMENT") {
		t.Fatal("accept button did not switch the recipient to the handed-off session")
	}
	if f.agent.starts.Load() != 0 || !strings.Contains(strings.Join(f.pb.getSent(), " "), "No model request") {
		t.Fatal("accepting the card must not start a task automatically")
	}
	f.click(action)
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prepared {
		t.Fatal("a consumed invitation card switched the session twice")
	}

	f.command(f.a, f.pa, "a-chat", "/handoff b")
	cards = f.pb.inviteCards()
	if len(cards) != 2 {
		t.Fatalf("second invite cards=%d, want 2", len(cards))
	}
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prepared {
		t.Fatal("second offer switched the recipient without a new click")
	}
	second := handoffAcceptAction(t, cards[1])
	if second == action {
		t.Fatal("each handoff offer must use a distinct one-time action")
	}
	f.click(second)
	next := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if next == prepared || next == prior || next.GetAgentSessionID() != "" || !next.hasRecoveryContext() || f.agent.starts.Load() != 0 {
		t.Fatal("second accept click did not switch to a new handed-off session")
	}
	if source.GetAgentSessionID() != "source-thread" || source.HistoryLen() != 2 || prior.HistoryLen() != 1 {
		t.Fatal("handoff changed the source or previous conversation")
	}
}

func TestHandoffInviteCardSendFailureLeavesNoInvitation(t *testing.T) {
	f := newHandoffCardFixture(t)
	_, prior := handoffCardSetup(t, f)
	f.pb.fail = true
	f.command(f.a, f.pa, "a-chat", "/handoff b")
	f.rm.mu.RLock()
	pending := len(f.rm.handoffs)
	f.rm.mu.RUnlock()
	if pending != 0 || len(f.pb.inviteCards()) != 0 || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
		t.Fatal("failed card delivery leaked an invitation or altered the target")
	}
	if !strings.Contains(strings.Join(f.pa.getSent(), "\n"), "Handoff unavailable") {
		t.Fatal("sender was not told that the invite card failed")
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

// nativeWorkLogAgent 模拟支持原生工作记录导出的源 Agent，可配置返回结果、
// 截断标记、错误、延迟与 Provider 配置。
type nativeWorkLogAgent struct {
	*liveTestAgent
	log       SessionWorkLog
	err       error
	delay     time.Duration
	called    atomic.Int32
	gotCtxErr error
	providers []ProviderConfig
}

func (a *nativeWorkLogAgent) ListProviders() []ProviderConfig {
	return append([]ProviderConfig(nil), a.providers...)
}
func (a *nativeWorkLogAgent) SetProviders([]ProviderConfig) {}
func (a *nativeWorkLogAgent) SetActiveProvider(string) bool { return false }
func (a *nativeWorkLogAgent) GetActiveProvider() *ProviderConfig {
	return nil
}

func (a *nativeWorkLogAgent) GetSessionWorkLog(ctx context.Context, _ string) (SessionWorkLog, error) {
	a.called.Add(1)
	if a.delay > 0 {
		select {
		case <-time.After(a.delay):
		case <-ctx.Done():
			a.gotCtxErr = ctx.Err()
			return SessionWorkLog{}, ctx.Err()
		}
	}
	return a.log, a.err
}

func TestHandoffUsesNativeWorkLogSnapshotDirectly(t *testing.T) {
	f, source, prior := handoffFixture(t)
	providerKey := "old-key"
	native := &nativeWorkLogAgent{
		liveTestAgent: f.a.agent.(*liveTestAgent),
		providers:     []ProviderConfig{{Name: "source-only", APIKey: providerKey}},
		log: SessionWorkLog{
			Entries: []HistoryEntry{
				{Role: "user", Content: "NATIVE_REQUIREMENT"},
				{Role: "assistant", Content: "NATIVE_VISIBLE_REPORT"},
				{Role: "tool call", Content: "Bash\nNATIVE_TOOL_INPUT"},
				{Role: "tool result", Content: "NATIVE_TOOL_OUTPUT"},
				{Role: "context", Content: "NATIVE_COMPACTION_SUMMARY", Compacted: true},
				{Role: "assistant", Content: "provider key old-key in reply"},
				{Role: "user", Content: "Authorization: Bearer native-private-token"},
				{Role: "unknown", Content: "NATIVE_HIDDEN_ROLE"},
			},
		},
	}
	f.a.agent = native
	confirm := inviteHandoff(t, f, "/handoff b")
	if native.called.Load() != 1 {
		t.Fatalf("native work log calls=%d, want 1", native.called.Load())
	}
	if strings.Contains(strings.Join(f.pa.getSent(), "\n"), "NATIVE_REQUIREMENT") {
		t.Fatal("native content disclosed in sender notice")
	}
	f.command(f.b, f.pb, "b-chat", confirm)
	prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if prepared == prior || !prepared.hasRecoveryContext() {
		t.Fatal("accept did not prepare native work-log session")
	}
	for _, want := range []string{"NATIVE_REQUIREMENT", "NATIVE_VISIBLE_REPORT", "NATIVE_TOOL_INPUT", "NATIVE_TOOL_OUTPUT", "NATIVE_COMPACTION_SUMMARY"} {
		if !strings.Contains(prepared.RecoveryContext, want) {
			t.Errorf("native work log missing %q: %s", want, prepared.RecoveryContext)
		}
	}
	for _, forbidden := range []string{"NATIVE_HIDDEN_ROLE", "old-key", "native-private-token", "TOOL_RESULT", "NESTED_TRANSCRIPT", "source-thread"} {
		if strings.Contains(prepared.RecoveryContext, forbidden) {
			t.Errorf("native work log leaked %q", forbidden)
		}
	}
	if !prepared.RecoveryTruncated {
		t.Fatal("omitted native entries did not mark the handoff as truncated")
	}
	notice := strings.Join(f.pb.getSent(), "\n")
	if !strings.Contains(notice, "No model request") || strings.Contains(notice, f.b.i18n.T(MsgRecoveryChatOnly)) {
		t.Fatalf("native handoff notice incorrect: %s", notice)
	}
	if source.GetAgentSessionID() != "source-thread" || source.HistoryLen() != 5 || prepared.HandoffUserID != "admin" || f.agent.starts.Load() != 0 {
		t.Fatal("native handoff mutated source, lost approval state or auto-started a task")
	}
}

func TestHandoffFallsBackToLocalChatWhenNativeWorkLogFails(t *testing.T) {
	for _, mode := range []string{"error", "timeout", "empty"} {
		t.Run(mode, func(t *testing.T) {
			previousTimeout := handoffReadTimeout
			t.Cleanup(func() { handoffReadTimeout = previousTimeout })
			f, _, prior := handoffFixture(t)
			native := &nativeWorkLogAgent{liveTestAgent: f.a.agent.(*liveTestAgent)}
			switch mode {
			case "error":
				native.err = errors.New("upstream read failed")
			case "timeout":
				handoffReadTimeout = 20 * time.Millisecond
				native.delay = time.Second
			case "empty":
				native.log = SessionWorkLog{}
			}
			f.a.agent = native
			confirm := inviteHandoff(t, f, "/handoff b")
			if native.called.Load() != 1 {
				t.Fatalf("native work log calls=%d, want 1", native.called.Load())
			}
			if mode == "timeout" && !errors.Is(native.gotCtxErr, context.DeadlineExceeded) {
				t.Fatalf("native work log did not receive deadline: %v", native.gotCtxErr)
			}
			f.command(f.b, f.pb, "b-chat", confirm)
			prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
			if prepared == prior || !prepared.hasRecoveryContext() {
				t.Fatal("fallback did not prepare a handoff session")
			}
			for _, want := range []string{"ORIGINAL_REQUIREMENT", "WORK_ALREADY_DONE"} {
				if !strings.Contains(prepared.RecoveryContext, want) {
					t.Errorf("local fallback missing %q: %s", want, prepared.RecoveryContext)
				}
			}
			for _, forbidden := range []string{"TOOL_RESULT", "NESTED_TRANSCRIPT", "example-private-value"} {
				if strings.Contains(prepared.RecoveryContext, forbidden) {
					t.Errorf("local fallback leaked %q", forbidden)
				}
			}
			notice := strings.Join(f.pb.getSent(), "\n")
			if !strings.Contains(notice, f.b.i18n.T(MsgRecoveryChatOnly)) || !prepared.RecoveryTruncated {
				t.Fatalf("fallback notice/truncation incorrect: %s truncated=%v", notice, prepared.RecoveryTruncated)
			}
		})
	}
}

func TestHandoffRejectsWhenNativeAndLocalBothEmpty(t *testing.T) {
	f, source, prior := handoffFixture(t)
	native := &nativeWorkLogAgent{liveTestAgent: f.a.agent.(*liveTestAgent), log: SessionWorkLog{}}
	f.a.agent = native
	source.ClearHistory()
	f.command(f.a, f.pa, "a-chat", "/handoff b")
	if native.called.Load() != 1 {
		t.Fatalf("native work log calls=%d, want 1", native.called.Load())
	}
	f.rm.mu.RLock()
	pending := len(f.rm.handoffs)
	f.rm.mu.RUnlock()
	if pending != 0 || len(f.pb.getSent()) != 0 || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
		t.Fatal("empty source leaked an invitation or altered the target")
	}
	if !strings.Contains(strings.Join(f.pa.getSent(), "\n"), "No readable context") {
		t.Fatalf("sender was not told that source work log is empty: %v", f.pa.getSent())
	}
}
