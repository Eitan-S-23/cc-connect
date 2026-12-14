package codex

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Run the test binary as both the CLI and a background service which keeps
// inherited output handles open until the test explicitly releases it.
func TestCodexPipeHelper(t *testing.T) {
	if os.Getenv("CC_CODEX_PIPE_HELPER") != "1" {
		return
	}
	if slices.Contains(os.Args, "holder") {
		for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat("stop"); err == nil {
				if err := os.WriteFile("stopped", nil, 0600); err != nil {
					os.Exit(2)
				}
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(3)
	}
	if slices.Contains(os.Args, "resume") {
		if !slices.Contains(os.Args, "pipe-thread") {
			os.Exit(4)
		}
		fmt.Print(`{"type":"turn.completed"}`) // Last event without a newline.
	} else {
		holder := exec.Command(os.Args[0], "-test.run=^TestCodexPipeHelper$", "--", "holder")
		holder.Stdout, holder.Stderr = os.Stdout, os.Stderr
		if err := holder.Start(); err != nil {
			os.Exit(5)
		}
		fmt.Println(`{"type":"thread.started","thread_id":"pipe-thread"}`)
		fmt.Fprintln(os.Stderr, "diagnostic from successful CLI")
		fmt.Println(`{"type":"turn.completed"}`)
	}
	os.Exit(0)
}

func TestSend_InheritedOutputHandles(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	args := []string{"-test.run=^TestCodexPipeHelper$", "--"}
	env := []string{"CC_CODEX_PIPE_HELPER=1", "CODEX_HOME=" + dir}
	cs, err := newCodexSession(context.Background(), bin, args, dir, "", "", "", "", "", env, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0600); err != nil {
			t.Error(err)
		}
		if err := cs.Close(); err != nil {
			t.Error(err)
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(filepath.Join(dir, "stopped")); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("background service did not survive session close")
	})
	if err := cs.Send("start service", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	waitForDoneResult(t, cs.Events())
	if cs.CurrentSessionID() != "pipe-thread" {
		t.Fatal("missing thread ID before follow-up")
	}
	next := make(chan error, 1)
	go func() { next <- cs.Send("follow up", "", nil, nil) }()
	select {
	case err := <-next:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("inherited pipes blocked the follow-up after CLI exit")
	}
	waitForDoneResult(t, cs.Events())
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestClose_UnconfirmedWriterKeepsEventsOpenUntilExit(t *testing.T) {
	oldGrace, oldKill := codexSessionCloseTimeout, codexSessionForceKillWait
	codexSessionCloseTimeout, codexSessionForceKillWait = time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		codexSessionCloseTimeout, codexSessionForceKillWait = oldGrace, oldKill
	})
	cs, err := newCodexSession(context.Background(), "codex", nil, t.TempDir(), "", "", "", "", "", nil, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cs.wg.Add(1)
	closed := make(chan error, 1)
	go func() { closed <- cs.Close() }()
	select {
	case err := <-closed:
		if err == nil {
			t.Error("unconfirmed shutdown must return an error to the engine")
		}
	case <-time.After(6 * time.Second):
		t.Error("shutdown did not respect the deadline")
	}
	select {
	case <-cs.Events():
		t.Error("event channel closed while a sender was still active")
	default:
	}
	cs.wg.Done()
	select {
	case _, ok := <-cs.Events():
		if ok {
			t.Error("unexpected event")
		}
	case <-time.After(time.Second):
		t.Fatal("event channel not closed after sender exit")
	}
}
