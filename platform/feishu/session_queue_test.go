package feishu

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/rivo/uniseg"
	"github.com/stretchr/testify/require"
)

func TestSessionQueueNativeDropdownAndEdit(t *testing.T) {
	f := newNativeFormFixture(t)
	s := f.engine.GetSessions().GetOrCreateActive(f.key)
	gen, ok := s.TryLock()
	require.True(t, ok)
	defer s.Unlock(gen)
	// checkFit 检查渲染后的每个按钮行：最多两列，并排时每个标签不超过 10 个显示单元。
	checkFit := func(card map[string]any) {
		t.Helper()
		cramped := nativeFormFind(card, func(m map[string]any) bool {
			columns, _ := m["columns"].([]any)
			if m["tag"] != "column_set" || len(columns) < 2 {
				return false
			}
			return len(columns) > 2 || nativeFormFind(columns, func(b map[string]any) bool {
				text, _ := b["text"].(map[string]any)
				label, _ := text["content"].(string)
				return b["tag"] == "button" && uniseg.StringWidth(label) > 10
			}) != nil
		})
		require.Nil(t, cramped, "queue controls must fit narrow screens")
	}
	for i := 1; i <= 100; i++ {
		id := fmt.Sprintf("msg-%03d", i)
		done := make(chan cardFormResult, 1)
		f.engine.ReceiveMessage(f.p, &core.Message{Platform: "feishu", UserID: "admin-a", SessionKey: f.key, MessageID: id, Content: fmt.Sprintf("%s-%d", strings.Repeat("测试任务", 28), i), ReplyCtx: replyContext{messageID: id, sessionKey: f.key, chatID: "chat-a", privateChat: true, formResult: done}})
		select {
		case receipt := <-done:
			require.NotNil(t, receipt.card, receipt.message)
			checkFit(nativeFormJSON(t, renderCardMap(receipt.card, f.key)))
		case <-time.After(time.Second):
			t.Fatal("no admission card")
		}
	}
	card := f.command(t, "/queue")
	selectBox := nativeFormFind(card, func(m map[string]any) bool { return m["tag"] == "select_static" })
	require.NotNil(t, selectBox)
	opts := selectBox["options"].([]any)
	require.Len(t, opts, 100)
	checkMenu := func(card map[string]any) {
		t.Helper()
		checkFit(card)
		raw, err := json.Marshal(card)
		require.NoError(t, err)
		body, err := json.Marshal(map[string]string{"msg_type": "interactive", "content": string(raw)})
		require.NoError(t, err)
		t.Logf("100-option request: %d bytes", len(body))
		require.Less(t, len(body), 30000)
	}
	checkMenu(card)
	pick := opts[85].(map[string]any)["value"].(string)
	event := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "admin-a"}, Action: &callback.CallBackAction{Tag: "select_static", Value: selectBox["value"].(map[string]any), Option: pick}, Context: &callback.Context{OpenChatID: "chat-a", OpenMessageID: "queue-card"}}}
	response, err := f.p.onCardAction(event)
	require.NoError(t, err)
	require.NotNil(t, response)
	require.NotNil(t, response.Card)
	card = nativeFormJSON(t, response.Card.Data)
	checkMenu(card)
	event.Event.Operator.OpenID = "other"
	response, err = f.p.onCardAction(event)
	require.NoError(t, err)
	require.Nil(t, response)
	event.Event.Operator.OpenID = "admin-a"
	event.Event.Context.OpenChatID = "chat-b"
	response, err = f.p.onCardAction(event)
	require.NoError(t, err)
	require.Nil(t, response)
	action := func(c map[string]any, op string) string {
		t.Helper()
		found := nativeFormFind(c, func(m map[string]any) bool {
			v, _ := m["action"].(string)
			return strings.HasPrefix(v, "cmd:/queue "+op+" ")
		})
		require.NotNil(t, found, op)
		return strings.TrimPrefix(found["action"].(string), "cmd:")
	}
	click := func(c map[string]any, op string, values map[string]any) map[string]any {
		t.Helper()
		resp := f.click(t, c, action(c, op), values)
		require.NotNil(t, resp.Card, "%+v", resp.Toast)
		next := nativeFormJSON(t, resp.Card.Data)
		checkFit(next)
		return next
	}
	edit := click(card, "edit", nil)
	field := nativeFormFind(edit, func(m map[string]any) bool { return m["name"] == "prompt" })
	require.Equal(t, "multiline_text", field["input_type"])
	require.True(t, strings.HasSuffix(field["default_value"].(string), "-86"))
	edited := click(edit, "save", map[string]any{"prompt": "new text\nsecond line"})
	stale := f.click(t, edit, action(edit, "save"), map[string]any{"prompt": "wrong"})
	require.Nil(t, stale.Card)
	require.NotNil(t, stale.Toast)
	moved := click(click(edited, "move", nil), "place", map[string]any{"pos": "3"})
	selectBox = nativeFormFind(moved, func(m map[string]any) bool { return m["tag"] == "select_static" })
	opt := selectBox["options"].([]any)[2].(map[string]any)
	require.Contains(t, opt["text"].(map[string]any)["content"], "new text")
	schedule := click(moved, "time", nil)
	require.NotNil(t, nativeFormFind(schedule, func(m map[string]any) bool { return m["tag"] == "picker_datetime" }))
	// The native picker includes the UTC offset in form_value, unlike text input.
	scheduled := click(schedule, "schedule", map[string]any{"at": "2099-01-01 12:34 +0800", "delay": "10m"})
	require.NotNil(t, nativeFormFind(scheduled, func(m map[string]any) bool {
		return m["content"] == "2099-01-01 12:34 UTC+8"
	}))
	reschedule := click(scheduled, "time", nil)
	past := f.click(t, reschedule, action(reschedule, "schedule"), map[string]any{"at": "2000-01-01 12:34 +0800", "delay": "idle"})
	require.Nil(t, past.Card)
	require.NotNil(t, past.Toast)
	require.Contains(t, past.Toast.Content, "future")
	scheduled = click(reschedule, "schedule", map[string]any{"delay": "30m"})
	removed := click(click(scheduled, "delete", nil), "remove", nil)
	selectBox = nativeFormFind(removed, func(m map[string]any) bool { return m["tag"] == "select_static" })
	require.Len(t, selectBox["options"], 99)
}

