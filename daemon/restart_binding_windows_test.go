//go:build windows

package daemon

import (
	"errors"
	"strings"
	"testing"
	"time"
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
