package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestManagedSkillsRegisteredAgentHomes(t *testing.T) {
	for _, name := range retryContractNames() {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && (name == "tmux" || name == "iflow") {
				t.Skip("requires Unix terminal")
			}
			home := t.TempDir()
			for _, key := range []string{"HOME", "USERPROFILE"} {
				t.Setenv(key, home)
			}
			for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR"} {
				t.Setenv(key, filepath.Join(home, key))
			}
			a, dir := newRetryContractAgent(t, name)
			expectedHome := home
			explicitNativeHome := false
			// Retry fixtures explicitly isolate these native stores from HOME.
			switch name {
			case "codex", "codex-app-server":
				expectedHome = filepath.Join(dir, "codex-home")
				explicitNativeHome = true
			case "claudecode":
				expectedHome = filepath.Join(dir, "claude-config")
				explicitNativeHome = true
			}
			if p, ok := a.(core.ManagedSkillProvider); ok {
				root := p.ManagedSkillDir("")
				rel, err := filepath.Rel(expectedHome, root)
				if err != nil || !filepath.IsLocal(rel) || filepath.Base(root) != "skills" {
					t.Fatalf("unexpected home %s", root)
				}
				if explicitNativeHome {
					if root != filepath.Join(expectedHome, "skills") {
						t.Fatalf("%s skills did not use the explicit native home: %s", name, root)
					}
				}
			}
			e := core.NewEngine("fixture", a, nil, "", core.LangEnglish)
			t.Cleanup(func() {
				if err := e.Stop(); err != nil {
					t.Error(err)
				}
			})
			e.EnableManagedSkills(core.NewManagedSkills("test"))
			for _, want := range []string{"cc-connect", "cc-connect-relay"} {
				if p, ok := a.(core.ManagedSkillProvider); ok {
					if _, err := os.Stat(filepath.Join(p.ManagedSkillDir(""), want, "SKILL.md")); err != nil {
						t.Fatal(err)
					}
				}
				found := false
				for _, s := range e.ListSkills() {
					if s.Name == want {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing bridge entry %s", want)
				}
			}
		})
	}
}

func TestManagedSkillsCLI(t *testing.T) {
	if topLevelCommandHandlers["skills"] == nil {
		t.Fatal("missing handler")
	}
	for _, ref := range []string{"", "queue", "worker", "recovery", "permissions", "delegation"} {
		args := []string{"get", "relay"}
		if ref != "" {
			args = append(args, "--reference", ref)
		}
		text, err := skillsCommand(args)
		if err != nil || len(text) > 2000 || !strings.Contains(text, "relay") {
			t.Fatal(ref, text, err)
		}
	}
	if text, err := skillsCommand([]string{"get", "cc-connect"}); err != nil || !strings.Contains(text, "timer add") {
		t.Fatal(text, err)
	}
	for _, args := range [][]string{{"get", "relay", "--reference", "../go.mod"}, {"get", "unknown"}, {"get", "cc-connect", "--reference", "worker"}, {"refresh", "--path", "x"}} {
		if _, err := skillsCommand(args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestManagedSkillsUsageErrorsPointToHelp(t *testing.T) {
	_, skillErr := skillsCommand([]string{"refresh", "--project"})
	_, queueErr := parseRelayQueue([]string{"add", "task"}, func(string) string { return "fixture" })
	for command, err := range map[string]error{"skills": skillErr, "relay queue": queueErr} {
		if err == nil || !strings.Contains(err.Error(), "cc-connect "+command+" --help") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: expected a single-line usage error pointing to help, got %v", command, err)
		}
	}
}

func TestRelayQueueCLIParsing(t *testing.T) {
	env := func(key string) string { return map[string]string{"CC_PROJECT": "a", "CC_SESSION_KEY": "chat"}[key] }
	fields, err := parseRelayQueue([]string{"add", "task", "request", "two words"}, env)
	if err != nil || fields["session_key"] != "chat" || fields["from"] != "a" || fields["text"] != "two words" || fields["reference"] != "request" || fields["operation"] != "queue-add" {
		t.Fatal(fields, err)
	}
	for _, op := range []string{"pause", "resume", "first", "remove"} {
		fields, err := parseRelayQueue([]string{op, "id"}, env)
		if err != nil || fields["operation"] != "queue-"+op || fields["task_id"] != "id" {
			t.Fatal(fields, err)
		}
	}
	if _, err := parseRelayQueue([]string{"list"}, func(string) string { return "" }); err == nil {
		t.Fatal("missing route accepted")
	}
	for _, args := range [][]string{{"list", "--from", "b"}, {"add", "a", "message"}, {"pause"}, {"remove", ""}, {"run", "id"}} {
		if _, err := parseRelayQueue(args, env); err == nil {
			t.Fatal(args)
		}
	}
}
