package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

type nativeFormFixture struct {
	p      *interactivePlatform
	engine *core.Engine
	agent  *readinessRelayAgent
	relay  *core.RelayManager
	key    string
}

func newNativeFormFixture(t *testing.T) *nativeFormFixture {
	return newNativeFormWorkers(t, nil, "b")
}

func newNativeFormWorkers(t *testing.T, workers map[string]core.Agent, names ...string) *nativeFormFixture {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "form-fixture-token"})
			return
		}
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "form-fixture-message"}})
	}))
	t.Cleanup(server.Close)
	rm := core.NewRelayManager(t.TempDir())
	if len(workers) > 0 {
		// Let the compose callback return while controlled workers are still running.
		rm.SetTimeout(20 * time.Millisecond)
	}
	t.Cleanup(func() { _ = rm.Close() })
	var fixtures []*nativeFormFixture
	for _, name := range append([]string{"a"}, names...) {
		platform, err := New(map[string]any{
			"app_id": "form-fixture-" + name, "app_secret": "fixture", "domain": server.URL,
			"enable_feishu_card": true, "allow_from": "admin-" + name,
			"reaction_emoji": "none", "done_emoji": "none",
		})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*interactivePlatform)
		p.privateChats = map[string]bool{"chat-" + name: true}
		agent := &readinessRelayAgent{session: &readinessRelaySession{id: "form-" + name, events: make(chan core.Event, 20)}}
		backend := workers[name]
		if backend == nil {
			backend = agent
		}
		e := core.NewEngine(name, backend, []core.Platform{p}, "", core.LangEnglish)
		e.SetAdminFrom("admin-" + name)
		e.SetRelayManager(rm)
		e.SetStreamPreviewCfg(core.StreamPreviewCfg{})
		e.SetReplyFooterEnabled(false)
		e.SetAttentionNotify(core.AttentionNotifyCfg{})
		rm.RegisterEngine(name, e)
		p.handler = e.ReceiveMessage
		p.SetLifecycleHandler(e)
		group := &sharedWSGroup{platforms: []*Platform{p.Platform}}
		group.setLifecycle(true, nil)
		t.Cleanup(func() { _ = e.Stop() })
		fixtures = append(fixtures, &nativeFormFixture{p: p, engine: e, agent: agent, relay: rm, key: "feishu:chat-" + name + ":admin-" + name})
	}
	rm.SetInstanceAdmins([]core.RelayInstanceAdmin{{Project: "a", Platform: "feishu", User: "admin-a"}})
	fixtures[0].command(t, "/relay on")
	for i, name := range names {
		fixtures[i+1].command(t, "/bind here")
		fixtures[0].command(t, "/bind "+name)
	}
	fixtures[0].agent = fixtures[1].agent
	return fixtures[0]
}

func (f *nativeFormFixture) command(t *testing.T, command string) map[string]any {
	t.Helper()
	parts := strings.Split(f.key, ":")
	done := make(chan cardFormResult, 4)
	f.engine.ReceiveMessage(f.p, &core.Message{
		Platform: "feishu", SessionKey: f.key, UserID: parts[2], Content: command,
		ReplyCtx: replyContext{chatID: parts[1], sessionKey: f.key, privateChat: true, formResult: done},
	})
	select {
	case result := <-done:
		if result.card == nil {
			return map[string]any{"message": result.message}
		}
		return nativeFormJSON(t, renderCardMap(result.card, f.key))
	case <-time.After(time.Second):
		t.Fatalf("command produced no feedback: %s", command)
		return nil
	}
}

func nativeFormJSON(t *testing.T, value any) map[string]any {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func nativeFormFind(value any, match func(map[string]any) bool) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		if match(item) {
			return item
		}
		for _, child := range item {
			if found := nativeFormFind(child, match); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range item {
			if found := nativeFormFind(child, match); found != nil {
				return found
			}
		}
	}
	return nil
}

func (f *nativeFormFixture) click(t *testing.T, card map[string]any, action string, values map[string]any) *callback.CardActionTriggerResponse {
	t.Helper()
	button := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		return value["action"] == "cmd:"+action
	})
	if button == nil {
		t.Fatalf("rendered card has no action %s", action)
	}
	response, err := f.p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "admin-a"},
		Action: &callback.CallBackAction{
			Value: button["value"].(map[string]any), FormValue: values,
		},
		Context: &callback.Context{OpenChatID: "chat-a", OpenMessageID: "exact-form-card"},
	}})
	if err != nil || response == nil {
		t.Fatalf("callback returned no feedback: %v", err)
	}
	if response.Card == nil && (response.Toast == nil || response.Toast.Type != "error") {
		t.Fatalf("callback was discarded or only returned a loading toast: %+v", response)
	}
	return response
}

