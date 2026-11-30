//go:build windows

package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"golang.org/x/sys/windows"
)

const fixtureTaskInstance = "{12345678-1234-1234-1234-123456789ABC}"

func TestWindowsSupervisorRetiresAfterCommittedRestart(t *testing.T) {
	self, err := identifyProcess(uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"same-version", "upgrade"} {
		t.Run(name, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "fixture.toml")
			dir := restartDirectory(config)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(dir, "current.exe")
			plan := restartPlan{ID: "fixture", Config: config, Binary: binary, ControllerBinary: binary, Supervisor: self, Created: time.Now(), Timeout: time.Second}
			if name == "upgrade" {
				plan.ControllerBinary = filepath.Join(dir, "previous.exe")
			}
			if err := writeRestartJSON(filepath.Join(dir, "plan.json"), plan); err != nil {
				t.Fatal(err)
			}
			cfg := SupervisorConfig{ConfigPath: config}
			if retire, err := waitForCommittedRestart(cfg); err != nil || retire {
				t.Fatalf("supervisor retired before the committed shutdown: %t, %v", retire, err)
			}
			ready := filepath.Join(dir, "shutdown-ready.json")
			if err := writeRestartJSON(ready, restartResult{ID: "different-plan"}); err != nil {
				t.Fatal(err)
			}
			if retire, err := waitForCommittedRestart(cfg); err != nil || retire {
				t.Fatalf("supervisor accepted another plan's shutdown: %t, %v", retire, err)
			}
			if err := writeRestartJSON(ready, restartResult{ID: plan.ID}); err != nil {
				t.Fatal(err)
			}
			if retire, err := waitForCommittedRestart(cfg); err != nil || !retire {
				t.Fatalf("committed restart waited for its own controller result: %t, %v", retire, err)
			}
		})
	}
}

func TestRecoveredUpgradeRequiresNewIdentitiesAndVerifiedBinary(t *testing.T) {
	config, binary := `C:\fixture\config.toml`, `C:\fixture\bot.exe`
	plan := restartPlan{
		Config: config, Binary: binary, ControllerBinary: `C:\fixture\previous.exe`,
		Version: "fork-v1.2.3", SHA256: "expected-digest",
		Main: processIdentity{PID: 1, Created: 2}, Supervisor: processIdentity{PID: 3, Created: 4},
	}
	main, supervisor := processIdentity{PID: 5, Created: 6}, processIdentity{PID: 7, Created: 8}
	if err := verifyRecoveredUpgrade(plan, config, binary, "v1.2.3", "expected-digest", main, supervisor); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version, digest string
		main, superior  processIdentity
	}{
		{"v1.2.2", "expected-digest", main, supervisor},
		{"v1.2.3", "mismatched", main, supervisor},
		{"v1.2.3", "expected-digest", plan.Main, supervisor},
		{"v1.2.3", "expected-digest", main, plan.Supervisor},
	} {
		if err := verifyRecoveredUpgrade(plan, config, binary, tc.version, tc.digest, tc.main, tc.superior); err == nil {
			t.Fatalf("accepted unverified upgrade recovery: %+v", tc)
		}
	}
}

func TestWindowsUpgradeRollbackKeepsRestoredBinaryResult(t *testing.T) {
	config := filepath.Join(t.TempDir(), "fixture.toml")
	dir := restartDirectory(config)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := identifyProcess(uint32(os.Getppid()))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := json.Marshal(supervisor)
	if err != nil {
		t.Fatal(err)
	}
	plan := restartPlan{ID: "fixture", Config: config, Binary: binary, ControllerBinary: filepath.Join(dir, "previous.exe"), Version: "B", SHA256: "candidate-digest"}
	if err := writeRestartJSON(filepath.Join(dir, "plan.json"), plan); err != nil {
		t.Fatal(err)
	}
	result := restartResult{ID: plan.ID, Error: "new instance readiness timed out", Rollback: "previous binary restored"}
	if err := writeRestartJSON(filepath.Join(dir, "result.json"), result); err != nil {
		t.Fatal(err)
	}
	t.Setenv(supervisedProcessEnv, "1")
	t.Setenv(supervisorIdentityEnv, string(identity))
	t.Setenv(supervisorConfigEnv, config)
	t.Setenv(supervisorVersionEnv, "A")
	t.Setenv(supervisorHashEnv, "prior-digest")
	err = ConfirmRestartReady(config, "A", "prior-digest")
	if err == nil || !strings.Contains(err.Error(), result.Error) || !strings.Contains(err.Error(), result.Rollback) || strings.Contains(err.Error(), "recovery not verified") {
		t.Fatalf("restored startup lost the controller result: %v", err)
	}
}

