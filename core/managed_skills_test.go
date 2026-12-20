package core

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type nativeSkillAgent struct {
	stubAgent
	dir string
}

func (a *nativeSkillAgent) ManagedSkillDir(string) string { return a.dir }
func (a *nativeSkillAgent) SkillDirs() []string           { return []string{a.dir} }

func TestManagedSkillUpgradeRepairAndPreservation(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".private", "skills")
	agent := &nativeSkillAgent{dir: dir}
	old := NewManagedSkills("beta.old")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status := old.ensure(agent, "", false); status["cc-connect"] != "installed" || status["cc-connect-relay"] != "installed" {
				t.Errorf("unexpected results %v", status)
			}
		}()
	}
	wg.Wait()
	path := func(name string) string { return filepath.Join(dir, name, "SKILL.md") }
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(path(name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	original := read("cc-connect-relay")
	if !unmodifiedSkill(original) || !bytes.Contains(original, []byte("beta.old")) {
		t.Fatal("missing managed version")
	}
	custom := bytes.Replace(original, []byte("Delegate"), []byte("Local override"), 1)
	if err := os.WriteFile(path("cc-connect-relay"), custom, 0600); err != nil {
		t.Fatal(err)
	}
	e := NewEngine("a", agent, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	session := e.sessions.GetOrCreateActive("chat")
	session.SetAgentSessionID("keep-session", "stub")
	session.AddHistory("user", "keep-history")
	m := NewManagedSkills("beta.new")
	e.EnableManagedSkills(m)
	status := m.ensure(agent, "", false)
	if status["cc-connect"] != "updated" || status["cc-connect-relay"] != "custom" || !bytes.Equal(read("cc-connect-relay"), custom) || !bytes.Contains(read("cc-connect"), []byte("beta.new")) {
		t.Fatal(status)
	}
	if session.GetAgentSessionID() != "keep-session" || len(session.GetHistory(5)) != 1 || len(e.ListSkills()) != 3 {
		t.Fatal("upgrade changed session or registry")
	}
	if s := e.skills.Resolve("cc-connect-relay-builtin"); s == nil || !strings.Contains(s.Prompt, "relay share targets") {
		t.Fatal("lost embedded guide on name conflict")
	}
	if s := e.skills.Resolve("cc-connect-relay"); s == nil || !strings.Contains(s.Description, "Local override") {
		t.Fatal("shadowed user skill")
	}
	if err := os.Remove(path("cc-connect")); err != nil {
		t.Fatal(err)
	}
	server := &APIServer{engines: map[string]*Engine{"a": e}}
	for _, tc := range []struct {
		body     string
		code     int
		contains string
	}{
		{`{"project":"a"}`, 200, "updated"}, {`{"project":"missing","refresh":true}`, 404, "not found"},
		{`{"project":"a","refresh":true}`, 200, "installed"}, {`{"refresh":true}`, 200, "current"},
	} {
		w := httptest.NewRecorder()
		server.handleManagedSkills(w, httptest.NewRequest("POST", "/skills/managed", strings.NewReader(tc.body)))
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.contains) || strings.Contains(w.Body.String(), dir) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if !bytes.Equal(read("cc-connect-relay"), custom) || !unmodifiedSkill(read("cc-connect")) {
		t.Fatal("failed to preserve user edits or repair missing skill")
	}
	other := &nativeSkillAgent{dir: filepath.Join(home, "other", "skills")}
	agent.dir = other.dir
	w := httptest.NewRecorder()
	server.handleManagedSkills(w, httptest.NewRequest("POST", "/skills/managed", strings.NewReader("{}")))
	if _, err := os.Stat(other.dir); !os.IsNotExist(err) || !strings.Contains(w.Body.String(), "unchecked") {
		t.Fatal("status must not install in a changed home")
	}
	if m.ensure(other, "", false)["cc-connect"] != "installed" {
		t.Fatal("missed second home")
	}
}

func TestManagedSkillRefusesLinkedAndUnmanagedFiles(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "skills")
	sub := filepath.Join(dir, "cc-connect")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "SKILL.md"), []byte("hand written"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := installBridgeSkill(dir, bridgeSkills[0], "new"); err != nil || result != "custom" {
		t.Fatal(result, err)
	}
	outside := filepath.Join(home, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "cc-connect-relay")); err != nil {
		t.Skip(err)
	}
	if _, err := installBridgeSkill(dir, bridgeSkills[1], "new"); err == nil {
		t.Fatal("installed through symlink")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestManagedSkillEmbeddedFallbackAndRoleHints(t *testing.T) {
	e := NewEngine("a", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	e.EnableManagedSkills(NewManagedSkills("new"))
	if len(e.ListSkills()) != 2 || e.skills.Resolve("cc_connect_relay") == nil {
		t.Fatal("missing embedded fallback")
	}
	st := &interactiveState{}
	if p := e.withSkillHint(st, &Message{}, "/compact"); p != "/compact" {
		t.Fatal(p)
	}
	if p := e.withSkillHint(st, &Message{}, "hello"); !strings.Contains(p, "skills get relay") || len(p) > 360 {
		t.Fatal(p)
	}
	if p := e.withSkillHint(st, &Message{}, "second"); p != "second" {
		t.Fatal(p)
	}
	turn := &relayTurn{boundary: RelayReadOnly}
	if p := e.withSkillHint(st, &Message{relayTurn: turn}, "task"); !strings.Contains(p, "readonly") || strings.Contains(p, "skills get") {
		t.Fatal(p)
	}
	msg := &Message{relayFollowup: func(bool) string { return "work" }}
	if p := e.withSkillHint(st, msg, "work"); !strings.Contains(p, "supervisor") || !strings.HasSuffix(p, "work") {
		t.Fatal(p)
	}
}
