package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type speedTestAgent struct {
	stubModelModeAgent
	speed   string
	workDir string
	name    string
}

func (a *speedTestAgent) Name() string {
	if a.name != "" {
		return a.name
	}
	return "speed-test"
}

func (a *speedTestAgent) SetSpeedMode(mode string) { a.speed = mode }
func (a *speedTestAgent) GetSpeedMode() string     { return a.speed }
func (*speedTestAgent) AvailableSpeedModes() []string {
	return []string{"standard", "fast", "ultrafast"}
}
func (a *speedTestAgent) GetWorkDir() string { return a.workDir }

func speedTestEngine(t *testing.T, dir string) (*Engine, *speedTestAgent, *stubPlatformEngine) {
	t.Helper()
	a := &speedTestAgent{workDir: dir}
	p := &stubPlatformEngine{n: "plain"}
	e := NewEngine("speed", a, []Platform{p}, filepath.Join(dir, "sessions.json"), LangEnglish)
	e.SetProjectStateStore(NewProjectStateStore(filepath.Join(dir, "state.json")))
	t.Cleanup(func() { _ = e.Stop() })
	return e, a, p
}

func TestCUJ_SpeedCommandsAndCardsPreserveConversationAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e, a, p := speedTestEngine(t, dir)
	key := "plain:alice"
	session := e.sessions.GetOrCreateActive(key)
	session.SetAgentSessionID("original-thread", a.Name())
	session.AddHistory("user", "keep context")
	e.sessions.Save()
	live := &asyncInputSession{events: make(chan Event), active: true}
	state := &interactiveState{agentSession: live, platform: p}
	e.interactiveStates[key] = state
	for _, step := range []struct{ command, want string }{
		{"/speed fast", "fast"}, {"/ultrafast", "ultrafast"}, {"/ultrafast", "standard"},
		{"/fast on", "fast"}, {"/fast off", "standard"}, {"/speed ultra-fast", "ultrafast"},
	} {
		e.ReceiveMessage(p, &Message{SessionKey: key, UserID: "alice", ReplyCtx: "ctx", Content: step.command})
		if a.speed != step.want {
			t.Fatalf("%s: selected %q, want %q", step.command, a.speed, step.want)
		}
		if e.interactiveStates[key] != state || !live.Alive() || session.GetAgentSessionID() != "original-thread" || session.HistoryLen() != 1 {
			t.Fatal("speed selection disturbed the active conversation")
		}
	}
	card := e.handleAuthenticatedCardNav("act:/speed fast", key, "alice")
	if card == nil || !strings.Contains(card.RenderText(), "next turn") {
		t.Fatal("card did not acknowledge next-turn speed")
	}
	if a.speed != "fast" {
		t.Fatal("card did not select fast")
	}
	_, restored, _ := speedTestEngine(t, dir)
	if restored.speed != "fast" {
		t.Fatal("restart lost speed")
	}
	stored := NewSessionManager(filepath.Join(dir, "sessions.json")).GetOrCreateActive(key)
	if stored.GetAgentSessionID() != "original-thread" || stored.HistoryLen() != 1 {
		t.Fatal("restart lost original conversation")
	}
}

func TestSpeedSaveFailureAndInvalidInputPreserveState(t *testing.T) {
	for _, cardAction := range []bool{false, true} {
		dir := t.TempDir()
		e, a, p := speedTestEngine(t, dir)
		if err := os.Mkdir(filepath.Join(dir, "state.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		var reply string
		if cardAction {
			reply = e.handleAuthenticatedCardNav("act:/speed fast", "plain:alice", "alice").RenderText()
		} else {
			e.ReceiveMessage(p, &Message{SessionKey: "plain:alice", Content: "/speed fast"})
			reply = strings.Join(p.getSent(), "\n")
		}
		if a.speed != "" || e.projectState.AgentPreferences(a.Name(), "").SpeedMode != "" || !strings.Contains(reply, "save") {
			t.Fatalf("failed save changed speed or hid failure: %q", reply)
		}
	}
	dir := t.TempDir()
	e, a, p := speedTestEngine(t, dir)
	for _, command := range []string{"/speed", "/speed turbo", "/speed fast extra", "/fast invalid"} {
		e.ReceiveMessage(p, &Message{SessionKey: "plain:alice", Content: command})
	}
	if a.speed != "" {
		t.Fatal("query or invalid input changed speed")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("query or invalid input wrote preferences")
	}
}

func TestSpeedCommandAliasesHonorDisabledCommandPolicy(t *testing.T) {
	e, a, p := speedTestEngine(t, t.TempDir())
	e.SetDisabledCommands([]string{"speed"})
	for _, command := range []string{"/speed fast", "/fast", "/ultrafast"} {
		e.ReceiveMessage(p, &Message{SessionKey: "plain:alice", Content: command})
	}
	if a.speed != "" || len(p.getSent()) != 3 {
		t.Fatal("speed shortcut bypassed command policy")
	}
	if card := e.handleAuthenticatedCardNav("act:/speed ultrafast", "plain:owner", "alice"); card == nil || !strings.Contains(card.RenderText(), "disabled") || a.speed != "" {
		t.Fatal("speed card bypassed command policy")
	}
	if e.handleCardNav("act:/speed fast", "plain:owner") != nil || a.speed != "" {
		t.Fatal("card without verified actor changed speed")
	}
}

func TestSpeedPreferences_WorkspacesStayIndependentAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	name := "speed-workspace-test"
	RegisterAgent(name, func(opts map[string]any) (Agent, error) {
		workDir, _ := opts["work_dir"].(string)
		speed, _ := opts["speed"].(string)
		return &speedTestAgent{name: name, workDir: workDir, speed: speed}, nil
	})
	makeEngine := func() (*Engine, *speedTestAgent) {
		a := &speedTestAgent{name: name, speed: "standard", workDir: dir}
		e := NewEngine("speed", a, nil, filepath.Join(dir, "sessions.json"), LangEnglish)
		e.SetProjectStateStore(NewProjectStateStore(filepath.Join(dir, "state.json")))
		e.SetMultiWorkspace(dir, filepath.Join(dir, "bindings.json"))
		t.Cleanup(func() { _ = e.Stop() })
		return e, a
	}
	e, root := makeEngine()
	workspaces := []string{normalizeWorkspacePath(t.TempDir()), normalizeWorkspacePath(t.TempDir())}
	for i, workspace := range workspaces {
		key := "plain:" + fmt.Sprint(i) + ":alice"
		e.bindSendWorkDir(key, workspace)
		target := []string{"fast", "ultrafast"}[i]
		card := e.handleSpeedCard(target, key, true)
		if card == nil || !strings.Contains(card.RenderText(), target) {
			t.Fatal("workspace card unavailable")
		}
	}
	if root.speed != "standard" {
		t.Fatal("workspace speed changed project default")
	}
	restarted, _ := makeEngine()
	for i, workspace := range workspaces {
		a, _, err := restarted.getOrCreateWorkspaceAgent(workspace)
		if err != nil {
			t.Fatal(err)
		}
		if a.(SpeedModeSwitcher).GetSpeedMode() != []string{"fast", "ultrafast"}[i] {
			t.Fatal("restart lost workspace speed")
		}
	}
}
