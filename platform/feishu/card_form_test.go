package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestRelaySetupFormPrefillsOnlyNonSecretFields(t *testing.T) {
	form := core.CardForm{ID: "setup", Fields: []core.CardFormField{
		{Name: "mode", DefaultValue: "cloudstudio"},
		{Name: "port", DefaultValue: "9000"},
		{Name: "invitation", Secret: true, DefaultValue: "must-not-render"},
	}}
	inputs := renderInputForm(form, "session")["elements"].([]map[string]any)
	if inputs[0]["default_value"] != "cloudstudio" || inputs[1]["default_value"] != "9000" {
		t.Fatal("listener setup lost its editable defaults")
	}
	if _, exists := inputs[2]["default_value"]; exists {
		t.Fatal("secret field was prefilled")
	}
}

func TestProviderFormRenderingUsesNativeNamedInputs(t *testing.T) {
	form := core.CardForm{
		ID: "opaque-form-id",
		Fields: []core.CardFormField{
			{Name: "name", Label: "Provider 名称", Required: true, MaxLength: 64},
			{Name: "base_url", Label: "API 地址", Required: true, MaxLength: 2048},
			{Name: "api_key", Label: "API Key", Required: true, Secret: true, MaxLength: 8192},
			{Name: "model", Label: "模型（可选）", MaxLength: 200},
		},
		Submit: core.PrimaryBtn("保存", "cmd:/provider new submit"),
		Cancel: core.DefaultBtn("取消", "cmd:/provider new cancel"),
	}
	rendered := renderCardMap(core.NewCard().Form(form).Build(), "feishu:chat:owner")
	native := rendered["elements"].([]map[string]any)[0]
	if native["tag"] != "form" {
		t.Fatal("missing native form container")
	}
	elements := native["elements"].([]map[string]any)
	for i, name := range []string{"name", "base_url", "api_key", "model"} {
		field := elements[i]
		if field["tag"] != "input" || field["name"] != name || field["required"] != (i != 3) || field["label_position"] != "top" {
			t.Fatalf("bad native input: %v", field)
		}
		if max, ok := field["max_length"].(int); !ok || max < 1 || max > 1000 {
			t.Fatal("input length violates the published Feishu schema")
		}
		if name == "api_key" && field["input_type"] != "password" {
			t.Fatal("API Key is not masked")
		}
		if _, ok := field["default_value"]; ok {
			t.Fatal("input unexpectedly echoes a saved credential")
		}
	}
	columns := elements[4]["columns"].([]map[string]any)
	for i, column := range columns {
		button := column["elements"].([]map[string]any)[0]
		value := button["value"].(map[string]string)
		if value["form_id"] != form.ID || value["session_key"] != "feishu:chat:owner" {
			t.Fatal("form callback lost its scope")
		}
		if i == 0 && button["action_type"] != "form_submit" {
			t.Fatal("Save does not submit input values")
		}
		if i == 1 && button["action_type"] != "request" {
			t.Fatal("Cancel must not validate required inputs")
		}
	}
}

func TestProviderMenuRendersFourExplicitRows(t *testing.T) {
	card := core.NewCard().ButtonsEqual(core.DefaultBtn("导入", "cmd:/provider import"), core.DefaultBtn("导出", "cmd:/provider export")).
		ButtonsEqual(core.PrimaryBtn("New", "cmd:/provider new"), core.DefaultBtn("强制同步", "cmd:/provider import --force")).
		ButtonsEqual(core.DefaultBtn("添加服务商", "nav:/provider/add")).ButtonsEqual(core.DefaultBtn("返回", "nav:/help")).Build()
	rows := renderCardMap(card, "feishu:chat:owner")["elements"].([]map[string]any)
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4", len(rows))
	}
	for i, count := range []int{2, 2, 1, 1} {
		columns := rows[i]["columns"].([]map[string]any)
		if rows[i]["tag"] != "column_set" || len(columns) != count {
			t.Fatal("row layout depends on automatic wrapping")
		}
		for _, col := range columns {
			button := col["elements"].([]map[string]any)[0]
			if col["weight"] != 1 || button["width"] != "fill" {
				t.Fatal("buttons must fill their equal-width columns")
			}
		}
	}
}

