package claudecode

import (
	"os"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestRelayClaudeUnattendedConsentDoesNotElevateRootOrDefault(t *testing.T) {
	for _, mode := range []string{"default", "auto", "acceptEdits", "plan", "dontAsk", "bypassPermissions"} {
		a := &Agent{mode: mode}
		if a.RelayUnattendedToolConsent() != (mode == "bypassPermissions" && os.Geteuid() != 0) || a.GetMode() != mode {
			t.Fatal("native root/default policy changed", mode)
		}
	}
	if (&Agent{mode: "bypassPermissions", cliExtraArgs: []string{"--permission-mode", "default"}}).RelayUnattendedToolConsent() {
		t.Fatal("wrapper override granted unattended tools")
	}
}

func TestRelayReviewerDoesNotInheritToolGrants(t *testing.T) {
	a := &Agent{mode: "bypassPermissions", allowedTools: []string{"Bash"}, sessionEnv: []string{"CC_PROJECT=old"}}
	review, err := a.NewRelayReviewer()
	if err != nil {
		t.Fatal(err)
	}
	b := review.(*Agent)
	if b.mode != "dontAsk" || len(b.allowedTools) != 0 || len(b.sessionEnv) != 0 || len(b.cliExtraArgs) < 2 || b.cliExtraArgs[0] != "--tools" || b.cliExtraArgs[1] != "" || a.mode != "bypassPermissions" {
		t.Fatal("unsafe reviewer")
	}
}

func TestRelayClaudeFullAccessUsesIndependentAdapter(t *testing.T) {
	a := &Agent{mode: "plan", activeIdx: 0, providers: []core.ProviderConfig{{Name: "fixture", Env: map[string]string{"X": "original"}}}}
	for _, preset := range []string{core.RelayReadOnly, core.RelayWorkspace} {
		if _, err := a.NewRelayExecutionAgent(preset); err == nil {
			t.Fatal("unsupported restriction advertised")
		}
	}
	clone, err := a.NewRelayExecutionAgent(core.RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	b := clone.(*Agent)
	if b == a || b.mode != "plan" || a.mode != "plan" || len(b.providerProxies) != 0 {
		t.Fatal("daily execution state reused")
	}
	b.providers[0].Env["X"] = "changed"
	if a.providers[0].Env["X"] != "original" {
		t.Fatal("provider environment shared")
	}
	if err := b.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestRelayClaudeRootDefaultModeDoesNotEnableBypassPermissions(t *testing.T) {
	a := &Agent{mode: "default"}
	clone, err := a.NewRelayExecutionAgent(core.RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	b := clone.(*Agent)
	if b.mode != "default" || b.mode == "bypassPermissions" {
		t.Fatalf("root relay changed default permission mode: %q", b.mode)
	}
}

func TestRelayClaudeDefaultDispatchRetainsNativePermissionPolicy(t *testing.T) {
	for _, mode := range []string{"default", "auto", "acceptEdits", "bypassPermissions", "plan", "dontAsk"} {
		t.Run(mode, func(t *testing.T) {
			a := &Agent{mode: mode}
			want := core.RelayFullAccess
			if mode == "plan" || mode == "dontAsk" {
				want = core.RelayReadOnly
			}
			policy, ok := any(a).(interface{ RelayDelegationCeiling() string })
			if !ok || policy.RelayDelegationCeiling() != want {
				t.Fatal("native Claude dispatch incorrectly narrowed to unsupported isolation")
			}
			if a.RelayToolReviewAutomatic() != (want == core.RelayFullAccess) || a.GetMode() != mode {
				t.Fatal("dispatch authority changed automatic tool approval or daily mode")
			}
		})
	}
}

func TestRelayClaudeDefaultSupervisorCanReviewWithoutYOLO(t *testing.T) {
	for _, mode := range []string{"", "default", "auto", "acceptEdits"} {
		a := &Agent{mode: mode}
		if !a.RelayToolReviewAutomatic() || a.GetMode() != mode {
			t.Fatalf("native %q mode skipped supervisor review or changed mode", mode)
		}
		reviewer, err := a.NewRelayReviewer()
		if err != nil {
			t.Fatal(err)
		}
		r := reviewer.(*Agent)
		if r.mode != "dontAsk" || len(r.allowedTools) != 0 || len(r.sessionEnv) != 0 || a.GetMode() != mode {
			t.Fatal("supervisor review expanded native tool authority")
		}
	}
	for _, mode := range []string{"plan", "dontAsk", "unknown"} {
		if (&Agent{mode: mode}).RelayToolReviewAutomatic() {
			t.Fatalf("restricted or unknown %q mode approved tools", mode)
		}
	}
}
