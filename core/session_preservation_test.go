package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fallbackPinnedProvider 模拟非严格适配器：声明允许续接失败回退，并记录每次
// StartProviderSession 的会话 ID 与 provider。
type fallbackPinnedProvider struct {
	cujPinnedProvider
	mu     sync.Mutex
	starts []string
}

func (a *fallbackPinnedProvider) AllowThreadResumeFallback() bool { return true }

func (a *fallbackPinnedProvider) recordedStarts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.starts...)
}

func (a *fallbackPinnedProvider) StartProviderSession(_ context.Context, id, name string) (AgentSession, error) {
	a.mu.Lock()
	a.starts = append(a.starts, id+"@"+name)
	a.mu.Unlock()
	if id != "" {
		return nil, errors.New("cannot resume")
	}
	return &cujPinnedSession{newResultAgentSession("fresh session via " + name), "fresh-thread"}, nil
}

func TestCUJ_F1_ProviderResumeFallbackStartsFreshSession(t *testing.T) {
	p := &stubPlatformEngine{n: "plain"}
	a := &fallbackPinnedProvider{}
	a.providers = []ProviderConfig{{Name: "beta"}}
	e := NewEngine("fallback", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("thread-one", a.Name())
	s.SetActiveProvider("beta")
	s.AddHistory("user", "before-fallback")

	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", MessageID: "1", Content: "hello", ReplyCtx: "ctx"})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(a.recordedStarts()) >= 2 && strings.Contains(strings.Join(p.getSent(), " "), "fresh session via beta") && s.GetAgentSessionID() == "fresh-thread" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if starts := a.recordedStarts(); len(starts) != 2 || starts[0] != "thread-one@beta" || starts[1] != "@beta" {
		t.Fatalf("starts = %v, want resume then fresh on the pinned provider", starts)
	}
	if got := strings.Join(p.getSent(), " "); !strings.Contains(got, "fresh session via beta") {
		t.Fatalf("fallback reply missing: %s", got)
	}
	if s.GetAgentSessionID() != "fresh-thread" {
		t.Fatalf("session ID = %q, want fresh-thread", s.GetAgentSessionID())
	}
	if s.GetActiveProvider() != "beta" {
		t.Fatalf("pinned provider lost after fallback: %q", s.GetActiveProvider())
	}
}

// strictPinnedProvider 不实现 ThreadResumeFallback，保持 fail-closed 语义。
type strictPinnedProvider struct {
	cujPinnedProvider
	mu     sync.Mutex
	starts []string
}

func (a *strictPinnedProvider) recordedStarts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.starts...)
}

func (a *strictPinnedProvider) StartProviderSession(_ context.Context, id, name string) (AgentSession, error) {
	a.mu.Lock()
	a.starts = append(a.starts, id+"@"+name)
	a.mu.Unlock()
	return nil, errors.New("cannot resume")
}

func TestCUJ_F1_StrictPinnedProviderResumeFailureKeepsThread(t *testing.T) {
	p := &stubPlatformEngine{n: "plain"}
	a := &strictPinnedProvider{}
	a.providers = []ProviderConfig{{Name: "beta"}}
	e := NewEngine("strict", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("thread-one", a.Name())
	s.SetActiveProvider("beta")
	s.AddHistory("user", "keep-me")

	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "plain", UserID: "user", MessageID: "1", Content: "hello", ReplyCtx: "ctx"})
	deadline := time.Now().Add(3 * time.Second)
	for len(p.getSent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if starts := a.recordedStarts(); len(starts) != 1 || starts[0] != "thread-one@beta" {
		t.Fatalf("starts = %v, strict adapter must not fall back to a fresh session", starts)
	}
	if s.GetAgentSessionID() != "thread-one" || s.HistoryLen() == 0 {
		t.Fatalf("strict adapter dropped thread: id=%q history=%d", s.GetAgentSessionID(), s.HistoryLen())
	}
	if got := strings.Join(p.getSent(), " "); !strings.Contains(got, e.i18n.T("resume_backend_failed")) {
		t.Fatalf("missing strict resume failure notice: %s", got)
	}
}

// preservingReasoningAgent 模拟推理强度需要重启进程但可沿用原会话的适配器。
type preservingReasoningAgent struct{ stubModelModeAgent }

func (a *preservingReasoningAgent) ReasoningEffortPreservesSession() bool { return true }

