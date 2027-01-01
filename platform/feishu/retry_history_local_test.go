package feishu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/stretchr/testify/require"
)

func TestRetryHistoryNativeLocalSyncCallbackDoesNotReplayWork(t *testing.T) {
	f := newNativeFormFixture(t)
	session := f.engine.GetSessions().GetOrCreateActive(f.key)
	const thread = "original-native-thread"
	const prompt = "original request and automatic copy"
	session.SetAgentInfo(thread, f.engine.GetAgent().Name(), "")
	session.History = []core.HistoryEntry{{ID: "original", Role: "user", Content: prompt}, {ID: "automatic", Role: "user", Content: prompt}}
	failed := core.RetryHistoryCheckpoint{ThreadID: thread, StoreDigest: "store", ChainID: "chain", AttemptID: "failed", LocalInputID: "automatic", LocalInputDigest: core.RecoveryContextDigest(prompt)}
	request := core.RetryHistoryRequest{NativeTerminal: true, Failed: []core.RetryHistoryCheckpoint{failed}, Succeeded: core.RetryHistoryCheckpoint{ThreadID: thread, StoreDigest: "store", ChainID: "chain", AttemptID: "success", Succeeded: true}}
	edit, ok := failed.LocalHistoryEdit("user", prompt, "[retry]")
	require.True(t, ok)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	session.RetryCleanupReceipts = []core.RetryCleanupReceipt{{ID: "committed", Project: "a", Source: f.key, Actor: "admin-a", Thread: thread,
		Agent: f.engine.GetAgent().Name(), WorkDir: filepath.Clean(cwd), Status: "committed", Reason: core.MsgRetryCleanupReceiptCommitted,
		Request: request, LocalHistoryEdits: []core.RetryHistoryLocalEdit{edit}}}
	card := f.command(t, "/queue cleanup pending")
	response := f.click(t, card, "/queue cleanup settle committed", nil)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	data, err := json.Marshal(response.Card.Data)
	require.NoError(t, err)
	require.Contains(t, string(data), "Local history synchronization settled")
	require.Len(t, session.GetHistory(20), 1)
	require.Empty(t, session.RetryCleanupReceipts)
	require.Equal(t, thread, session.GetAgentSessionID())
	require.Zero(t, f.engine.GetAgent().(*readinessRelayAgent).session.turns.Load())
	response = f.click(t, card, "/queue cleanup settle committed", nil)
	require.NotNil(t, response.Card)
	require.Len(t, session.GetHistory(20), 1)
	require.Zero(t, f.engine.GetAgent().(*readinessRelayAgent).session.turns.Load())
}
