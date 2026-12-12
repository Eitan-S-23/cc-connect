package claudecode

import (
	"reflect"
	"testing"
)

func TestParseClaudeEffortHelp(t *testing.T) {
	help := `
Options:
  --effort <level>                      Effort level for the current session
                                        (low, medium, high, xhigh, max)
  --model <model>                       Model for the current session
`
	got := parseClaudeEffortHelp(help)
	want := []string{"low", "medium", "high", "xhigh", "max"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseClaudeEffortHelp() = %v, want %v", got, want)
	}
}

func TestDynamicClaudeReasoningEfforts_Cache(t *testing.T) {
	origProbe := probeClaudeReasoningFn
	t.Cleanup(func() {
		probeClaudeReasoningFn = origProbe
		claudeReasoningMu.Lock()
		claudeReasoningCache = nil
		claudeReasoningMu.Unlock()
	})

	calls := 0
	probeClaudeReasoningFn = func() []string {
		calls++
		return []string{"low", "medium", "high", "xhigh", "max"}
	}

	claudeReasoningMu.Lock()
	claudeReasoningCache = nil
	claudeReasoningMu.Unlock()

	a := &Agent{}
	got := a.AvailableReasoningEfforts()
	want := []string{"low", "medium", "high", "xhigh", "max"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	_ = a.AvailableReasoningEfforts()
	if calls != 1 {
		t.Fatalf("expected 1 probe call, got %d", calls)
	}
}

func TestNormalizeEffort_AcceptsDynamicValues(t *testing.T) {
	cases := map[string]string{
		"low":       "low",
		"med":       "medium",
		"x-high":    "xhigh",
		"xhigh":     "xhigh",
		"max":       "max",
		"ultra":     "ultra",
		"":          "",
		"bad value": "",
	}
	for in, want := range cases {
		if got := normalizeEffort(in); got != want {
			t.Errorf("normalizeEffort(%q) = %q, want %q", in, got, want)
		}
	}
}
