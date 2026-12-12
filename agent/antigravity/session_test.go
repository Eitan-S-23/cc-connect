package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/tests/testcli"
)

func TestResolveAgyHomeDirUsesProjectEnvironment(t *testing.T) {
	daemonHome := t.TempDir()
	projectHome := t.TempDir()
	t.Setenv("HOME", daemonHome)
	t.Setenv("USERPROFILE", daemonHome)

	got, err := resolveAgyHomeDir([]string{"HOME=" + projectHome})
	if err != nil {
		t.Fatalf("resolveAgyHomeDir: %v", err)
	}
	if got != projectHome {
		t.Fatalf("resolved home = %q, want project home %q", got, projectHome)
	}

	got, err = resolveAgyHomeDir([]string{"HOME=old", "HOME=" + projectHome})
	if err != nil {
		t.Fatalf("resolveAgyHomeDir with override: %v", err)
	}
	if got != projectHome {
		t.Fatalf("resolved overridden home = %q, want %q", got, projectHome)
	}
}

func TestAntigravitySession_PermissionBridgeUsesConfiguredHome(t *testing.T) {
	daemonHome := t.TempDir()
	projectHome := t.TempDir()
	t.Setenv("HOME", daemonHome)
	t.Setenv("USERPROFILE", daemonHome)
	projectGemini := filepath.Join(projectHome, ".gemini")
	if err := os.MkdirAll(projectGemini, 0o700); err != nil {
		t.Fatal(err)
	}
	projectEnv := filepath.Join(projectGemini, ".env")
	if err := os.WriteFile(projectEnv, []byte("GEMINI_MODEL=project-only\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := newAntigravitySession(context.Background(), "agy", nil, t.TempDir(), "", "default", "", []string{
		"HOME=" + projectHome,
		"USERPROFILE=" + projectHome,
	}, 0)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()
	if s.permissionBridge == nil {
		t.Fatal("permission bridge = nil")
	}
	projectTemp := filepath.Join(projectGemini, "tmp")
	rel, err := filepath.Rel(projectTemp, s.permissionBridge.rootDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("permission bridge root %q is outside project HOME %q: %v", s.permissionBridge.rootDir, projectTemp, err)
	}
	if _, err := os.Stat(filepath.Join(s.permissionBridge.AgyConfigDir(), ".env")); err != nil {
		t.Fatalf("Agy overlay does not expose project HOME config: %v", err)
	}
}

func TestAgyProjectSessionManagementUsesIsolatedHome(t *testing.T) {
	daemonHome := t.TempDir()
	projectHome := t.TempDir()
	t.Setenv("HOME", daemonHome)
	t.Setenv("USERPROFILE", daemonHome)
	workDir := filepath.Join(t.TempDir(), "agy4")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}

	projectSession := writeAgySessionFixture(t, projectHome, workDir, "project-session", "project prompt")
	daemonSession := writeAgySessionFixture(t, daemonHome, workDir, "daemon-session", "unrelated prompt")
	a := &Agent{
		workDir:   workDir,
		configEnv: []string{"HOME=" + projectHome, "USERPROFILE=" + projectHome},
	}

	sessions, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "project-session" {
		t.Fatalf("ListSessions() = %+v, want only project-session", sessions)
	}
	if got, want := a.GlobalMemoryFile(), filepath.Join(projectHome, ".gemini", "GEMINI.md"); got != want {
		t.Fatalf("GlobalMemoryFile() = %q, want %q", got, want)
	}
	if got, want := a.CommandDirs()[1], filepath.Join(projectHome, ".gemini", "commands"); got != want {
		t.Fatalf("global command directory = %q, want %q", got, want)
	}
	if got, want := a.SkillDirs()[1], filepath.Join(projectHome, ".gemini", "skills"); got != want {
		t.Fatalf("global skill directory = %q, want %q", got, want)
	}

	if err := a.DeleteSession(context.Background(), "project-session"); err != nil {
		t.Fatalf("DeleteSession(project-session): %v", err)
	}
	if _, err := os.Stat(projectSession); !os.IsNotExist(err) {
		t.Fatalf("project session remains after deletion: %v", err)
	}
	if _, err := os.Stat(daemonSession); err != nil {
		t.Fatalf("unrelated daemon session was changed: %v", err)
	}
}