func TestProviderFormCallbacksKeepValuesStructuredAndRetainInputsOnError(t *testing.T) {
	for _, action := range []string{"submit", "invalid", "cancel"} {
		t.Run(action, func(t *testing.T) {
			platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*interactivePlatform)
			seen := make(chan *core.Message, 1)
			p.handler = func(received core.Platform, msg *core.Message) {
				seen <- msg
				if action == "invalid" {
					_ = received.Reply(context.Background(), msg.ReplyCtx, "API address is invalid")
					return
				}
				cs := received.(core.CardSender)
				_ = cs.ReplyCard(context.Background(), msg.ReplyCtx, core.NewCard().Title("Provider", "indigo").Markdown("Saved").Build())
			}
			suffix := "submit"
			if action == "cancel" {
				suffix = "cancel"
			}
			event := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{OpenID: "owner"},
				Action: &callback.CallBackAction{
					Value:     map[string]any{"action": "cmd:/provider new " + suffix, "form_id": "opaque-id", "session_key": "feishu:chat:someone-else"},
					FormValue: map[string]any{"name": " new-api ", "base_url": " https://api.example.com/v1 ", "api_key": " fixture-secret-with-spaces ", "model": "model-1", "unexpected": "ignored"},
				},
				Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "form-card"},
			}}
			resp, err := p.onCardAction(event)
			if err != nil || resp == nil {
				t.Fatalf("callback failed: %v", err)
			}
			msg := <-seen
			if msg.Form == nil || msg.Form.ID != "opaque-id" || msg.SessionKey != "feishu:chat:owner" || msg.UserID != "owner" || msg.Content != "/provider new "+suffix {
				t.Fatal("form lost clicker's identity or its structured payload")
			}
			if strings.Contains(msg.Content, "fixture-secret") {
				t.Fatal("credential was converted into command text")
			}
			if suffix == "submit" && (msg.Form.Values["api_key"] != " fixture-secret-with-spaces " || len(msg.Form.Values) != 4) {
				t.Fatal("native values were split or unknown fields were accepted")
			}
			if suffix == "cancel" && len(msg.Form.Values) != 0 {
				t.Fatal("Cancel collected sensitive inputs")
			}
			if action == "invalid" {
				if resp.Card != nil || resp.Toast == nil || resp.Toast.Type != "error" {
					t.Fatal("invalid input must retain the original form and show feedback")
				}
			} else if resp.Card == nil {
				t.Fatal("completed form was not replaced with the menu")
			}
			encoded, _ := json.Marshal(resp)
			if strings.Contains(string(encoded), "fixture-secret") {
				t.Fatal("callback response leaked credentials")
			}
		})
	}
}

func TestRelayMenuAndPeerButtonsUpdateTheClickedCard(t *testing.T) {
	for _, action := range []string{"cmd:/relay", "cmd:/relay peer", "cmd:/relay peer share", "cmd:/bind", "cmd:/relay manage inbox-check", "cmd:/relay setup"} {
		t.Run(action, func(t *testing.T) {
			platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
			if err != nil {
				t.Fatal(err)
			}
			p := platform.(*interactivePlatform)
			p.privateChats = map[string]bool{"chat": true}
			p.handler = func(received core.Platform, msg *core.Message) {
				if msg.UserID != "owner" || msg.SessionKey != "feishu:chat:owner" {
					t.Error("callback inherited a forwarded owner")
				}
				_ = received.(core.CardSender).ReplyCard(context.Background(), msg.ReplyCtx, core.NewCard().Title("Relay", "blue").Markdown("Updated original").Build())
			}
			response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "owner"}, Action: &callback.CallBackAction{Value: map[string]any{"action": action, "session_key": "feishu:chat:other"}}, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "clicked-card"}}})
			if err != nil || response == nil || response.Card == nil || response.Card.Type != "raw" {
				t.Fatal("button did not replace original card", response, err)
			}
		})
	}
}

