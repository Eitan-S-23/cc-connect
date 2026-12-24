package pi

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// Pi 通过启动参数 --thinking 应用推理强度，重启进程时可沿用原会话 ID 与历史。
func TestPiReasoningEffortPreservesSession(t *testing.T) {
	var _ core.SessionPreservingReasoningEffort = (*Agent)(nil)
	a := &Agent{}
	if !a.ReasoningEffortPreservesSession() {
		t.Fatal("pi must preserve the session when reasoning effort changes")
	}
}
