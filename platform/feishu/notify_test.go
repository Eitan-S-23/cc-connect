package feishu

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestNotifyCardCallbackPassesActorAndUpdatesOriginal(t *testing.T) {
	p, err := New(map[string]any{"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true})
	if err != nil {
		t.Fatal(err)
	}
	ip := p.(*interactivePlatform)
	ip.SetAuthenticatedCardNavigationHandler(func(action, sessionKey, userID string) *core.Card {
		if action != "act:/notify off" || sessionKey != "feishu:chat:owner" || userID != "ou_clicker" {
			t.Errorf("incorrect callback identity: %q %q %q", action, sessionKey, userID)
		}
		return core.NewCard().Title("Attention Alerts", "grey").Markdown("Off").Build()
	})
	resp, err := ip.onCardAction(&callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_clicker"},
			Action: &callback.CallBackAction{Value: map[string]any{
				"action": "act:/notify off", "session_key": "feishu:chat:owner",
			}},
			Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original-card"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || resp.Card == nil || resp.Card.Type != "raw" {
		t.Fatalf("callback did not return an in-place card update: %#v", resp)
	}
}

func TestNotifyCardCallbackHonorsAllowFrom(t *testing.T) {
	p, err := New(map[string]any{
		"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true,
		"allow_from": "ou_allowed",
	})
	if err != nil {
		t.Fatal(err)
	}
	ip := p.(*interactivePlatform)
	ip.SetAuthenticatedCardNavigationHandler(func(action, sessionKey, userID string) *core.Card {
		t.Error("disallowed card actor reached the command handler")
		return nil
	})
	resp, err := ip.onCardAction(&callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_guest"},
			Action: &callback.CallBackAction{Value: map[string]any{
				"action": "act:/notify on", "session_key": "feishu:chat:ou_allowed",
			}},
			Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original-card"},
		},
	})
	if err != nil || resp != nil {
		t.Fatalf("disallowed callback should be ignored: %#v, %v", resp, err)
	}
}

func TestAutoRetryCardCallbackActorAndAllowList(t *testing.T) {
	for _, actor := range []string{"ou_allowed", "ou_guest", ""} {
		p, err := New(map[string]any{"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true, "allow_from": "ou_allowed"})
		if err != nil {
			t.Fatal(err)
		}
		ip := p.(*interactivePlatform)
		calls := 0
		ip.SetAuthenticatedCardNavigationHandler(func(action, key, user string) *core.Card {
			calls++
			if action != "act:/autoretry on" || key != "feishu:chat:owner" || user != "ou_allowed" {
				t.Fatalf("bad routing %q %q %q", action, key, user)
			}
			return core.NewCard().Title("Auto Retry", "green").Markdown("On").Build()
		})
		resp, err := ip.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: actor},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "act:/autoretry on", "session_key": "feishu:chat:owner"}},
			Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "original"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if actor == "ou_allowed" {
			if calls != 1 || resp == nil || resp.Card == nil {
				t.Fatal("missing in-place update")
			}
		} else if calls != 0 || resp != nil {
			t.Fatal("unverified actor reached handler")
		}
	}
}

func TestProtectCardCallbackRequiresVerifiedActorAndRoute(t *testing.T) {
	for _, action := range []string{"act:/protect on button", "act:/protect install single-use", "act:/protect cancel single-use", "act:/protect confirm single-use", "nav:/protect", "cmd:/protect off", "cmd:/PROTECT on", "cmd:/prot off"} {
		checkOriginalCardRoute(t, action)
	}
}

func TestDisplayCardCallbackActorAndAllowList(t *testing.T) {
	for _, actor := range []string{"ou_allowed", "ou_guest", ""} {
		p, err := New(map[string]any{"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true, "allow_from": "ou_allowed"})
		if err != nil {
			t.Fatal(err)
		}
		ip := p.(*interactivePlatform)
		calls := 0
		ip.SetAuthenticatedCardNavigationHandler(func(action, key, user string) *core.Card {
			calls++
			if action != "act:/display rich" || key != "feishu:chat:owner" || user != "ou_allowed" {
				t.Fatalf("bad display callback identity %q %q %q", action, key, user)
			}
			return core.NewCard().Title("Display", "blue").Markdown("rich").Build()
		})
		resp, err := ip.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: actor},
			Action: &callback.CallBackAction{Value: map[string]any{
				"action": "act:/display rich", "session_key": "feishu:chat:owner",
			}},
			Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if actor == "ou_allowed" {
			if calls != 1 || resp == nil || resp.Card == nil {
				t.Fatal("display callback did not update original card")
			}
		} else if calls != 0 || resp != nil {
			t.Fatal("unverified display actor reached handler")
		}
	}
}

func TestNotifyCardFormSubmitReturnsUpdatedCardInPlace(t *testing.T) {
	f := newNativeFormFixture(t)
	f.engine.SetProjectStateStore(core.NewProjectStateStore(t.TempDir() + "/state.json"))
	f.engine.SetAttentionNotify(core.DefaultAttentionNotifyCfg())
	card := f.command(t, "/notify")
	form := nativeFormFind(card, func(item map[string]any) bool {
		return item["tag"] == "form" && item["name"] == "notify"
	})
	if form == nil {
		t.Fatal("form-capable platform did not render the notify form")
	}
	triggers := nativeFormFind(form, func(item map[string]any) bool { return item["name"] == "triggers" })
	if triggers == nil || triggers["tag"] != "multi_select_static" {
		t.Fatalf("missing triggers multi-select: %+v", triggers)
	}
	response := f.click(t, card, "/notify save", map[string]any{"triggers": []any{"turn_complete", "error"}})
	if response.Card == nil {
		t.Fatalf("save did not return the updated card: %+v", response.Toast)
	}
	updated := nativeFormJSON(t, response.Card.Data)
	saved := nativeFormFind(updated, func(item map[string]any) bool { return item["name"] == "triggers" })
	if saved == nil {
		t.Fatal("updated card lost the form")
	}
	selected, _ := saved["selected_values"].([]any)
	if len(selected) != 2 {
		t.Fatalf("selected_values = %#v, want 2 entries", saved["selected_values"])
	}
	rendered, _ := json.Marshal(updated)
	if !strings.Contains(string(rendered), "Attention alerts: **On**") {
		t.Fatalf("saved selection did not render the enabled status: %s", rendered)
	}
	// The all-off action also updates in place and clears the selection.
	allOff := f.click(t, updated, "/notify none", nil)
	if allOff.Card == nil {
		t.Fatalf("all-off did not update the card: %+v", allOff.Toast)
	}
	after := nativeFormJSON(t, allOff.Card.Data)
	if form := nativeFormFind(after, func(item map[string]any) bool { return item["tag"] == "form" }); form == nil {
		t.Fatal("all-off response lost the form")
	}
	rendered, _ = json.Marshal(after)
	if !strings.Contains(string(rendered), "Attention alerts: **Off**") {
		t.Fatalf("all-off did not render the disabled status: %s", rendered)
	}
	// The close button returns the card without writing.
	closed := f.click(t, after, "/notify close", nil)
	if closed.Card == nil {
		t.Fatalf("close did not return the card: %+v", closed.Toast)
	}
	closedCard, _ := json.Marshal(nativeFormJSON(t, closed.Card.Data))
	if !strings.Contains(string(closedCard), "Attention alerts: **Off**") {
		t.Fatalf("close changed the rendered status: %s", closedCard)
	}
}