func TestRelayPrivateChatProviderDistributionVerifiesScopeAfterRestart(t *testing.T) {
	var lookups atomic.Int32
	server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		lookups.Add(1)
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	})
	for _, scope := range []string{"", "local", "pick", "instance", "all"} {
		p := privateChatTestPlatform(t, server.URL)
		before := lookups.Load()
		event := privateChatTestEvent("cmd:/provider new submit")
		event.Event.Action.Value["form_id"] = "new-form"
		if scope != "" {
			event.Event.Action.FormValue = map[string]any{"sync": scope}
		}
		wantPrivate := scope != "" && scope != "local"
		var handled atomic.Bool
		p.handler = func(received core.Platform, msg *core.Message) {
			if msg.Form == nil || msg.Form.Values["sync"] != scope || p.IsPrivateChat(msg.ReplyCtx) != wantPrivate {
				t.Error("incorrect verification or scope for provider form", scope)
			}
			handled.Store(true)
			_ = received.Reply(context.Background(), msg.ReplyCtx, "handled")
		}
		response, err := p.onCardAction(event)
		if err != nil || response == nil || !handled.Load() || (lookups.Load() > before) != wantPrivate {
			t.Fatal("unexpected provider chat lookup", scope, err)
		}
	}
}

func TestProviderFormCallbackRejectsUnverifiedActors(t *testing.T) {
	for _, actor := range []string{"guest", ""} {
		platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.handler = func(core.Platform, *core.Message) { t.Error("disallowed actor reached form handler") }
		resp, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: actor},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "cmd:/provider new submit", "form_id": "opaque-id", "session_key": "feishu:chat:owner"}},
			Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "card"},
		}})
		if err != nil || resp != nil {
			t.Fatal("disallowed form callback should be ignored")
		}
	}
}

func TestRelayFormUsesRealActorAndTrustedPrivateContext(t *testing.T) {
	for _, private := range []bool{true, false} {
		platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.privateChats = map[string]bool{"chat": private}
		seen := make(chan *core.Message, 1)
		p.handler = func(received core.Platform, msg *core.Message) {
			seen <- msg
			_ = received.Reply(context.Background(), msg.ReplyCtx, "handled")
		}
		event := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "owner"}, Action: &callback.CallBackAction{Value: map[string]any{"action": "cmd:/relay peer submit", "form_id": "pair-form", "session_key": "feishu:chat:forged", "private": true}, FormValue: map[string]any{"invitation": "ccx1.fixture-secret", "private": "true"}}, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "form-card"}}}
		response, err := p.onCardAction(event)
		if err != nil || response == nil {
			t.Fatal(err)
		}
		msg := <-seen
		if msg.UserID != "owner" || msg.SessionKey != "feishu:chat:owner" || p.IsPrivateChat(msg.ReplyCtx) != private {
			t.Fatal("untrusted actor/chat context")
		}
		if msg.Content != "/relay peer submit" || msg.Form.Values["invitation"] != "ccx1.fixture-secret" {
			t.Fatal("secret escaped form payload")
		}
		b, _ := json.Marshal(response)
		if strings.Contains(string(b), "ccx1.") {
			t.Fatal("secret in feedback")
		}
	}
}