func TestWindowsRestartStopAllowsRetiredTaskButChecksRunningInstance(t *testing.T) {
	old := runPowerShell
	t.Cleanup(func() { runPowerShell = old })
	task := restartTask{Path: `\`, Name: "fixture", Fingerprint: hashTaskDefinition("definition"), InstanceGUID: fixtureTaskInstance}
	stops := 0
	runPowerShell = func(script string) (string, error) {
		switch {
		case strings.HasSuffix(script, "[string]$task.Xml"):
			return "definition", nil
		case strings.Contains(script, "$instance.Stop()"):
			stops++
			allowed := strings.Contains(script, "if ($instances.Count -eq 0 -and $task.State -in @(1, 3)) { return }")
			checksOwner := strings.Contains(script, "$instance.InstanceGuid -ine "+powerShellLiteral(fixtureTaskInstance))
			if !allowed || !checksOwner {
				t.Fatal("restart stop must accept a retired task and still check any running instance")
			}
			return "", nil
		default:
			return "Stopped", nil
		}
	}
	if err := stopBoundTask(task, nil, time.Now().Add(time.Second)); err != nil || stops != 1 {
		t.Fatalf("retired task was not accepted: %v, attempts %d", err, stops)
	}
}

func TestFindRestartTaskUsesExactLaunchBinding(t *testing.T) {
	t.Setenv(restartTaskPathEnv, `\Team Tools\fixture`)
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	var lookups int
	runPowerShell = func(script string) (string, error) {
		// Simulate a machine whose unrelated task definitions break enumeration.
		if strings.Contains(script, "Get-ScheduledTask") || strings.Contains(script, ".GetTasks(") {
			return "unrelated task: HRESULT 0x80041318", errors.New("enumeration failed")
		}
		if strings.Contains(script, `.GetFolder('\Team Tools').GetTask('fixture')`) {
			lookups++
			return `{"ancestors":[{"pid":11},{"pid":10},{"pid":9,"executable":"C:/Python/python.exe","command":"python.exe -B launcher.py"}],"execute":"C:/Python/python.exe","arguments":"-B launcher.py","definition":"xml bytes","instance_guid":"` + fixtureTaskInstance + `"}`, nil
		}
		if strings.Contains(script, "ParentProcessId = $id") && strings.Contains(script, "$queue.Enqueue(9)") {
			return "[10]", nil
		}
		return "", errors.New("unexpected task query")
	}
	task, err := findRestartTask(11, 10)
	if err != nil || task.Path != `\Team Tools\` || task.Name != "fixture" || task.Fingerprint != hashTaskDefinition("xml bytes") || task.InstanceGUID != fixtureTaskInstance || lookups != 1 {
		t.Fatalf("targeted task lookup = %+v, err=%v, lookups=%d", task, err, lookups)
	}
}

func TestUnboundOrChangedTaskCannotStop(t *testing.T) {
	t.Setenv(restartTaskPathEnv, `\wrong\..\task`)
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(script string) (string, error) {
		t.Fatalf("invalid binding must not query Task Scheduler: %s", script)
		return "", nil
	}
	if _, err := findRestartTask(11, 10); err == nil {
		t.Fatal("accepted invalid binding")
	}
	runPowerShell = func(script string) (string, error) {
		if strings.Contains(script, ".Stop(") {
			t.Fatal("attempted to stop a changed task")
		}
		return "changed definition", nil
	}
	if err := stopBoundTask(restartTask{Path: `\`, Name: "fixture", Fingerprint: hashTaskDefinition("original")}, nil, time.Now()); err == nil || !strings.Contains(err.Error(), "definition changed") {
		t.Fatalf("changed task did not fail closed: %v", err)
	}
}

func TestStopBoundTaskRejectsReplacementInstance(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(script string) (string, error) {
		if strings.HasSuffix(script, "[string]$task.Xml") {
			return "definition", nil
		}
		check := strings.Index(script, "$instance.InstanceGuid -ine '"+fixtureTaskInstance+"'")
		stop := strings.Index(script, "$instance.Stop()")
		if check < 0 || stop < check || strings.Contains(script, "$task.Stop(") {
			t.Fatalf("script would not check instance identity before stop: %s", script)
		}
		return "The bound scheduled-task instance changed during restart", errors.New("command failed")
	}
	task := restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition"), InstanceGUID: fixtureTaskInstance}
	if err := stopBoundTask(task, nil, time.Now()); err == nil || !strings.Contains(err.Error(), "instance changed") {
		t.Fatalf("restart did not stop after instance change: %v", err)
	}
}

func TestWindowsStartBoundTaskReturnsItsNewInstance(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	const replacement = "{12345678-1234-1234-1234-123456789ABD}"
	task := restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition"), InstanceGUID: fixtureTaskInstance}
	for _, instance := range []string{replacement, "", "unexpected output", strings.ToLower(fixtureTaskInstance), "{00000000-0000-0000-0000-000000000000}"} {
		runPowerShell = func(script string) (string, error) {
			if strings.HasSuffix(script, "[string]$task.Xml") {
				return "definition", nil
			}
			if !strings.Contains(script, "$instance = $task.Run($null)\n[string]$instance.InstanceGuid") {
				t.Fatalf("start must use the instance returned by Run: %s", script)
			}
			return instance, nil
		}
		got, err := startBoundTask(task)
		if instance == replacement {
			if err != nil || got != replacement {
				t.Fatalf("valid replacement: got %q, %v", got, err)
			}
		} else if err == nil || got != "" {
			t.Fatalf("unverified replacement %q: got %q, %v", instance, got, err)
		}
	}
}

func TestWindowsRollbackRefusesUnverifiedTaskInstance(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	plan := restartPlan{
		Config:  t.TempDir() + `\fixture.toml`,
		Task:    restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition"), InstanceGUID: fixtureTaskInstance},
		Timeout: time.Second,
	}
	const replacement = "{12345678-1234-1234-1234-123456789ABD}"
	for _, expected := range []string{replacement, ""} {
		runPowerShell = func(script string) (string, error) {
			check := strings.Index(script, "if ("+powerShellLiteral(expected)+" -eq '' -or [string]$instance.InstanceGuid -ine "+powerShellLiteral(expected)+")")
			stop := strings.Index(script, "$instance.Stop()")
			if check < 0 || stop < check || strings.Contains(script, fixtureTaskInstance) || strings.Contains(script, "$task.Stop(") {
				t.Fatalf("rollback would not check the started replacement's identity: %s", script)
			}
			return "The bound scheduled-task instance changed during restart", errors.New("command failed")
		}
		if result := rollbackRestart(plan, expected); !strings.HasPrefix(result, "rollback not attempted:") || !strings.Contains(result, "instance changed") {
			t.Fatalf("rollback continued past an unknown instance: %q", result)
		}
	}
}

func TestWindowsRollbackRequiresReplacementProcessesToExit(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(script string) (string, error) {
		if strings.Contains(script, "$instance.Stop()") && !strings.Contains(script, "if ($instances.Count -eq 0 -and $task.State -in @(1, 3)) { return }") {
			t.Fatalf("rollback would reject an already stopped task: %s", script)
		}
		return "Stopped", nil
	}
	task := restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition")}
	if err := stopTaskInstance(task, "", nil, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("verified stopped task without live processes: %v", err)
	}
	handle := windows.CurrentProcess()
	if err := stopTaskInstance(task, "", []windows.Handle{handle}, time.Now().Add(100*time.Millisecond)); err == nil || !strings.Contains(err.Error(), "stop timeout") {
		t.Fatalf("rollback proceeded with a live replacement process: %v", err)
	}
}

func TestWindowsUpgradeRollbackStartsPreviousEvenIfNotificationFails(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "bot.exe")
	if err := os.WriteFile(binary, []byte("previous binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := core.InstallUpdateTransaction(binary, []byte("candidate"), "B"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run", "restart_notify"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := restartPlan{
		Config: filepath.Join(dir, "fixture.toml"), Binary: binary, DataDir: dir,
		Task:    restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition"), InstanceGUID: fixtureTaskInstance},
		Timeout: time.Second,
	}
	const candidate = "{12345678-1234-1234-1234-123456789ABD}"
	const restored = "{12345678-1234-1234-1234-123456789ABE}"
	old := runPowerShell
	t.Cleanup(func() { runPowerShell = old })
	var started bool
	runPowerShell = func(script string) (string, error) {
		switch {
		case strings.HasSuffix(script, "[string]$task.Xml"):
			return "definition", nil
		case strings.Contains(script, "$instance = $task.Run($null)"):
			started = true
			return restored, nil
		default:
			return "Stopped", nil
		}
	}
	if result := rollbackRestart(plan, candidate); !started || !strings.Contains(result, "invalid restart notification") {
		t.Fatalf("expected the old service to start and retain the notification error: started=%t, result=%s", started, result)
	}
	if image, err := os.ReadFile(binary); err != nil || string(image) != "previous binary" {
		t.Fatalf("rollback did not restore the previous bytes: %v", err)
	}
	if pending, err := core.PendingUpdate(binary); err != nil || pending != nil {
		t.Fatalf("rollback left an update pending: %v, %v", pending, err)
	}
}
