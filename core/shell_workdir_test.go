package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type shellProgressPlatform struct {
	stubPlatformEngine
	releaseFile string
}

func (p *shellProgressPlatform) Send(ctx context.Context, replyCtx any, content string) error {
	if err := p.stubPlatformEngine.Send(ctx, replyCtx, content); err != nil {
		return err
	}
	if strings.HasPrefix(content, "\u23f3 ") {
		return os.WriteFile(p.releaseFile, nil, 0o600)
	}
	return nil
}

func TestCmdShell_WaitsForFinalWorkDirAfterProgress(t *testing.T) {
	if releaseFile := os.Getenv("CC_SHELL_WORKDIR_RELEASE"); releaseFile != "" {
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(releaseFile); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(2)
			}
			time.Sleep(10 * time.Millisecond)
		}
		wd, err := os.Getwd()
		if err != nil {
			os.Exit(2)
		}
		fmt.Println(wd)
		os.Exit(0)
	}
	workDir := t.TempDir()
	e, p := newShellWorkDirFixture(t, &stubWorkDirAgent{workDir: workDir})
	msg := &Message{SessionKey: "test:shell:user", Content: "/shell pwd", ReplyCtx: "ctx"}
	e.cmdShell(p, msg, msg.Content)

	output := waitForShellResult(t, &p.stubPlatformEngine)
	if !strings.Contains(output, workDir) && !strings.Contains(output, normalizeWorkspacePath(workDir)) {
		t.Fatalf("expected final working directory, got %q", output)
	}
	sent := p.getSent()
	if len(sent) != 2 || !strings.HasPrefix(sent[0], "\u23f3 ") {
		t.Fatalf("expected progress before final result, got %q", sent)
	}
}

func newShellWorkDirFixture(t *testing.T, agent Agent) (*Engine, *shellProgressPlatform) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	releaseFile := filepath.Join(t.TempDir(), "release")
	t.Setenv("CC_SHELL_WORKDIR_RELEASE", releaseFile)
	p := &shellProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, releaseFile: releaseFile}
	e := NewEngine("test", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	e.SetShell(self, "-test.run=^TestCmdShell_WaitsForFinalWorkDirAfterProgress$", "")
	return e, p
}

func waitForShellResult(t *testing.T, p *stubPlatformEngine) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		sent := p.getSent()
		if len(sent) > 0 {
			output := sent[len(sent)-1]
			if strings.HasPrefix(output, "\u2705 ") {
				return output
			}
			if !strings.HasPrefix(output, "\u23f3 ") {
				t.Fatalf("shell command failed: %q", output)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for final shell response, got %q", sent)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
