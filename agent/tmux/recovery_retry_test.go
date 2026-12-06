package tmux

import (
	"context"
	"github.com/chenhg5/cc-connect/core"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRecoveryWindowResumesEvenWhenWindowPerSessionDisabled(t *testing.T) {
	a := &Agent{windowPerSession: false, initCmd: "sh"}
	if err := a.ValidateRecoverySession(); err != nil {
		t.Fatal(err)
	}
	id := "cc-recover-123456"
	window, effective := a.windowForSession("fixture", "0", "/repo/work", id)
	if window != id || effective != id {
		t.Fatal("recovered chat resumed the original shared window")
	}
	a.initCmd = ""
	if err := a.ValidateRecoverySession(); err == nil {
		t.Fatal("fresh window cannot run an unknown agent")
	}
}

func TestTerminalRetryRequiresExplicitErrorRatherThanProse(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"Error: HTTP 429 Too Many Requests", true},
		{"```\nAPI Error: rate_limit_error: try again in 10s\n```", false},
		{"HTTP 429 Too Many Requests", true},
		{"I found this example:\nError: HTTP 429 Too Many Requests", false},
		{"The service uses HTTP 429 when rate limits are exceeded.", false},
		{"HTTP 429 is used for rate limits.", false},
		{"Error: HTTP 429\ninsufficient_quota", false},
		{"Error: HTTP 429 insufficient_quota", false},
		{"Error: authentication failed", false},
	} {
		if got := terminalRateLimitError(tc.text) != nil; got != tc.want {
			t.Errorf("%q eligible=%v", tc.text, got)
		}
	}
}

func TestRecoveryCreatesAndResumesRealWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix terminal")
	}
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	socket := "cc-recovery-test-" + core.GenerateToken(12)
	wrapper := "#!/bin/sh\nexec " + shellQuote(bin) + " -L " + shellQuote(socket) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() { _ = exec.Command(bin, "-L", socket, "kill-server").Run() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, bin, "-L", socket, "new-session", "-d", "-s", "fixture", "-n", "original").CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %s %v", out, err)
	}
	a := &Agent{sessionName: "fixture", pane: "original", workDir: dir, autoCreate: true, initCmd: `sh -c 'printf "ready>\n"; while read line; do printf "%s\nready>\n" "$line"; done'`, startupWaitMs: 100, promptPat: `ready>\s*$`, pollMs: 5}
	fresh, err := a.StartRecoverySession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := fresh.CurrentSessionID()
	if !strings.HasPrefix(id, "cc-recover-") {
		t.Fatal("missing distinct recovery window ID", id)
	}
	output, err := capturePane("fixture:" + id)
	// The pane can be running before tmux has painted its first output.
	for err == nil && !strings.Contains(output, "ready>") && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
		output, err = capturePane("fixture:" + id)
	}
	if err != nil || !strings.Contains(output, "ready>") {
		t.Fatalf("init_command did not execute: %q %v", output, err)
	}
	_ = fresh.Close()
	resumed, err := a.StartSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { assert.NoError(t, resumed.Close()) }()
	if resumed.(*tmuxSession).target != "fixture:"+id {
		t.Fatal("reattached original window")
	}
	if err := exec.CommandContext(ctx, "tmux", "kill-window", "-t", "fixture:"+id).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartSession(ctx, id); err == nil {
		t.Fatal("missing recovery window silently recreated/reattached")
	}
	if err := exec.CommandContext(ctx, "tmux", "set-option", "-g", "remain-on-exit", "on").Run(); err != nil {
		t.Fatal(err)
	}
	a.initCmd = "sh -c 'exit 1'"
	if _, err := a.StartRecoverySession(ctx); err == nil {
		t.Fatal("dead init_command pane reported as a live recovery window")
	}
	a.initCmd = "cc-test-missing-executable"
	if err := a.ValidateRecoverySession(); err == nil || !strings.Contains(err.Error(), "executable") {
		t.Fatal("missing executable was accepted", err)
	}
}

func TestRetryPromptMustBeAtEndOfVisibleTerminal(t *testing.T) {
	s := &tmuxSession{promptPat: regexp.MustCompile(`(?m)^ready>$`)}
	if s.retryPromptReady("Error: HTTP 429\nready>\nworking again") {
		t.Fatal("old prompt in terminal output counted as ready for input")
	}
	if !s.retryPromptReady("Error: HTTP 429\nready>\n\n") {
		t.Fatal("actual input prompt not recognized")
	}
}