func writeAgySessionFixture(t *testing.T, homeDir, workDir, sessionID, prompt string) string {
	t.Helper()
	projectDir, err := filepath.Abs(workDir)
	if err != nil {
		t.Fatal(err)
	}
	slug := slugify(filepath.Base(projectDir))
	chatsDir := filepath.Join(homeDir, ".gemini", "tmp", slug, "chats")
	if err := os.MkdirAll(chatsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(chatsDir, sessionID+".jsonl")
	header, err := json.Marshal(sessionFile{SessionID: sessionID, ProjectHash: "fixture", StartTime: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	message, err := json.Marshal(sessionLine{Type: "user", Content: []sessionMessagePart{{Text: prompt}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(append(header, '\n'), append(message, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSlugify(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"cc-connect", "cc-connect"},
		{"Daily", "daily"},
		{"My Project", "my-project"},
		{"hello_world", "hello-world"},
		{"Test.123", "test-123"},
		{"---weird---", "weird"},
		{"", "project"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := slugify(tt.input)
			if got != tt.want {
				t.Errorf("slugify(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestNormalizeMode(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"default", "default"},
		{"yolo", "yolo"},
		{"auto", "yolo"},
		{"force", "yolo"},
		{"plan", "plan"},
		{"sandbox", "plan"},
		{"invalid", "default"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := normalizeMode(tt.input)
			if got != tt.want {
				t.Errorf("normalizeMode(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestSession_ContinueSessionTreatedAsFresh(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	s, err := newAntigravitySession(context.Background(), "echo", nil, "/tmp", "", "default", core.ContinueSession, nil, 0)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()

	if got := s.CurrentSessionID(); got != "" {
		t.Errorf("ContinueSession should be treated as fresh: chatID = %q, want empty", got)
	}
}

func TestBuildAntigravityArgs_PromptAtEnd(t *testing.T) {
	s, _ := newAntigravitySession(context.Background(), "echo", []string{"--verbose"}, "/tmp", "", "default", "", nil, 0)
	args := s.buildAntigravityArgs("sid-1", true, "plan", "/tmp/agy-config", "", "What is 1+1?")
	if len(args) < 2 {
		t.Fatalf("args too short: %v", args)
	}
	if args[len(args)-2] != "-p" || args[len(args)-1] != "What is 1+1?" {
		t.Fatalf("expected prompt to be final '-p <prompt>', got: %v", args)
	}
	if !contains(args, "--sandbox") {
		t.Fatalf("expected --sandbox in args, got: %v", args)
	}
	if !contains(args, "--gemini_dir=/tmp/agy-config") || !contains(args, "--print-timeout=24h") {
		t.Fatalf("expected isolated Agy config and extended print timeout, got: %v", args)
	}
	if !contains(args, "--verbose") {
		t.Fatalf("expected configured extra args, got: %v", args)
	}
	if contains(args, "-m") || contains(args, "--model") {
		t.Fatalf("did not expect model flags in args, got: %v", args)
	}
}

func TestAntigravitySession_ResumePassesConversationID(t *testing.T) {
	if os.Getenv("GO_WANT_ANTIGRAVITY_HELPER") == "1" {
		argsPath := os.Getenv("CC_ANTIGRAVITY_ARGS_FILE")
		if argsPath == "" {
			os.Exit(2)
		}
		if err := os.WriteFile(argsPath, []byte(strings.Join(os.Args, "\x00")), 0o600); err != nil {
			os.Exit(2)
		}
		_, _ = io.WriteString(os.Stdout, "ok\n")
		os.Exit(0)
	}

	argsPath := t.TempDir() + string(os.PathSeparator) + "args"
	workDir := t.TempDir()
	s, err := newAntigravitySession(
		context.Background(),
		os.Args[0],
		[]string{"-test.run=TestAntigravitySession_ResumePassesConversationID", "--"},
		workDir,
		"",
		"default",
		"conversation-1",
		[]string{
			"GO_WANT_ANTIGRAVITY_HELPER=1",
			"CC_ANTIGRAVITY_ARGS_FILE=" + argsPath,
		},
		0,
	)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()

	if err := s.Send("second turn", "", nil, nil); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case event := <-s.Events():
		if event.Type != core.EventText {
			t.Fatalf("first event type = %q, want %q", event.Type, core.EventText)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for helper output")
	}
	select {
	case event := <-s.Events():
		if event.Type != core.EventResult || !event.Done {
			t.Fatalf("completion event = %+v, want done EventResult", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for EventResult")
	}

	data, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	args := strings.Split(string(data), "\x00")
	if !contains(args, "--conversation") || !contains(args, "conversation-1") {
		t.Fatalf("resume args = %v, want --conversation conversation-1", args)
	}
	if !contains(args, "-p") || !contains(args, "second turn") {
		t.Fatalf("prompt args = %v, want -p second turn", args)
	}
}

func TestDefaultModeCreatesPermissionBridge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	s, err := newAntigravitySession(context.Background(), "echo", nil, "/tmp", "", "default", "", nil, 0)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()

	if s.permissionBridge == nil {
		t.Fatal("permissionBridge = nil, want default-mode permission bridge")
	}
	if _, err := os.Stat(filepath.Join(s.permissionBridge.AgyConfigDir(), "config", "hooks.json")); err != nil {
		t.Fatalf("stat Agy hook overlay: %v", err)
	}
}

func TestNonDefaultModesDoNotCreatePermissionBridge(t *testing.T) {
	for _, mode := range []string{"yolo", "plan"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())

			s, err := newAntigravitySession(context.Background(), "echo", nil, "/tmp", "", mode, "", nil, 0)
			if err != nil {
				t.Fatalf("newAntigravitySession: %v", err)
			}
			defer func() { _ = s.Close() }()

			if s.permissionBridge != nil {
				t.Fatalf("permissionBridge = %v, want nil", s.permissionBridge)
			}
		})
	}
}

func TestRespondPermissionRequiresDefaultMode(t *testing.T) {
	s, err := newAntigravitySession(context.Background(), "echo", nil, "/tmp", "", "plan", "", nil, 0)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()

	err = s.RespondPermission("req", core.PermissionResult{Behavior: "allow"})
	if err == nil || !strings.Contains(err.Error(), "only available in default mode") {
		t.Fatalf("RespondPermission() error = %v, want default-mode error", err)
	}
}

func TestSendDoesNotHoldStdinOpen(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)

	workDir := t.TempDir()
	cmdPath := testcli.New(t, testcli.Fixture{DrainStdin: true, Stdout: []string{"done"}})

	s, err := newAntigravitySession(context.Background(), cmdPath, nil, workDir, "", "default", "", nil, 2*time.Second)
	if err != nil {
		t.Fatalf("newAntigravitySession: %v", err)
	}
	defer func() { _ = s.Close() }()

	if err := s.Send("hello", "", nil, nil); err != nil {
		t.Fatalf("Send: %v", err)
	}

	deadline := time.After(3 * time.Second)
	var text strings.Builder
	for {
		select {
		case ev := <-s.Events():
			switch ev.Type {
			case core.EventPermissionRequest:
				t.Fatal("unexpected permission request from unstructured stdout")
			case core.EventText:
				text.WriteString(ev.Content)
			case core.EventResult:
				if !strings.Contains(text.String(), "done") {
					t.Fatalf("text = %q, want done", text.String())
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout waiting for agy process to receive stdin EOF")
		}
	}
}

func TestAgyTurnEmitsOneTerminalEvent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
		stderr   string
		wantErr  string
	}{
		{name: "success"},
		{name: "failure with stderr", exitCode: 1, stderr: "provider request failed", wantErr: "provider request failed"},
		{name: "failure without stderr", exitCode: 2, wantErr: "antigravity CLI failed:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := testcli.New(t, testcli.Fixture{Stdout: []string{"output"}, Stderr: tc.stderr, ExitCode: tc.exitCode})
			const sid = "conversation-1"
			s, err := newAntigravitySession(context.Background(), cmd, nil, t.TempDir(), "", "plan", sid, nil, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			if err := s.Send("test turn", "", nil, nil); err != nil {
				t.Fatal(err)
			}

			terminal := collectTurnTerminalEvents(t, s)
			if len(terminal) != 1 {
				t.Fatalf("terminal events = %+v, want exactly one", terminal)
			}
			ev := terminal[0]
			if tc.wantErr == "" {
				if ev.Type != core.EventResult || !ev.Done || ev.SessionID != sid {
					t.Fatalf("terminal event = %+v, want completed result for %q", ev, sid)
				}
			} else if ev.Type != core.EventError || ev.Error == nil || !strings.Contains(ev.Error.Error(), tc.wantErr) {
				t.Fatalf("terminal event = %+v, want error containing %q", ev, tc.wantErr)
			}
		})
	}
}

func TestAgyStdoutFailureStopsChildAndOnlyReportsError(t *testing.T) {
	workDir := t.TempDir()
	path := testcli.New(t, testcli.Fixture{GatePath: filepath.Join(workDir, "unopened-gate")})
	s, err := newAntigravitySession(context.Background(), path, nil, workDir, "", "plan", "conversation-1", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stdout := io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
	s.BeginRetryWork()
	s.wg.Add(1)
	go s.readLoop(ctx, cancel, cmd, stdout, &stderr, nil)
	terminal := collectTurnTerminalEvents(t, s)
	if len(terminal) != 1 || terminal[0].Type != core.EventError || !errors.Is(terminal[0].Error, io.ErrUnexpectedEOF) {
		t.Fatalf("terminal events = %+v, want a single stdout error", terminal)
	}
}

func TestAgyIdleBackgroundReapCompletesStructuredStreamWithoutError(t *testing.T) {
	origGrace := bgIdleGracePeriod
	bgIdleGracePeriod = 50 * time.Millisecond
	t.Cleanup(func() { bgIdleGracePeriod = origGrace })

	workDir := t.TempDir()
	path := testcli.New(t, testcli.Fixture{GatePath: filepath.Join(workDir, "unopened-gate")})
	const sid = "conversation-reap"
	s, err := newAntigravitySession(context.Background(), path, nil, workDir, "", "plan", sid, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	go func() {
		_, _ = io.WriteString(stdoutW, `{"type":"message","role":"assistant","content":"已设置","delta":true}`+"\n")
		_, _ = io.WriteString(stderrW, "root agent idle; waiting up to 24h0m0s for 1 background task(s)\n")
		<-ctx.Done()
		_ = stdoutW.Close()
		_ = stderrW.Close()
	}()

	s.BeginRetryWork()
	s.wg.Add(1)
	go s.readLoop(ctx, cancel, cmd, stdoutR, stderrR, nil)

	terminal := collectTurnTerminalEvents(t, s)
	if len(terminal) != 1 || terminal[0].Type != core.EventResult || !terminal[0].Done || terminal[0].SessionID != sid {
		t.Fatalf("terminal events = %+v, want single done EventResult for %q", terminal, sid)
	}
}

func collectTurnTerminalEvents(t *testing.T, s *antigravitySession) []core.Event {
	t.Helper()
	// Wait for the reader so an extra result cannot arrive after the assertion.
	finished := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn to end")
	}
	var terminal []core.Event
	for len(s.events) > 0 {
		ev := <-s.events
		if ev.Type == core.EventError || ev.Type == core.EventResult {
			terminal = append(terminal, ev)
		}
	}
	return terminal
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if strings.TrimSpace(x) == want {
			return true
		}
	}
	return false
}
