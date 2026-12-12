package codex

import (
	"reflect"
	"testing"
)

func TestDynamicReasoningEfforts_PerModelAndUnion(t *testing.T) {
	origProbe := probeCodexReasoningFn
	t.Cleanup(func() {
		probeCodexReasoningFn = origProbe
		codexReasoningMu.Lock()
		codexReasoningCache = nil
		codexReasoningMu.Unlock()
	})

	calls := 0
	probeCodexReasoningFn = func() (map[string][]string, []string) {
		calls++
		return map[string][]string{
			"gpt-6.3-astra": {"low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
			"gpt-6.2-sol":   {"low", "medium", "high", "xhigh", "max", "ultra"},
		}, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	}

	codexReasoningMu.Lock()
	codexReasoningCache = nil
	codexReasoningMu.Unlock()

	a := &Agent{model: "gpt-6.3-astra"}
	got := a.AvailableReasoningEfforts()
	want := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Second call with another model should hit cache (no extra probe).
	a.SetModel("gpt-6.2-sol")
	got2 := a.AvailableReasoningEfforts()
	want2 := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	if !reflect.DeepEqual(got2, want2) {
		t.Fatalf("got %v, want %v", got2, want2)
	}
	if calls != 1 {
		t.Fatalf("expected 1 probe call (cache hit on 2nd), got %d", calls)
	}

	// Unknown model falls back to union.
	a.SetModel("unknown-model")
	gotUnion := a.AvailableReasoningEfforts()
	if !reflect.DeepEqual(gotUnion, want) {
		t.Fatalf("union got %v, want %v", gotUnion, want)
	}
}

func TestNormalizeReasoningEffort_AcceptsDynamicValues(t *testing.T) {
	cases := map[string]string{
		"low":        "low",
		"med":        "medium",
		"x-high":     "xhigh",
		"ultra":      "ultra",
		"persistent": "persistent",
		"  MAX  ":    "max",
		"":           "",
		"bad value":  "",
		"--flag":     "",
	}
	for in, want := range cases {
		if got := normalizeReasoningEffort(in); got != want {
			t.Errorf("normalizeReasoningEffort(%q) = %q, want %q", in, got, want)
		}
	}
}
