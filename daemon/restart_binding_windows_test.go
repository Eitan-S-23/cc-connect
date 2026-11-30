//go:build windows

package daemon

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const fixtureTaskInstance = "{12345678-1234-1234-1234-123456789ABC}"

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
		if strings.Contains(script, "$instance.Stop()") && !strings.Contains(script, "if ($true -and $instances.Count -eq 0 -and $task.State -in @(1, 3)) { return }") {
			t.Fatalf("rollback would reject an already stopped task: %s", script)
		}
		return "Stopped", nil
	}
	task := restartTask{Name: "fixture", Path: `\`, Fingerprint: hashTaskDefinition("definition")}
	if err := stopTaskInstance(task, "", true, nil, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("verified stopped task without live processes: %v", err)
	}
	handle := windows.CurrentProcess()
	if err := stopTaskInstance(task, "", true, []windows.Handle{handle}, time.Now().Add(100*time.Millisecond)); err == nil || !strings.Contains(err.Error(), "stop timeout") {
		t.Fatalf("rollback proceeded with a live replacement process: %v", err)
	}
}
