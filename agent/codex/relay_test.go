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

func TestRelayCodexUnattendedConsentRequiresSupportedYOLO(t *testing.T) {
	for _, mode := range []string{"yolo", "auto-edit", "suggest", "relay-readonly", "relay-workspace", "unknown"} {
		a := &Agent{mode: mode, backend: "app_server"}
		if a.RelayUnattendedToolConsent() != (mode == "yolo") {
			t.Fatal("unexpected native consent", mode)
		}
	}
	for _, a := range []*Agent{
		{mode: "yolo", permissionProfile: "custom"},
		{mode: "yolo", appServerURL: "ws://unverified"},
		{mode: "yolo", backend: "app_server", cliExtraArgs: []string{"--yolo"}},
	} {
		if a.RelayUnattendedToolConsent() {
			t.Fatal("unverifiable native policy granted unattended child tools")
		}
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

func TestRelayQuestionFeatureDoesNotDowngradeSupervisor(t *testing.T) {
	flag := []string{"--enable", "default_mode_request_user_input"}
	a := &Agent{workDir: t.TempDir(), codexHome: t.TempDir(), backend: "app_server", mode: "yolo", cliExtraArgs: flag}
	for mode, want := range map[string]string{"yolo": "full", "auto-edit": "workspace", "suggest": "readonly"} {
		a.mode = mode
		if got := a.RelayDelegationCeiling(); got != want {
			t.Errorf("%s ceiling=%s, want %s", mode, got, want)
		}
	}
	a.mode = "yolo"
	review, err := a.NewRelayReviewer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := review.Stop(); err != nil {
			t.Errorf("stop relay reviewer: %v", err)
		}
	})
	if c := review.(*Agent); c.mode != "relay-readonly" || len(c.cliExtraArgs) != 0 || len(a.cliExtraArgs) != 2 {
		t.Fatal("unexpected reviewer or daily arguments")
	}
	for _, args := range [][]string{{"--enable"}, {"--enable", "other"}, {"--enable", "default_mode_request_user_input", "--yolo"}, {"-c", "features.default_mode_request_user_input=true"}} {
		a.cliExtraArgs = args
		if a.RelayDelegationCeiling() != core.RelayReadOnly || len(a.RelayExecutionPresets()) != 0 {
			t.Fatal("unrecognized arguments accepted", args)
		}
	}
}

func TestRelayCodeModeDoesNotSilentlyDowngradeWorkspaceTasks(t *testing.T) {
	for _, flags := range [][]string{
		{"--enable", "code_mode"},
		{"--enable", "code_mode", "--enable", "default_mode_request_user_input"},
	} {
		a := &Agent{workDir: t.TempDir(), codexHome: t.TempDir(), backend: "app_server", mode: "yolo", cliExtraArgs: flags}
		for mode, want := range map[string]string{"yolo": "full", "auto-edit": "workspace", "suggest": "readonly"} {
			a.mode = mode
			if got := a.RelayDelegationCeiling(); got != want {
				t.Fatalf("%v %s ceiling=%s, want %s", flags, mode, got, want)
			}
		}
		a.mode = "yolo"
		clone, err := a.NewRelayExecutionAgent(core.RelayWorkspace)
		if err != nil {
			t.Fatal(err)
		}
		c := clone.(*Agent)
		t.Cleanup(func() { _ = c.Stop() })
		approval, sandbox := appServerModeSettings(c.mode)
		if c.mode != "relay-workspace" || len(c.cliExtraArgs) != 0 || approval != "never" || sandbox != "workspace-write" || a.mode != "yolo" {
			t.Fatal("feature flag altered isolated native execution policy")
		}
	}
	for _, flags := range [][]string{
		{"--enable", "code_mode", "--yolo"},
		{"--enable", "code_mode", "-c", "sandbox_mode=\"danger-full-access\""},
		{"--enable", "code_mode,other"},
		{"--enable", "code_mode", "--enable"},
	} {
		a := &Agent{backend: "app_server", mode: "yolo", cliExtraArgs: flags}
		if a.RelayDelegationCeiling() != core.RelayReadOnly || len(a.RelayExecutionPresets()) != 0 {
			t.Fatal("unknown or overriding arguments accepted", flags)
		}
	}
}
