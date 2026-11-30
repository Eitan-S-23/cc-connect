//go:build windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"golang.org/x/sys/windows"
)

// Run only in the archived source of the old release. It uses the real
// supervisor and startup code with synthetic state, not Task Scheduler.
func TestWindowsLegacyInterruptedUpgradeRecovery(t *testing.T) {
	const version = "v1.5.1-beta.7+model-refresh.2"
	root := t.TempDir()
	config := filepath.Join(root, "fixture.json")
	binary := filepath.Join(root, "bot.exe")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	makeImage := func(v string) []byte {
		return append(append([]byte(nil), image...), []byte(fixtureMarker+v+"\n")...)
	}
	state := map[string]string{"fixture.json": "synthetic configuration", "sessions.json": "synthetic history", "cron.json": "synthetic jobs"}
	for name, content := range state {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(binary, makeImage("A"), 0o700); err != nil {
		t.Fatal(err)
	}
	tx, err := core.InstallUpdateTransaction(binary, makeImage(version), "fork-"+version)
	if err != nil {
		t.Fatal(err)
	}
	active := restartDirectory(config)
	archive := filepath.Join(root, ".restart-failure-evidence")
	if filepath.Dir(active) != root || filepath.Dir(archive) != root {
		t.Fatal("restart evidence paths escaped the fixture")
	}
	if err := os.Mkdir(active, 0o700); err != nil {
		t.Fatal(err)
	}
	plan := restartPlan{ID: strings.Repeat("1", 32), Config: config, DataDir: root, Binary: binary, ControllerBinary: tx.Backup(), SHA256: tx.SHA256, Version: tx.Version}
	failure := restartResult{ID: plan.ID, Error: "stop timeout: old task/processes did not exit; replacement not started"}
	for name, value := range map[string]any{"plan.json": plan, "result.json": failure, "shutdown-ready.json": restartResult{ID: plan.ID}} {
		if err := writeRestartJSON(filepath.Join(active, name), value); err != nil {
			t.Fatal(err)
		}
	}

	first, stop := startInterruptedUpgradeFixture(t, binary, config)
	if first.Version != version || first.SHA256 != tx.SHA256 || !strings.Contains(first.Error, failure.Error) {
		t.Fatalf("expected the first boot to retain the original failure: %+v", first)
	}
	if next, err := core.InstallUpdateTransaction(binary, makeImage("C"), "C"); err == nil || next != nil || !strings.Contains(err.Error(), "has not been activated") {
		t.Fatalf("expected next install to be blocked: %v, %v", next, err)
	}
	t.Log("old .2 booted the matching image but left the receipt pending; next install blocked")
	stop()

	// Preserve the completed failure, never edit receipt.json. The original
	// startup path must perform activation after the next verified boot.
	for _, path := range []string{active, archive} {
		if err := core.CheckUpdatePath(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(active, archive); err != nil {
		t.Fatal(err)
	}
	next, _ := startInterruptedUpgradeFixture(t, binary, config)
	if next.Error != "" || next.Version != first.Version || next.SHA256 != first.SHA256 || next.Main == first.Main || next.Supervisor == first.Supervisor {
		t.Fatalf("same binary did not start cleanly with new identities: %+v", next)
	}
	if pending, err := core.PendingUpdate(binary); pending != nil || err != nil {
		t.Fatalf("startup did not clear the pending installation: %v, %v", pending, err)
	}
	var receipt core.UpdateTransaction
	if err := readRestartJSON(filepath.Join(tx.Directory(), "receipt.json"), &receipt); err != nil || receipt.State != "healthy" || receipt.SHA256 != tx.SHA256 {
		t.Fatalf("same receipt was not activated by startup: state %q, error %v", receipt.State, err)
	}
	if digest, err := core.ExecutableSHA256(tx.Backup()); digest != tx.PreviousSHA256 || err != nil {
		t.Fatalf("previous binary changed: %v", err)
	}
	var archived restartResult
	if err := readRestartJSON(filepath.Join(archive, "result.json"), &archived); err != nil || archived != failure {
		t.Fatalf("failed controller evidence was not retained: %+v, %v", archived, err)
	}
	for name, want := range state {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Fatalf("changed %s: %q, %v", name, got, err)
		}
	}
	t.Log("restarted the exact .2 image; startup verified the checksum and marked its own receipt healthy, with evidence and state preserved")
}

func startInterruptedUpgradeFixture(t *testing.T, exe, config string) (restartReady, func()) {
	t.Helper()
	cmd := exec.Command(exe, "_daemon-supervise", "--config", config)
	cmd.Dir = filepath.Dir(config)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var ready restartReady
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("stop isolated supervisor: %v", err)
		}
		_ = cmd.Wait()
		if ready.Main.PID != 0 {
			waitFixtureProcessesExit(t, ready)
		}
	}
	t.Cleanup(stop)
	id, err := identifyProcess(uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(cmd.Dir, "fixture-ready.json")
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var state restartReady
		if readRestartJSON(readyPath, &state) == nil && state.Supervisor == id {
			ready = state
			return ready, stop
		}
	}
	log, _ := os.ReadFile(filepath.Join(cmd.Dir, "supervisor.log"))
	t.Fatalf("old supervisor did not start isolated fixture: %s", log)
	return restartReady{}, nil
}
