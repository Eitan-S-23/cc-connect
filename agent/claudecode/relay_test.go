package claudecode

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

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
	if b == a || b.mode != "bypassPermissions" || a.mode != "plan" || b.providerProxy != nil {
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
