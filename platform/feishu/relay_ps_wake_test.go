package feishu

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/stretchr/testify/require"
)

type relayPSNativePrompt struct {
	text, messageID string
}

type relayPSNativeSession struct {
	*readinessRelaySession
	prompts chan relayPSNativePrompt
	inputs  chan string
}

func (s *relayPSNativeSession) Send(text, id string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	s.turns.Add(1)
	s.prompts <- relayPSNativePrompt{text: text, messageID: id}
	return nil
}

func (s *relayPSNativeSession) SteerUserInput(text string) (bool, error) {
	s.inputs <- text
	return true, nil
}

type relayPSNativeAgent struct {
	*readinessRelayAgent
	native *relayPSNativeSession
}

func newRelayPSNativeAgent(id string) *relayPSNativeAgent {
	base := &readinessRelaySession{id: id, events: make(chan core.Event, 20)}
	return &relayPSNativeAgent{
		readinessRelayAgent: &readinessRelayAgent{session: base},
		native: &relayPSNativeSession{
			readinessRelaySession: base,
			prompts:               make(chan relayPSNativePrompt, 10), inputs: make(chan string, 10),
		},
	}
}

func (a *relayPSNativeAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.native, nil
}

func relayPSNativeAwait(t *testing.T, native *relayPSNativeSession) relayPSNativePrompt {
	t.Helper()
	select {
	case prompt := <-native.prompts:
		return prompt
	case <-time.After(3 * time.Second):
		t.Fatal("native agent did not receive a turn")
		return relayPSNativePrompt{}
	}
}

func relayPSNativeAction(t *testing.T, card map[string]any, operation string) string {
	t.Helper()
	value := nativeFormFind(card, func(item map[string]any) bool {
		action, _ := item["action"].(string)
		return strings.HasPrefix(action, "cmd:/queue "+operation+" ")
	})
	require.NotNil(t, value, "missing queue %s action", operation)
	return strings.TrimPrefix(value["action"].(string), "cmd:")
}

func TestRelayWakeNativeQueueToPS(t *testing.T) {
	for _, original := range []string{"original-user-message", ""} {
		name := "original-message"
		if original == "" {
			name = "legacy-without-message-id"
		}
		t.Run(name, func(t *testing.T) {
			parent, child := newRelayPSNativeAgent("original-parent-thread"), newRelayPSNativeAgent("child-thread")
			f := newNativeFormWorkers(t, map[string]core.Agent{"a": parent, "b": child}, "b")
			session := f.engine.GetSessions().GetOrCreateActive(f.key)
			f.engine.ReceiveMessage(f.p, &core.Message{
				Platform: "feishu", SessionKey: f.key, UserID: "admin-a", MessageID: original, Content: "Original assignment",
				ReplyCtx: replyContext{messageID: original, sessionKey: f.key, chatID: "chat-a", privateChat: true},
			})
			require.Contains(t, relayPSNativeAwait(t, parent.native).text, "Original assignment")
			_, err := f.relay.Send(context.Background(), core.RelayRequest{
				From: "a", To: "b", SessionKey: f.key, Message: "Delegated child assignment", Async: true,
			})
			require.NoError(t, err)
			require.Contains(t, relayPSNativeAwait(t, child.native).text, "Delegated child assignment")
			parent.native.events <- core.Event{Type: core.EventResult, Content: "Waiting for child", Done: true}
			require.Eventually(t, func() bool { return !session.Busy() }, 3*time.Second, time.Millisecond)
			child.native.events <- core.Event{Type: core.EventResult, Content: "Child completed", Done: true}
			wake := relayPSNativeAwait(t, parent.native)
			require.Contains(t, wake.text, "Child completed")
			require.True(t, session.Busy())

			done := make(chan cardFormResult, 1)
			f.engine.ReceiveMessage(f.p, &core.Message{
				Platform: "feishu", SessionKey: f.key, UserID: "admin-a", MessageID: "supplement", Content: "Also check mobile layout",
				ReplyCtx: replyContext{messageID: "supplement", sessionKey: f.key, chatID: "chat-a", privateChat: true, formResult: done},
			})
			var queued map[string]any
			select {
			case receipt := <-done:
				require.NotNil(t, receipt.card, receipt.message)
				queued = nativeFormJSON(t, renderCardMap(receipt.card, f.key))
			case <-time.After(3 * time.Second):
				t.Fatal("no queued-message receipt")
			}
			callbacks := make(chan *core.Message, 4)
			f.p.handler = func(platform core.Platform, message *core.Message) {
				callbacks <- message
				f.engine.ReceiveMessage(platform, message)
			}
			preview := f.click(t, queued, relayPSNativeAction(t, queued, "ps"), nil)
			require.NotNil(t, preview.Card, "busy parent incorrectly rejected: %+v", preview.Toast)
			card := nativeFormJSON(t, preview.Card.Data)
			confirm := relayPSNativeAction(t, card, "send")
			response := f.click(t, card, confirm, nil)
			require.NotNil(t, response.Card, "%+v", response.Toast)
			select {
			case input := <-parent.native.inputs:
				require.Equal(t, "Also check mobile layout", input)
			case <-time.After(3 * time.Second):
				t.Fatal("PS confirmation did not reach the original parent")
			}
			require.Equal(t, original, wake.messageID, "automatic wake must not invent or lose a user message ID")
			for range 2 {
				message := <-callbacks
				require.Equal(t, f.key, message.SessionKey)
				require.Equal(t, "admin-a", message.UserID)
				require.NotNil(t, message.Form, "queue buttons must reach native form dispatch")
			}
			value := nativeFormFind(card, func(item map[string]any) bool { return item["action"] == "cmd:"+confirm })
			event := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
				Operator: &callback.Operator{OpenID: "another-user"},
				Action:   &callback.CallBackAction{Value: value},
				Context:  &callback.Context{OpenChatID: "chat-a", OpenMessageID: "exact-form-card"},
			}}
			blocked, err := f.p.onCardAction(event)
			require.NoError(t, err)
			require.Nil(t, blocked, "another actor must not operate the parent's queue")
			event.Event.Operator.OpenID = "admin-a"
			event.Event.Context.OpenChatID = "chat-b"
			blocked, err = f.p.onCardAction(event)
			require.NoError(t, err)
			require.Nil(t, blocked, "the original card must not reach another chat")
			require.Empty(t, callbacks)
			duplicate := f.click(t, card, confirm, nil)
			require.Nil(t, duplicate.Card)
			require.NotNil(t, duplicate.Toast)
			require.Equal(t, "error", duplicate.Toast.Type)
			require.Empty(t, parent.native.inputs)
			require.Equal(t, int32(2), parent.native.turns.Load(), "PS is a supplement, not another agent turn")
			require.Equal(t, session.ID, f.engine.GetSessions().ActiveSessionID(f.key))
			require.Equal(t, "original-parent-thread", session.GetAgentSessionID())
			parent.native.events <- core.Event{Type: core.EventResult, Content: "Parent completed", Done: true}
			require.Eventually(t, func() bool { return !session.Busy() }, 3*time.Second, time.Millisecond)
		})
	}
}
