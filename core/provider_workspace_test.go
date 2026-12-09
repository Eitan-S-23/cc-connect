package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCUJ_H5_ProviderCardsAndTextStayInWorkspace(t *testing.T) {
	p := &stubPlatformEngine{n: "feishu"}
	providers := []ProviderConfig{{Name: "project-default"}, {Name: "workspace-green"}, {Name: "workspace-blue"}}
	global := &stubProviderAgent{providers: providers, active: "project-default"}
	dir := t.TempDir()
	e := NewEngine("test", global, []Platform{p}, filepath.Join(dir, "sessions.json"), LangEnglish)
	t.Cleanup(e.cancel)
	e.SetMultiWorkspace(dir, filepath.Join(dir, "bindings.json"))
	e.SetProviderSaveFunc(func(string) error { t.Error("workspace switch wrote project config"); return nil })
	add := func(channel string) string {
		wsDir := normalizeWorkspacePath(t.TempDir())
		e.workspaceBindings.Bind("project:test", channel, channel, wsDir)
		ws := e.workspacePool.GetOrCreate(wsDir)
		ws.agent = &stubProviderAgent{providers: providers, active: "project-default"}
		ws.sessions = NewSessionManager(filepath.Join(wsDir, "sessions.json"))
		return "feishu:" + channel + ":user"
	}
	a, b := add("channel-a"), add("channel-b")
	command := func(key, content string) {
		e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "feishu", UserID: "user", ReplyCtx: "ctx", Content: content})
	}
	if card := e.handleCardNav("act:/provider workspace-green", a); card == nil || !strings.Contains(card.RenderText(), "Active provider: **workspace-green**") {
		t.Fatalf("card switch did not render workspace A: %+v", card)
	}
	command(b, "/provider switch workspace-blue")
	command(a, "/provider current")
	command(b, "/provider current")
	sent := p.getSent()
	if len(sent) < 2 || !strings.Contains(sent[len(sent)-2], "workspace-green") || !strings.Contains(sent[len(sent)-1], "workspace-blue") {
		t.Fatalf("providers leaked between workspaces: %v", sent)
	}
	if card := e.handleCardNav("act:/provider clear", a); card == nil || strings.Contains(card.RenderText(), "Active provider:") {
		t.Fatalf("card clear did not clear workspace A: %+v", card)
	}
	command(a, "/provider current")
	command(b, "/provider current")
	sent = p.getSent()
	if !strings.Contains(sent[len(sent)-2], e.i18n.T(MsgProviderNone)) || !strings.Contains(sent[len(sent)-1], "workspace-blue") {
		t.Fatalf("card clear leaked between workspaces: %v", sent)
	}
	if global.active != "project-default" {
		t.Fatalf("project default changed: %s", global.active)
	}
}

type perTurnReasoningAgent struct{ stubModelModeAgent }

func (*perTurnReasoningAgent) ReasoningEffortAppliesPerTurn() bool { return true }

func TestReasoningPerTurnPreservesLiveConversation(t *testing.T) {
	p := &stubPlatformEngine{n: "plain"}
	agent := &perTurnReasoningAgent{}
	e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	storePath := filepath.Join(t.TempDir(), "state.json")
	e.SetProjectStateStore(NewProjectStateStore(storePath))
	const key = "test:conversation:user"
	s := e.sessions.GetOrCreateActive(key)
	s.SetAgentSessionID("original-conversation", "fixture")
	s.AddHistory("user", "original question")
	s.AddHistory("assistant", "original answer")
	lock, ok := s.TryLock()
	if !ok {
		t.Fatal("cannot start the existing turn")
	}
	defer s.Unlock(lock)
	state := &interactiveState{agentSession: &stubAgentSession{}, busySession: s}
	e.interactiveStates[key] = state
	e.cmdReasoning(p, &Message{SessionKey: key, ReplyCtx: "ctx"}, []string{"high"})
	if got := NewProjectStateStore(storePath).AgentPreferences(agent.Name(), "").ReasoningEffort; got != "high" {
		t.Fatalf("saved reasoning = %q, want high", got)
	}
	if s.GetAgentSessionID() != "original-conversation" || s.HistoryLen() != 2 || !s.Busy() || e.interactiveStates[key] != state {
		t.Fatal("reasoning command interrupted the live conversation")
	}
	e.handleCardNav("act:/reasoning low", key)
	if agent.GetReasoningEffort() != "low" || s.GetAgentSessionID() != "original-conversation" || s.HistoryLen() != 2 || !s.Busy() || e.interactiveStates[key] != state {
		t.Fatal("reasoning card did not preserve the live conversation")
	}
}
