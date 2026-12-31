package feishu

import (
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/stretchr/testify/require"
)

func TestRetryCleanupNativeCardOpensPendingAndDiscardsReceiptWithoutModelInput(t *testing.T) {
	f := newNativeFormFixture(t)
	f.engine.SetProjectStateStore(core.NewProjectStateStore(filepath.Join(t.TempDir(), "state.json")))
	card := f.command(t, "/queue cleanup on")
	session := f.engine.GetSessions().GetOrCreateActive(f.key)
	session.SetAgentInfo("native-original-thread", f.engine.GetAgent().Name(), "")
	session.RetryCleanupReceipts = []core.RetryCleanupReceipt{{ID: "retained-native-receipt", Project: "a", Source: f.key,
		Actor: "admin-a", Thread: "native-original-thread", Agent: f.engine.GetAgent().Name(), WorkDir: "original-workspace",
		Reason: core.MsgRetryCleanupUnconfirmed, Status: "failed", Attempts: 1}}
	response := f.click(t, card, "/queue cleanup pending", nil)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, "/queue cleanup forget retained-native-receipt", nil)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	require.Len(t, session.RetryCleanupReceipts, 1)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, "/queue cleanup forget-confirm retained-native-receipt", nil)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	require.Empty(t, session.RetryCleanupReceipts)
	require.Equal(t, "native-original-thread", session.GetAgentSessionID())
	require.Empty(t, session.GetHistory(20), "maintenance controls must not become model input")
	require.Zero(t, f.engine.GetAgent().(*readinessRelayAgent).session.turns.Load())
}
