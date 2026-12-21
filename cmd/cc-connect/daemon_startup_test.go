package main

import (
	"errors"
	"testing"
)

func TestWorkerCLIIsNotASupervisedDaemon(t *testing.T) {
	t.Setenv("CC_DAEMON_SUPERVISED", "1")
	t.Setenv("CC_DAEMON_START_GATE", "inherited-not-a-client-gate")
	for _, args := range [][]string{
		{"--version"},
		{"relay", "task", "export", "--help"},
		{"relay", "review", "task", "request", `{"Decision":"deny"}`},
		{"skills", "get", "relay"},
		{"--config", "original.toml", "relay", "query", "task"},
	} {
		opts, err := parseRootCLIOptions(args)
		if err != nil {
			t.Fatal(err)
		}
		called := false
		guard := func() error {
			called = true
			return errors.New("not an elevated daemon")
		}
		if err := checkDaemonStartup(opts, guard, guard); err != nil || called {
			t.Fatalf("worker CLI incorrectly entered daemon startup: args=%q called=%v err=%v", args, called, err)
		}
	}
}

func TestActualDaemonStillRequiresStartGateAndElevation(t *testing.T) {
	opts, err := parseRootCLIOptions([]string{"--config", "original.toml"})
	if err != nil {
		t.Fatal(err)
	}
	gateError, elevationError := errors.New("gate failed"), errors.New("elevation failed")
	var calls []string
	gate := func() error { calls = append(calls, "gate"); return gateError }
	elevation := func() error { calls = append(calls, "elevation"); return elevationError }
	if err := checkDaemonStartup(opts, gate, elevation); !errors.Is(err, gateError) || len(calls) != 1 {
		t.Fatalf("gate failure must prevent startup: calls=%v err=%v", calls, err)
	}
	calls = nil
	gate = func() error { calls = append(calls, "gate"); return nil }
	if err := checkDaemonStartup(opts, gate, elevation); !errors.Is(err, elevationError) || len(calls) != 2 || calls[0] != "gate" || calls[1] != "elevation" {
		t.Fatalf("daemon must require elevation after its gate: calls=%v err=%v", calls, err)
	}
}