func TestUpgradeSecretAndPairDecisionCallbacksUpdateExactCard(t *testing.T) {
	for _, action := range []string{"cmd:/upgrade auth submit", "cmd:/relay peer decide request-id approve"} {
		platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.privateChats = map[string]bool{"chat": true}
		seen := make(chan *core.Message, 1)
		p.handler = func(received core.Platform, msg *core.Message) {
			seen <- msg
			_ = received.(core.CardSender).ReplyCard(context.Background(), msg.ReplyCtx, core.NewCard().Markdown("completed").Build())
		}
		response, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": action, "form_id": "form", "session_key": "feishu:chat:forged"}, FormValue: map[string]any{"token": "fixture-secret", "unexpected": "ignored"}},
			Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "exact-card"},
		}})
		if err != nil || response == nil || response.Card == nil {
			t.Fatal("callback did not replace original card", err)
		}
		msg := <-seen
		if msg.UserID != "owner" || msg.SessionKey != "feishu:chat:owner" || !p.IsPrivateChat(msg.ReplyCtx) {
			t.Fatal("actual actor lost")
		}
		if strings.Contains(msg.Content, "fixture-secret") {
			t.Fatal("credential entered message text")
		}
		if strings.Contains(action, "upgrade") {
			if msg.Form == nil || len(msg.Form.Values) != 1 || msg.Form.Values["token"] != "fixture-secret" {
				t.Fatal("secret form routing incomplete")
			}
		} else if msg.Form != nil {
			t.Fatal("decision incorrectly treated as a form submission")
		}
		encoded, _ := json.Marshal(response)
		if strings.Contains(string(encoded), "fixture-secret") {
			t.Fatal("secret echoed in response")
		}
	}
}

func TestRelayPermissionSelectionsBecomeStructuredValues(t *testing.T) {
	platform, err := New(map[string]any{"app_id": "cli_fixture", "app_secret": "fixture", "enable_feishu_card": true, "allow_from": "owner"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat": true}
	seen := make(chan *core.Message, 1)
	p.handler = func(received core.Platform, msg *core.Message) {
		seen <- msg
		_ = received.Reply(context.Background(), msg.ReplyCtx, "handled")
	}
	_, err = p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "cmd:/relay peer submit", "form_id": "form"}, FormValue: map[string]any{"operations": []any{"submit", "query", "input"}}},
		Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "form-card"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if msg := <-seen; msg.Form == nil || msg.Form.Values["operations"] != "submit,query,input" {
		t.Fatal("multi-select values lost")
	}
	_, err = p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "cmd:/relay manage steer-preview", "form_id": "batch"}, FormValue: map[string]any{"targets": []any{"left", "right"}, "mode": "auto", "message": "check mobile"}},
		Context:  &callback.Context{OpenChatID: "chat", OpenMessageID: "form-card"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-seen:
		if msg.Form == nil || msg.Form.ID != "batch" || msg.Form.Values["targets"] != "left,right" || msg.Form.Values["mode"] != "auto" || msg.Form.Values["message"] != "check mobile" || strings.Contains(msg.Content, "check mobile") {
			t.Fatal("batch form values leaked or lost")
		}
	default:
		t.Fatal("no batch form received")
	}
}

func TestRelayFormStackedButtonsAndEmptyProjectSelector(t *testing.T) {
	form := core.CardForm{ID: "catalog", StackButtons: true,
		Fields:       []core.CardFormField{{Name: "projects", Label: "Projects", Placeholder: "No matching projects", Multi: true, Disabled: true}},
		Submit:       core.PrimaryBtn("Preview", "cmd:/relay manage select-preview"),
		ExtraSubmits: []core.CardButton{core.DefaultBtn("Refresh", "cmd:/relay manage select-refresh")},
		Cancel:       core.DefaultBtn("Back", "cmd:/relay manage home"),
	}
	elements := renderInputForm(form, "feishu:chat:owner")["elements"].([]map[string]any)
	if elements[0]["tag"] != "multi_select_static" || elements[0]["disabled"] != true {
		t.Fatal("empty project list turned into a blank text input")
	}
	for _, row := range elements[1:] {
		columns := row["columns"].([]map[string]any)
		if len(columns) != 1 || columns[0]["elements"].([]map[string]any)[0]["width"] != "fill" {
			t.Fatal("form button does not occupy a full row")
		}
	}
}
