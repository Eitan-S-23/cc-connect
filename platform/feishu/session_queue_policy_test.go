package feishu

import (
	"strings"
	"testing"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/stretchr/testify/require"
)

func TestSessionQueuePolicyNativeCreationAndNotificationSelection(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/queue")
	response := f.click(t, card, "/queue add", nil)
	require.NotNil(t, response.Card)
	creation := nativeFormJSON(t, response.Card.Data)
	pause := nativeFormFind(creation, func(field map[string]any) bool { return field["name"] == "pause_on" })
	require.NotNil(t, pause)
	require.Equal(t, "error", pause["initial_option"])
	require.Len(t, pause["options"], 3)
	for _, name := range []string{"notify_events", "mention_events"} {
		field := nativeFormFind(creation, func(field map[string]any) bool { return field["name"] == name })
		require.NotNil(t, field)
		require.Equal(t, "multi_select_static", field["tag"])
		require.Len(t, field["options"], 6)
		require.NotContains(t, field, "selected_values")
	}
	conversation := f.engine.GetSessions().ActiveSessionID(f.key)
	create := nativeQueueCreateAction(t, creation, "create")
	values := map[string]any{"prompt": "Run the original task", "count": "5", "interval": "0", "pause_on": "success", "delay": "idle", "state": "paused",
		"notify_mode": "custom", "notify_events": []any{"failed", "succeeded"}, "mention_mode": "custom", "mention_events": []any{"succeeded"}}
	response = f.click(t, creation, create, values)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, nativeQueueCreateAction(t, card, "notify"), nil)
	require.NotNil(t, response.Card)
	settings := nativeFormJSON(t, response.Card.Data)
	message := nativeFormFind(settings, func(field map[string]any) bool { return field["name"] == "notify_events" })
	require.ElementsMatch(t, []any{"failed", "succeeded"}, message["selected_values"])
	mention := nativeFormFind(settings, func(field map[string]any) bool { return field["name"] == "mention_events" })
	require.Equal(t, []any{"succeeded"}, mention["selected_values"])
	save := nativeQueueCreateAction(t, settings, "notify-save")
	invalid := f.click(t, settings, save, map[string]any{"notify_mode": "custom", "notify_events": []any{42}, "mention_mode": "off"})
	require.Nil(t, invalid.Card)
	require.NotNil(t, invalid.Toast)
	invalid = f.click(t, settings, save, map[string]any{"notify_mode": "custom", "notify_events": []any{"unknown"}, "mention_mode": "off"})
	require.Nil(t, invalid.Card)
	require.NotNil(t, invalid.Toast)
	response = f.click(t, settings, save, map[string]any{"notify_mode": "off", "notify_events": []any{}, "mention_mode": "off", "mention_events": nil})
	require.NotNil(t, response.Card, "%+v", response.Toast)
	stale := f.click(t, settings, save, values)
	require.Nil(t, stale.Card)
	require.NotNil(t, stale.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, nativeQueueCreateAction(t, card, "notify"), nil)
	require.NotNil(t, response.Card)
	settings = nativeFormJSON(t, response.Card.Data)
	mode := nativeFormFind(settings, func(field map[string]any) bool { return field["name"] == "notify_mode" })
	require.Equal(t, "off", mode["initial_option"])
	require.Equal(t, conversation, f.engine.GetSessions().ActiveSessionID(f.key))
	require.Empty(t, f.engine.GetSessions().FindByID(conversation).GetHistory(20))
}

func TestSessionQueuePolicyNativeCountAndActorAuthorization(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/queue")
	response := f.click(t, card, "/queue add", nil)
	require.NotNil(t, response.Card)
	creation := nativeFormJSON(t, response.Card.Data)
	response = f.click(t, creation, nativeQueueCreateAction(t, creation, "create"), map[string]any{
		"prompt": "Keep this task paused", "count": "5", "interval": "0", "pause_on": "error", "delay": "idle", "state": "paused",
		"notify_mode": "inherit", "mention_mode": "inherit",
	})
	require.NotNil(t, response.Card)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, nativeQueueCreateAction(t, card, "count"), nil)
	require.NotNil(t, response.Card)
	count := nativeFormJSON(t, response.Card.Data)
	action := nativeQueueCreateAction(t, count, "times")
	values := map[string]any{"count": "7", "interval": "5m", "pause_on": "success"}
	button := nativeFormFind(count, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		return value["action"] == "cmd:"+action
	})
	require.NotNil(t, button)
	wrong, err := f.p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "other-user"},
		Action:   &callback.CallBackAction{Value: button["value"].(map[string]any), FormValue: values},
		Context:  &callback.Context{OpenChatID: "chat-a", OpenMessageID: "exact-form-card"},
	}})
	require.NoError(t, err)
	require.Nil(t, wrong)
	response = f.click(t, count, action, values)
	require.NotNil(t, response.Card, "%+v", response.Toast)
	card = nativeFormJSON(t, response.Card.Data)
	response = f.click(t, card, nativeQueueCreateAction(t, card, "count"), nil)
	require.NotNil(t, response.Card)
	count = nativeFormJSON(t, response.Card.Data)
	pause := nativeFormFind(count, func(field map[string]any) bool { return field["name"] == "pause_on" })
	require.Equal(t, "success", pause["initial_option"])
	field := nativeFormFind(count, func(field map[string]any) bool { return field["name"] == "count" })
	require.Equal(t, "7", field["default_value"])
	require.Nil(t, nativeFormFind(count, func(field map[string]any) bool { return field["name"] == "failure" }))
	require.True(t, strings.HasPrefix(nativeQueueCreateAction(t, count, "times"), "/queue times "))
	require.Empty(t, f.engine.GetSessions().GetOrCreateActive(f.key).GetHistory(20))
}
