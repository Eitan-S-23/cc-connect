package antigravity

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/tests/testcli"
)

func TestAgyStderrRemainsReadableAfterProcessExit(t *testing.T) {
	const diagnostic = "provider request failed"
	path := testcli.New(t, testcli.Fixture{Stderr: diagnostic, ExitCode: 1})
	cmd := exec.CommandContext(t.Context(), path)
	cmd.Dir = t.TempDir()
	stdout, stderr, err := startAntigravityCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdout.Close()
		_ = stderr.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if _, err = io.Copy(io.Discard, stdout); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err == nil {
		t.Fatal("fixture did not fail")
	}
	raw, err := io.ReadAll(stderr)
	if err != nil || !strings.Contains(string(raw), diagnostic) {
		t.Fatalf("process reaping discarded buffered stderr: text=%q error=%v", raw, err)
	}
}

func TestAgyInheritedStderrDoesNotBlockTurnCompletion(t *testing.T) {
	for _, code := range []int{0, 1} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			path := testcli.New(t, testcli.Fixture{Stdout: []string{"output"}, ExitCode: code})
			s, err := newAntigravitySession(t.Context(), path, nil, t.TempDir(), "", "plan", "original", nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			ctx, cancel := context.WithCancel(s.ctx)
			t.Cleanup(cancel)
			cmd := exec.CommandContext(ctx, path)
			cmd.WaitDelay = 50 * time.Millisecond
			cmd.Dir = s.workDir
			stdout, unusedStderr, err := startAntigravityCommand(cmd)
			if err != nil {
				t.Fatal(err)
			}
			_ = unusedStderr.Close()
			stderr, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = writer.Close(); _ = stderr.Close() })
			if _, err = io.WriteString(writer, "provider request failed\n"); err != nil {
				t.Fatal(err)
			}
			s.BeginRetryWork()
			s.wg.Add(1)
			go s.readLoop(ctx, cancel, cmd, stdout, stderr, nil)
			finished := make(chan struct{})
			go func() { s.wg.Wait(); close(finished) }()
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("inherited stderr kept the turn running after process exit")
			}
			terminal := collectTurnTerminalEvents(t, s)
			if len(terminal) != 1 || terminal[0].Type != core.EventError || terminal[0].SessionID != "original" || terminal[0].Error == nil {
				t.Fatal("unconfirmed stderr produced success or lost conversation identity", terminal)
			}
			if code == 1 && !strings.Contains(terminal[0].Error.Error(), "provider request failed") {
				t.Fatal("inherited stderr lost the captured diagnostic", terminal)
			}
		})
	}
}
