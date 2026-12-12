package main

import (
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// engineStartStagger spaces out multi-project startups slightly so dozens of
// Feishu WebSocket clients do not hit the gateway in the exact same millisecond.
var engineStartStagger = 250 * time.Millisecond

// orderEnginesForStartup returns a new slice placing priorityProject first
// (if present) while preserving the relative order of all remaining engines.
func orderEnginesForStartup(engines []*core.Engine, priorityProject string) []*core.Engine {
	out := make([]*core.Engine, 0, len(engines))
	if priorityProject == "" {
		return append(out, engines...)
	}
	var rest []*core.Engine
	for _, e := range engines {
		if e != nil && e.ProjectName() == priorityProject {
			out = append(out, e)
		} else {
			rest = append(rest, e)
		}
	}
	return append(out, rest...)
}
