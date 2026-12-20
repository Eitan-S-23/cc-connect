package claudecode

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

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
	if b == a || b.mode != "plan" || a.mode != "plan" || b.providerProxy != nil {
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