func TestRelayNativeFormEngine_SelectionRefreshPreviewAndBindingRemoval(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/bind")
	projects := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == "projects" })
	if projects == nil || projects["tag"] != "multi_select_static" {
		t.Fatal("missing project multi-select")
	}
	selected, _ := projects["selected_values"].([]any)
	if len(selected) != 1 {
		t.Fatal("existing binding was not preselected")
	}
	if nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		return value["action"] == "cmd:/relay manage select-filter"
	}) != nil {
		t.Fatal("redundant filter action remains visible beside native project search")
	}
	for _, action := range []string{"select-refresh", "select-refresh"} {
		response := f.click(t, card, "/relay manage "+action, map[string]any{"projects": selected})
		if response.Card == nil {
			t.Fatalf("navigation failed: %+v", response.Toast)
		}
		card = nativeFormJSON(t, response.Card.Data)
		projects = nativeFormFind(card, func(item map[string]any) bool { return item["name"] == "projects" })
		if projects == nil || len(projects["selected_values"].([]any)) != 1 {
			t.Fatal("navigation lost saved selection")
		}
	}
	old := card
	preview := f.click(t, card, "/relay manage select-preview", map[string]any{"projects": []any{}, "preset": "blocked"})
	if preview.Card == nil {
		t.Fatalf("preview failed: %+v", preview.Toast)
	}
	card = nativeFormJSON(t, preview.Card.Data)
	confirm := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/relay manage batch-confirm ")
	})
	if confirm == nil {
		t.Fatal("selection did not reach real batch creation")
	}
	action := strings.TrimPrefix(confirm["value"].(map[string]any)["action"].(string), "cmd:")
	f.click(t, card, action, nil)
	compose := f.command(t, "/relay manage compose")
	b, _ := json.Marshal(compose)
	if !strings.Contains(string(b), "bind a project") {
		t.Fatal("confirmed removal did not change the visible collaboration menu")
	}
	stale := f.click(t, old, "/relay manage select-refresh", map[string]any{"projects": selected})
	if stale.Toast == nil || stale.Toast.Type != "error" {
		t.Fatal("old card was accepted after a newer submission")
	}
	if f.agent.session.turns.Load() != 0 {
		t.Fatal("configuration fields reached the agent")
	}
}

func TestRelayNativeFormEngine_ComposeDispatchesExactlyOnce(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/relay manage compose")
	values := map[string]any{"target": "b", "message": "FORM_ENTRY_ACK"}
	response := f.click(t, card, "/relay manage compose-submit", values)
	if response.Card == nil {
		t.Fatalf("compose failed: %+v", response.Toast)
	}
	f.click(t, card, "/relay manage compose-submit", values)
	deadline := time.Now().Add(3 * time.Second)
	for f.agent.session.turns.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.agent.session.turns.Load() != 1 {
		t.Fatal("native form did not dispatch exactly one agent turn")
	}
	result := f.command(t, "/relay manage tasks")
	b, _ := json.Marshal(result)
	if !strings.Contains(string(b), "b") || strings.Contains(string(b), "No tasks") {
		t.Fatal("dispatched task is absent from the user's task history")
	}
}

func TestRelayNativeFormEngine_UnknownFormNeverEntersConversation(t *testing.T) {
	f := newNativeFormFixture(t)
	done := make(chan cardFormResult, 1)
	f.engine.ReceiveMessage(f.p, &core.Message{
		Platform: "feishu", SessionKey: f.key, UserID: "admin-a", Content: "/unknown form",
		Form:     &core.CardFormSubmission{ID: "unknown", Values: map[string]string{"secret": "never-forward-this"}},
		ReplyCtx: replyContext{chatID: "chat-a", sessionKey: f.key, privateChat: true, formResult: done},
	})
	select {
	case result := <-done:
		if result.message == "" || strings.Contains(result.message, "never-forward-this") {
			t.Fatal("invalid form feedback missing or leaked a field")
		}
	case <-time.After(time.Second):
		t.Fatal("unknown form was silently discarded")
	}
	if f.agent.session.turns.Load() != 0 {
		t.Fatal("unknown form reached the model")
	}
}

func TestRelaySharingReviewNativeCallbackPreservesFormIdentityAndSelection(t *testing.T) {
	f := newNativeFormFixture(t)
	id := relaytask.NewID()
	for _, action := range []string{"share-approve", "share-reject", "share-review-all", "share-review-clear"} {
		command := "/relay manage " + action + " " + id + " 3"
		if !core.IsNativeFormCommand(command) {
			t.Fatal("parameterized sharing review was not recognized as a form", action)
		}
		received := make(chan *core.Message, 1)
		f.p.handler = func(_ core.Platform, message *core.Message) {
			received <- message
			message.ReplyCtx.(replyContext).formResult <- cardFormResult{card: core.NewCard().Title("Reviewed", "blue").Build()}
		}
		card := core.NewCard().Form(core.CardForm{ID: id + ":3", Fields: []core.CardFormField{{Name: "projects", Multi: true, Options: []core.CardSelectOption{{Text: "a@peer", Value: "a"}, {Text: "b@peer", Value: "b"}}}}, Submit: core.PrimaryBtn("Review", "cmd:"+command), Cancel: core.DefaultBtn("Back", "cmd:/relay manage share-home")}).Build()
		response := f.click(t, nativeFormJSON(t, renderCardMap(card, f.key)), command, map[string]any{"projects": []any{"b"}})
		if response.Card == nil {
			t.Fatal("review callback failed", response.Toast)
		}
		message := <-received
		if message.Form == nil || message.Form.ID != id+":3" || message.Form.Values["projects"] != "b" || message.Content != command || message.UserID != "admin-a" || message.SessionKey != f.key {
			t.Fatal("review lost actor, saved form, or selected project")
		}
	}
	for _, command := range []string{"/relay manage share-approve", "/relay manage share-approve " + id + " 0", "/relay manage share-approve " + id + " 1 extra", "/relay manage arbitrary " + id + " 1"} {
		if core.IsNativeFormCommand(command) {
			t.Fatal("invalid parameterized form accepted", command)
		}
	}
}
