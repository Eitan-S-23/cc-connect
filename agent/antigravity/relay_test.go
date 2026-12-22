package antigravity

import (
	"slices"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestAgyRelayUnattendedConsentRequiresYOLO(t *testing.T) {
	for _, mode := range []string{"yolo", "default", "plan", "unknown"} {
		a := &Agent{mode: mode}
		if a.RelayUnattendedToolConsent() != (mode == "yolo") {
			t.Fatal("unexpected native consent", mode)
		}
	}
	if (&Agent{mode: "yolo", cliExtraArgs: []string{"--mode", "default"}}).RelayUnattendedToolConsent() {
		t.Fatal("wrapper override granted unattended tools")
	}
}

func TestAgyRelayFullAccessUsesFreshConversationAndIndependentPolicy(t *testing.T) {
	a := &Agent{mode: "plan", workDir: t.TempDir(), activeIdx: 0,
		providers: []core.ProviderConfig{{Name: "fixture", Env: map[string]string{"X": "original"}}}}
	if !slices.Equal(a.RelayExecutionPresets(), []string{core.RelayFullAccess}) {
		t.Fatal("unverified restrictions advertised")
	}
	for _, preset := range []string{core.RelayReadOnly, core.RelayWorkspace} {
		if _, err := a.NewRelayExecutionAgent(preset); err == nil {
			t.Fatal("unsupported restricted execution allowed")
		}
	}
	clone, err := a.NewRelayExecutionAgent(core.RelayFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	b := clone.(*Agent)
	if b == a || b.mode != "yolo" || a.mode != "plan" {
		t.Fatal("task changed daily execution mode")
	}
	b.providers[0].Env["X"] = "changed"
	if a.providers[0].Env["X"] != "original" {
		t.Fatal("task provider environment shared with daily adapter")
	}
	session, err := b.StartSession(t.Context(), "daily-conversation")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	if session.CurrentSessionID() != "" {
		t.Fatal("relay inherited daily conversation")
	}
	a.cliExtraArgs = []string{"--resume", "daily-conversation"}
	if len(a.RelayExecutionPresets()) != 0 {
		t.Fatal("wrapper resume arguments advertised fresh execution")
	}
	if _, err := a.NewRelayExecutionAgent(core.RelayFullAccess); err == nil {
		t.Fatal("wrapper resume arguments bypassed isolation")
	}
}
