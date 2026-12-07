package feishu

import (
	"encoding/json"
	"strings"
	"testing"
)

func workflowConfirm(t *testing.T, f *nativeFormFixture, card map[string]any, prefix string) map[string]any {
	t.Helper()
	button := nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:"+prefix)
	})
	if button == nil {
		t.Fatal("missing confirmation", prefix)
	}
	action := strings.TrimPrefix(button["value"].(map[string]any)["action"].(string), "cmd:")
	response := f.click(t, card, action, nil)
	if response.Card == nil {
		t.Fatal("confirmation failed", response.Toast)
	}
	return nativeFormJSON(t, response.Card.Data)
}

func TestRelayNativeFormWorkflowBindingsBlockAndUnbind(t *testing.T) {
	f := newNativeFormFixture(t)
	for _, action := range []string{"permission", "unbind"} {
		card := f.command(t, "/relay manage bindings-edit")
		field := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == "items" })
		if field == nil || field["tag"] != "multi_select_static" {
			t.Fatal("binding management is not a native multiselect")
		}
		options := field["options"].([]any)
		if len(options) != 1 {
			t.Fatal("wrong bound project count")
		}
		id := options[0].(map[string]any)["value"]
		preview := f.click(t, card, "/relay manage bulk-preview", map[string]any{"items": []any{id}, "action": action, "value": "blocked"})
		if preview.Card == nil {
			t.Fatal("bulk form callback failed", preview.Toast)
		}
		workflowConfirm(t, f, nativeFormJSON(t, preview.Card.Data), "/relay manage batch-confirm ")
		bindings := f.command(t, "/relay manage bindings")
		body, _ := json.Marshal(bindings)
		if action == "permission" && (!strings.Contains(string(body), "b@") || !strings.Contains(string(body), "Block outgoing")) {
			t.Fatal("blocking lost binding or status")
		}
		if action == "unbind" && strings.Contains(string(body), "b@") {
			t.Fatal("native bulk unbind left binding visible")
		}
	}
	if f.agent.session.turns.Load() != 0 {
		t.Fatal("management form entered model conversation")
	}
}

func TestRelayNativeFormWorkflowAccessGrantHasIndependentRole(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/relay manage access-edit")
	field := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == "items" })
	if field == nil || field["tag"] != "multi_select_static" {
		t.Fatal("access grants are not a native multiselect")
	}
	var selected any
	for _, option := range field["options"].([]any) {
		o := option.(map[string]any)
		if strings.HasPrefix(o["text"].(map[string]any)["content"].(string), "b ·") {
			selected = o["value"]
		}
	}
	if selected == nil {
		t.Fatal("other App administrator not offered")
	}
	preview := f.click(t, card, "/relay manage bulk-preview", map[string]any{"items": []any{selected}, "action": "grant", "value": "directory"})
	if preview.Card == nil {
		t.Fatal("access preview failed", preview.Toast)
	}
	workflowConfirm(t, f, nativeFormJSON(t, preview.Card.Data), "/relay manage bulk-confirm ")
	updated := f.command(t, "/relay manage access-edit")
	body, _ := json.Marshal(updated)
	if !strings.Contains(string(body), "Directory access") {
		t.Fatal("directory grant missing after callback")
	}
	stale := f.click(t, card, "/relay manage bulk-preview", map[string]any{"items": []any{selected}, "action": "grant", "value": "administrator"})
	if stale.Toast == nil || stale.Toast.Type != "error" {
		t.Fatal("old card silently escalated permission")
	}
}

func TestRelayNativeFormWorkflowActionsHaveFullRows(t *testing.T) {
	f := newNativeFormFixture(t)
	for _, command := range []string{"/relay manage bindings-edit", "/relay manage access-edit", "/relay manage compose", "/bind", "/relay on", "/relay peer"} {
		card := f.command(t, command)
		var visit func(any)
		visit = func(value any) {
			switch item := value.(type) {
			case map[string]any:
				if item["tag"] == "column_set" {
					columns, _ := item["columns"].([]any)
					if len(columns) > 1 {
						t.Fatalf("%s retains side-by-side mobile form buttons", command)
					}
				}
				for _, child := range item {
					visit(child)
				}
			case []any:
				for _, child := range item {
					visit(child)
				}
			}
		}
		visit(card)
	}
}