func TestCUJ_F1_ReasoningKeepsSessionAndRestartsProcess(t *testing.T) {
	p := &stubPlatformEngine{n: "plain"}
	agent := &preservingReasoningAgent{}
	agent.reasoningEfforts = []string{"low", "high"}
	e := NewEngine("reasoning", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("kept-session", "fixture")
	s.AddHistory("user", "original question")
	s.AddHistory("assistant", "original answer")
	state := &interactiveState{agentSession: &stubAgentSession{}}
	e.interactiveStates[key] = state

	e.cmdReasoning(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"high"})
	if s.GetAgentSessionID() != "kept-session" || s.HistoryLen() != 2 {
		t.Fatalf("reasoning change cleared the session: id=%q history=%d", s.GetAgentSessionID(), s.HistoryLen())
	}
	if agent.GetReasoningEffort() != "high" {
		t.Fatalf("reasoning effort = %q, want high", agent.GetReasoningEffort())
	}
	if _, ok := e.interactiveStates[key]; ok {
		t.Fatal("idle process was not restarted after reasoning change")
	}
	if got := strings.Join(p.getSent(), " "); !strings.Contains(got, "Reasoning effort switched to `high`") {
		t.Fatalf("missing session-kept notice: %s", got)
	}
}

func TestCUJ_F1_ReasoningQueuesRestartWhileTurnInFlight(t *testing.T) {
	p := &stubPlatformEngine{n: "plain"}
	agent := &preservingReasoningAgent{}
	agent.reasoningEfforts = []string{"low", "high"}
	e := NewEngine("reasoning-busy", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	const key = "plain:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("kept-session", "fixture")
	s.AddHistory("user", "original question")
	lock, ok := s.TryLock()
	if !ok {
		t.Fatal("cannot start the existing turn")
	}
	defer s.Unlock(lock)
	state := &interactiveState{agentSession: &stubAgentSession{}, busySession: s}
	e.interactiveStates[key] = state

	e.cmdReasoning(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"high"})
	if s.GetAgentSessionID() != "kept-session" || s.HistoryLen() != 1 {
		t.Fatal("queued reasoning change cleared the session")
	}
	if !state.restartAfterTurn {
		t.Fatal("restart was not deferred until the turn finishes")
	}
	if e.interactiveStates[key] != state {
		t.Fatal("in-flight process state was replaced")
	}
	if got := strings.Join(p.getSent(), " "); !strings.Contains(got, "new setting takes effect once it finishes") {
		t.Fatalf("missing queued notice: %s", got)
	}
}

func TestRemoveProviderRebindsActiveAndUnpinsSessions(t *testing.T) {
	agent := &stubModelModeAgent{providers: []ProviderConfig{{Name: "alpha"}, {Name: "beta"}, {Name: "gamma"}}, active: "gamma"}
	e := NewEngine("remove", agent, []Platform{&stubPlatformEngine{n: "plain"}}, "", LangEnglish)
	t.Cleanup(e.cancel)
	s := e.sessions.GetOrCreateActive("plain:user")
	s.SetActiveProvider("alpha")

	// 删除排在 active 前面的 provider 后，active 必须仍按名称绑定到 gamma，
	// 不能被旧下标静默切到 beta。
	if err := e.removeProvider(agent, "alpha", []ProviderConfig{{Name: "beta"}, {Name: "gamma"}}); err != nil {
		t.Fatal(err)
	}
	if agent.GetActiveProvider() == nil || agent.GetActiveProvider().Name != "gamma" {
		t.Fatalf("active provider = %+v, want gamma", agent.GetActiveProvider())
	}
	if s.GetActiveProvider() != "" {
		t.Fatalf("session stayed pinned to removed provider: %q", s.GetActiveProvider())
	}

	// 删除当前 active provider 时回退到剩余列表第一个。
	s.SetActiveProvider("gamma")
	if err := e.removeProvider(agent, "gamma", []ProviderConfig{{Name: "beta"}}); err != nil {
		t.Fatal(err)
	}
	if agent.GetActiveProvider() == nil || agent.GetActiveProvider().Name != "beta" {
		t.Fatalf("active provider = %+v, want beta fallback", agent.GetActiveProvider())
	}
	if s.GetActiveProvider() != "" {
		t.Fatalf("session stayed pinned to removed active provider: %q", s.GetActiveProvider())
	}
}
