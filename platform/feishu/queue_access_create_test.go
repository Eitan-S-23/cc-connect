package feishu

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/stretchr/testify/require"
)

func nativeQueueCreateAction(t *testing.T, card map[string]any, operation string) string {
	t.Helper()
	button := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/queue "+operation+" ")
	})
	require.NotNil(t, button)
	return strings.TrimPrefix(button["value"].(map[string]any)["action"].(string), "cmd:")
}

func TestSessionQueueNativeCreateEmptyAndPopulated(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/queue")
	require.Nil(t, nativeFormFind(card, func(item map[string]any) bool { return item["tag"] == "select_static" }))
	response := f.click(t, card, "/queue add", nil)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	draft := nativeFormJSON(t, response.Card.Data)
	require.NotNil(t, nativeFormFind(draft, func(item map[string]any) bool {
		return item["name"] == "prompt" && item["input_type"] == "multiline_text"
	}))
	conversation := f.engine.GetSessions().ActiveSessionID(f.key)
	before := f.command(t, "/queue")
	require.Nil(t, nativeFormFind(before, func(item map[string]any) bool { return item["tag"] == "select_static" }))
	values := map[string]any{"prompt": "created directly from the card", "count": "5", "interval": "3s", "failure": "continue", "delay": "idle", "state": "paused"}
	create := nativeQueueCreateAction(t, draft, "create")
	response = f.click(t, draft, create, values)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	selector := nativeFormFind(card, func(item map[string]any) bool { return item["tag"] == "select_static" })
	require.NotNil(t, selector)
	require.Len(t, selector["options"], 1)
	body, err := json.Marshal(card)
	require.NoError(t, err)
	require.Contains(t, string(body), "0/5")
	require.Equal(t, conversation, f.engine.GetSessions().ActiveSessionID(f.key))
	require.Empty(t, f.engine.GetSessions().FindByID(conversation).GetHistory(20))
	response = f.click(t, draft, create, values)
	require.NotNil(t, response.Card)
	response = f.click(t, card, "/queue add", nil)
	require.NotNil(t, response.Card)
	second := nativeFormJSON(t, response.Card.Data)
	values["prompt"], values["count"] = "second task from the same queue card", "2"
	response = f.click(t, second, nativeQueueCreateAction(t, second, "create"), values)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	selector = nativeFormFind(card, func(item map[string]any) bool { return item["tag"] == "select_static" })
	require.Len(t, selector["options"], 2)
	search := f.click(t, card, "/queue search", nil)
	require.NotNil(t, search.Card)
	filtered := f.click(t, nativeFormJSON(t, search.Card.Data), "/queue filter", map[string]any{"keyword": "not-a-task"})
	require.NotNil(t, filtered.Card)
	response = f.click(t, nativeFormJSON(t, filtered.Card.Data), "/queue add", nil)
	require.NotNil(t, response.Card, "creation must work even when no tasks match the filter")
}

func TestRelayAccessNativeNotificationSelection(t *testing.T) {
	f := newNativeFormWorkers(t, nil, "b", "c", "d")
	f.relay.SetInstanceAdmins([]core.RelayInstanceAdmin{{Project: "b", Platform: "feishu", User: "admin-b"}, {Project: "c", Platform: "feishu", User: "admin-c"}, {Project: "d", Platform: "feishu", User: "admin-d"}})
	card := f.command(t, "/relay manage access-request administrator")
	selector := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == "items" })
	require.NotNil(t, selector)
	require.Equal(t, "multi_select_static", selector["tag"])
	require.NotContains(t, selector, "selected_values")
	options := selector["options"].([]any)
	require.Len(t, options, 3)
	empty := f.click(t, card, "/relay manage bulk-preview", map[string]any{"items": []any{}})
	require.Nil(t, empty.Card)
	require.NotNil(t, empty.Toast)
	require.Contains(t, empty.Toast.Content, "at least one")
	values := map[string]any{"items": []any{options[0].(map[string]any)["value"], options[2].(map[string]any)["value"]}}
	preview := f.click(t, card, "/relay manage bulk-preview", values)
	require.NotNil(t, preview.Card, "%+v", preview.Toast)
	card = nativeFormJSON(t, preview.Card.Data)
	button := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/relay manage bulk-confirm ")
	})
	require.NotNil(t, button)
	action := strings.TrimPrefix(button["value"].(map[string]any)["action"].(string), "cmd:")
	result := f.click(t, card, action, nil)
	require.NotNil(t, result.Card, "%+v", result.Toast)
	result = f.click(t, card, action, nil)
	require.NotNil(t, result.Card)
	status, err := json.Marshal(f.command(t, "/relay manage access"))
	require.NoError(t, err)
	require.Contains(t, string(status), "Selected to receive this request")
	require.Contains(t, string(status), "b")
	require.Contains(t, string(status), "d")
	require.Empty(t, f.engine.GetSessions().GetOrCreateActive(f.key).GetHistory(20), "approval forms must not become model input")
}
