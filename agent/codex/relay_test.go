package codex

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestRelayDelegationCeilingAndReviewer(t *testing.T) {
	a := &Agent{workDir: t.TempDir(), codexHome: t.TempDir(), sessionEnv: []string{"CC_PROJECT=old"}}
	for m, limit := range map[string]string{"yolo": core.RelayFullAccess, "auto-edit": core.RelayWorkspace, "full-auto": core.RelayWorkspace, "suggest": core.RelayReadOnly, "unknown": core.RelayReadOnly} {
		a.mode = m
		if a.RelayDelegationCeiling() != limit {
			t.Fatal(m)
		}
	}
	a.mode = "yolo"
	review, err := a.NewRelayReviewer()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = review.Stop() }()
	r := review.(*Agent)
	if r.mode != "relay-readonly" || r.backend != "app_server" || len(r.sessionEnv) > 0 || a.mode != "yolo" {
		t.Fatal("unrestricted reviewer or modified source")
	}
	a.permissionProfile = "custom"
	if a.RelayDelegationCeiling() != core.RelayReadOnly {
		t.Fatal("unknown profile treated as full")
	}
}

func TestRelayExecutionCloneNeverChangesDailyModeOrProvider(t *testing.T) {
	a := &Agent{workDir: t.TempDir(), codexHome: t.TempDir(), mode: "yolo", backend: "app_server", model: "fixture", activeIdx: 0, providers: []core.ProviderConfig{{Name: "fixture", Env: map[string]string{"X": "original"}}}}
	clone, err := a.NewRelayExecutionAgent(core.RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	c := clone.(*Agent)
	t.Cleanup(func() { _ = c.Stop() })
	approval, sandbox := appServerModeSettings(c.mode)
	if c == a || approval != "never" || sandbox != "read-only" || a.mode != "yolo" {
		t.Fatal("relay inherited or modified daily permissions")
	}
	c.providers[0].Env["X"] = "changed"
	if a.providers[0].Env["X"] != "original" {
		t.Fatal("provider configuration shared mutable storage")
	}
	for _, override := range []string{"profile", "remote", "args"} {
		b := &Agent{}
		switch override {
		case "profile":
			b.permissionProfile = "unverifiable"
		case "remote":
			b.appServerURL = "ws://fixture"
		case "args":
			b.cliExtraArgs = []string{"--yolo"}
		}
		if _, err := b.NewRelayExecutionAgent(core.RelayReadOnly); err == nil {
			t.Fatalf("unsafe override %s accepted", override)
		}
	}
}