func TestSessionQueueNativeAttachmentCaption(t *testing.T) {
	f := newNativeFormFixture(t)
	s := f.engine.GetSessions().GetOrCreateActive(f.key)
	gen, ok := s.TryLock()
	require.True(t, ok)
	defer s.Unlock(gen)
	done := make(chan cardFormResult, 1)
	f.engine.ReceiveMessage(f.p, &core.Message{
		Platform: "feishu", UserID: "admin-a", SessionKey: f.key, MessageID: "msg-media",
		Files:    []core.FileAttachment{{FileName: "a.txt", Data: []byte("body")}},
		ReplyCtx: replyContext{messageID: "msg-media", sessionKey: f.key, chatID: "chat-a", privateChat: true, formResult: done},
	})
	var card map[string]any
	select {
	case receipt := <-done:
		require.NotNil(t, receipt.card, receipt.message)
		card = nativeFormJSON(t, renderCardMap(receipt.card, f.key))
	case <-time.After(time.Second):
		t.Fatal("no admission card")
	}
	field := nativeFormFind(card, func(m map[string]any) bool { return m["name"] == "prompt" })
	require.NotNil(t, field)
	require.Equal(t, "multiline_text", field["input_type"])
	ps := nativeFormFind(card, func(m map[string]any) bool {
		v, _ := m["value"].(map[string]any)
		action, _ := v["action"].(string)
		return strings.HasPrefix(action, "cmd:/queue ps ")
	})
	require.NotNil(t, ps, "带附件条目也必须提供“转为 /ps”按钮")
	submit := nativeFormFind(card, func(m map[string]any) bool {
		v, _ := m["value"].(map[string]any)
		action, _ := v["action"].(string)
		return strings.HasPrefix(action, "cmd:/queue prompt ")
	})
	require.NotNil(t, submit)
	op := strings.TrimPrefix(submit["value"].(map[string]any)["action"].(string), "cmd:")
	resp := f.click(t, card, op, map[string]any{"prompt": "说明文字"})
	require.NotNil(t, resp.Card, "%+v", resp.Toast)
	next := nativeFormJSON(t, resp.Card.Data)
	require.NotNil(t, nativeFormFind(next, func(m map[string]any) bool {
		content, _ := m["content"].(string)
		return strings.Contains(content, "说明文字")
	}))
	stale := f.click(t, card, op, map[string]any{"prompt": "late"})
	require.Nil(t, stale.Card)
	require.NotNil(t, stale.Toast)
}
