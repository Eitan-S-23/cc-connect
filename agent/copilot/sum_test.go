package copilot

import (
	"github.com/chenhg5/cc-connect/core"
	"testing"
)

func TestSumUsage(t *testing.T) {
	var u *core.TurnUsage
	addTurnUsage(&u, copilotUsage{})
	if u != nil {
		t.Fatal(u)
	}
	addTurnUsage(&u, copilotUsage{inputTokens: 8, outputTokens: 1})
	addTurnUsage(&u, copilotUsage{inputTokens: 9, outputTokens: 2})
	if u.Input != 17 || u.Output != 3 || u.Calls != -1 {
		t.Fatal(u)
	}
}
