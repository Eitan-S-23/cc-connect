package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/stretchr/testify/require"
)

type relayPSPlatform struct {
	*liveTestPlatform
	cards chan *Card
}

func (*relayPSPlatform) SupportsCardForms() bool { return true }
func (*relayPSPlatform) QueueReplyContext(key, _, _ string) (any, error) {
	return liveTestContext{key: key, private: true}, nil
}
func (p *relayPSPlatform) ReplyCard(ctx context.Context, reply any, card *Card) error {
	return p.SendCard(ctx, reply, card)
}
func (p *relayPSPlatform) SendCard(ctx context.Context, reply any, card *Card) error {
	if err := p.Send(ctx, reply, card.RenderText()); err != nil {
		return err
	}
	p.cards <- card
	return nil
}

func relayPSAction(card *Card, action string) (CardButton, bool) {
	for _, element := range card.Elements {
		if row, ok := element.(CardActions); ok {
			for _, button := range row.Buttons {
				if strings.HasPrefix(button.Value, "cmd:/queue "+action+" ") {
					return button, true
				}
			}
		}
	}
	return CardButton{}, false
}

func relayPSCard(t *testing.T, p *relayPSPlatform, action string) *Card {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case card := <-p.cards:
			if _, ok := relayPSAction(card, action); ok {
				return card
			}
		case <-deadline.C:
			t.Fatalf("no queue %s card; user saw: %v", action, p.getSent())
			return nil
		}
	}
}

func relayPSMessage(e *Engine, p *relayPSPlatform, key, id, text string, form *CardFormSubmission) {
	e.ReceiveMessage(p, &Message{
		Platform: p.Name(), SessionKey: key, UserID: "admin", MessageID: id,
		Content: strings.TrimPrefix(text, "cmd:"), Form: form,
		ReplyCtx: liveTestContext{key: key, private: true},
	})
}

func startRelayPSParent(t *testing.T, messageID string) (*liveFixture, *relayPSPlatform, *steerCardWorker, *Session, string) {
	t.Helper()
	f := newLiveFixture(t)
	source := &liveTestSession{events: make(chan Event, 20), prompts: make(chan string, 10)}
	parent := &steerCardWorker{liveTestSession: source, inputs: make(chan string, 10)}
	f.a.agent = &liveTestAgent{session: source, override: parent}
	p := &relayPSPlatform{liveTestPlatform: f.pa, cards: make(chan *Card, 40)}
	f.a.platforms = []Platform{p}
	f.a.platformReady[p] = true
	f.setup()
	key := f.request().SessionKey
	session := f.a.sessions.GetOrCreateActive(key)
	t.Cleanup(func() { f.a.cancel(); liveWait(t, func() bool { return !session.Busy() }) })
	relayPSMessage(f.a, p, key, messageID, "Work with the child on the original assignment", nil)
	require.Contains(t, liveAwaitPrompt(t, source), "original assignment")
	req := f.request()
	req.Async = true
	response, err := f.rm.Send(context.Background(), req)
	require.NoError(t, err)
	require.Contains(t, liveAwaitPrompt(t, f.as), req.Message)
	return f, p, parent, session, response.TaskID
}

func finishRelayPSChild(t *testing.T, f *liveFixture, parent *steerCardWorker, session *Session) {
	t.Helper()
	parent.events <- Event{Type: EventResult, Content: "Waiting for the delegated child", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
	f.as.events <- Event{Type: EventResult, Content: "Child completed the original assignment", Done: true}
	require.Contains(t, liveAwaitPrompt(t, parent.liveTestSession), "Child completed the original assignment")
	require.True(t, session.Busy(), "the original parent must be running after the automatic wake")
}

func TestRelayWakePreservesOriginalMessageID(t *testing.T) {
	const original = "original-user-message"
	f, _, parent, session, id := startRelayPSParent(t, original)
	task, err := f.rm.tasks.Get(id)
	require.NoError(t, err)
	data, err := json.Marshal(task.SourceRoute)
	require.NoError(t, err)
	var route map[string]any
	require.NoError(t, json.Unmarshal(data, &route))
	require.Equal(t, original, route["message_id"], "persist the dispatching user's real message ID")
	finishRelayPSChild(t, f, parent, session)
	key := f.a.interactiveKeyForSessionKey(f.request().SessionKey)
	f.a.interactiveMu.Lock()
	state := f.a.interactiveStates[key]
	f.a.interactiveMu.Unlock()
	state.mu.Lock()
	actual := state.currentMessageID
	state.mu.Unlock()
	require.Equal(t, original, actual, "automatic wake must restore the original ID")
	parent.events <- Event{Type: EventResult, Content: "Parent finished", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
}

func TestSessionQueueSteerLegacyWakeWithoutMessageID(t *testing.T) {
	e := newTestEngine()
	defer e.cancel()
	v := testQueueItem(1)
	session := e.sessions.GetOrCreateActive(v.Session)
	v.Conversation = session.ID
	gen, ok := session.TryLock()
	require.True(t, ok)
	defer session.Unlock(gen)
	as := &queueSteerSession{cujAgentSession: newCUJAgentSession()}
	e.interactiveStates[v.Key] = &interactiveState{agentSession: as, currentUserID: v.Actor, busySession: session}
	e.queue.items = []queueItem{v}
	card, reason := e.queueSteer(v, []string{"ps"})
	require.Empty(t, reason, "a live legacy wake is not an idle conversation")
	require.NotNil(t, card)
	args := strings.Fields(card.Elements[1].(CardActions).Buttons[0].Value)[1:]
	_, reason = e.queueSteer(v, args)
	require.Empty(t, reason)
	require.Equal(t, 1, as.calls)
	require.Equal(t, v.Prompt, as.prompt)
	require.Empty(t, e.queue.items)
}

func TestSessionQueueSteerLegacyWakeRejectsUnsafeTurns(t *testing.T) {
	for _, name := range []string{"idle", "switch", "missing-state", "missing-runtime", "other-runtime", "other-actor", "empty-actor", "stopped", "compacting", "permission", "question", "delegated-turn", "attention-stop", "dead-agent", "disabled"} {
		t.Run(name, func(t *testing.T) {
			e := newTestEngine()
			t.Cleanup(e.cancel)
			v := testQueueItem(1)
			session := e.sessions.GetOrCreateActive(v.Session)
			v.Conversation = session.ID
			gen, ok := session.TryLock()
			require.True(t, ok)
			defer session.Unlock(gen)
			as := &queueSteerSession{cujAgentSession: newCUJAgentSession()}
			state := &interactiveState{agentSession: as, currentUserID: v.Actor, busySession: session}
			e.interactiveStates[v.Key] = state
			e.queue.items = []queueItem{v}
			want := MsgPsNoSession
			switch name {
			case "idle":
				session.Unlock(gen)
			case "switch":
				e.sessions.NewSession(v.Session, "new conversation")
			case "missing-state":
				delete(e.interactiveStates, v.Key)
			case "missing-runtime":
				state.busySession = nil
			case "other-runtime":
				state.busySession = &Session{ID: session.ID}
			case "other-actor":
				state.currentUserID = "someone-else"
			case "empty-actor":
				v.Actor, state.currentUserID = "", ""
			case "stopped":
				state.stopped = true
			case "compacting":
				state.compacting = true
			case "permission":
				state.pending = &pendingPermission{}
			case "question":
				state.pendingUserInput = &pendingUserInput{}
			case "delegated-turn":
				state.activeRelayTurn = &relayTurn{}
			case "attention-stop":
				state.attentionStopRequested = true
			case "dead-agent":
				require.NoError(t, as.Close())
			case "disabled":
				e.SetDisabledCommands([]string{"ps"})
				want = qUnavailable
			}
			card, reason := e.queueSteer(v, []string{"ps"})
			require.Equal(t, want, reason)
			require.Nil(t, card)
			require.Zero(t, as.calls)
			require.Len(t, e.queue.items, 1, "a rejected preview must not consume queued input")
		})
	}
}

func TestSessionQueueSteerLegacyWakeConfirmationPinsTurn(t *testing.T) {
	e := newTestEngine()
	defer e.cancel()
	v := testQueueItem(1)
	session := e.sessions.GetOrCreateActive(v.Session)
	v.Conversation = session.ID
	gen, ok := session.TryLock()
	require.True(t, ok)
	defer func() { session.Unlock(gen) }()
	as := &queueSteerSession{cujAgentSession: newCUJAgentSession()}
	state := &interactiveState{agentSession: as, currentUserID: v.Actor, busySession: session}
	e.interactiveStates[v.Key] = state
	e.queue.items = []queueItem{v}
	preview, reason := e.queueSteer(v, []string{"ps"})
	require.Empty(t, reason)
	args := strings.Fields(preview.Elements[1].(CardActions).Buttons[0].Value)[1:]
	session.Unlock(gen)
	gen, ok = session.TryLock()
	require.True(t, ok)
	_, reason = e.queueSteer(v, args)
	require.Equal(t, qStale, reason, "an ID-less wake still has an exact execution generation")
	preview, reason = e.queueSteer(v, []string{"ps"})
	require.Empty(t, reason)
	args = strings.Fields(preview.Elements[1].(CardActions).Buttons[0].Value)[1:]
	state.currentUserID = "different-user"
	_, reason = e.queueSteer(v, args)
	require.Equal(t, MsgPsNoSession, reason)
	state.currentUserID = v.Actor
	state.currentMessageID = "different-turn-anchor"
	_, reason = e.queueSteer(v, args)
	require.Equal(t, qStale, reason)
	require.Zero(t, as.calls)
	require.Len(t, e.queue.items, 1)
}

func TestRelaySourcePinsMessageIDOnlyForCurrentActorAndSession(t *testing.T) {
	for _, name := range []string{"current", "other-actor", "other-session"} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFixture(t)
			f.setup()
			req := f.request()
			session := f.a.sessions.GetOrCreateActive(req.SessionKey)
			gen, ok := session.TryLock()
			require.True(t, ok)
			defer session.Unlock(gen)
			state := &interactiveState{busySession: session, currentUserID: "admin", currentMessageID: "original-user-message"}
			f.a.interactiveStates[req.SessionKey] = state
			if name == "other-actor" {
				state.currentUserID = "different-admin"
			} else if name == "other-session" {
				state.busySession = &Session{ID: session.ID}
			}
			route := relaytask.Route{Platform: "test", Session: req.SessionKey, User: "admin"}
			f.rm.pinRelaySource(&route, req)
			if name == "current" {
				require.Equal(t, "original-user-message", route.MessageID)
			} else {
				require.Empty(t, route.MessageID, "never take another actor's or runtime's anchor")
			}
		})
	}
}

func TestRelayReviewWakePreservesOriginalMessageID(t *testing.T) {
	f, agent, session, _ := startConversationReview(t, false)
	t.Cleanup(func() { f.a.cancel(); liveWait(t, func() bool { return !session.Busy() }) })
	key := f.request().SessionKey
	const original = "supervisor-user-message"
	f.a.ReceiveMessage(f.pa, &Message{Platform: "test", SessionKey: key, UserID: "admin", MessageID: original, Content: "Original parent assignment", ReplyCtx: liveTestContext{key: key, private: true}})
	require.Contains(t, liveAwaitPrompt(t, agent.session), "Original parent assignment")
	req := f.request()
	req.Async = true
	response, err := f.rm.Send(t.Context(), req)
	require.NoError(t, err)
	liveAwaitPrompt(t, f.as)
	agent.session.events <- Event{Type: EventResult, Content: "Waiting for child", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
	f.as.events <- reviewTool("go version")
	require.Contains(t, liveAwaitPrompt(t, agent.session), "go version")
	f.a.interactiveMu.Lock()
	state := f.a.interactiveStates[key]
	f.a.interactiveMu.Unlock()
	state.mu.Lock()
	actual := state.currentMessageID
	state.mu.Unlock()
	require.Equal(t, original, actual, "early supervisor-review wake must keep the same anchor")
	task, err := f.rm.tasks.Get(response.TaskID)
	require.NoError(t, err)
	require.NoError(t, f.rm.modelReview("a", key, task.ID, task.ReviewID, `{"Decision":"allow"}`))
	awaitDecision(t, f.as, "allow")
	agent.session.events <- Event{Type: EventResult, Content: "Review completed", Done: true}
	f.as.events <- Event{Type: EventResult, Content: "Child completed", Done: true}
}

func TestRelayWakeDirectPSStillWorks(t *testing.T) {
	f, p, parent, session, _ := startRelayPSParent(t, "")
	finishRelayPSChild(t, f, parent, session)
	relayPSMessage(f.a, p, f.request().SessionKey, "ps-message", "/ps Also verify the result", nil)
	select {
	case input := <-parent.inputs:
		require.Equal(t, "Also verify the result", input)
	case <-time.After(3 * time.Second):
		t.Fatal("direct /ps did not reach the ID-less automatic wake")
	}
	parent.events <- Event{Type: EventResult, Content: "Parent completed", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
}

func TestRelayWakeQueuePSRejectsStoppedOrNewParent(t *testing.T) {
	for _, command := range []string{"/stop", "/new"} {
		t.Run(command, func(t *testing.T) {
			f, p, parent, session, _ := startRelayPSParent(t, "original-user-message")
			key := f.request().SessionKey
			finishRelayPSChild(t, f, parent, session)
			relayPSMessage(f.a, p, key, "supplement", "Do not send after stopping or switching", nil)
			queued := relayPSCard(t, p, "ps")
			button, ok := relayPSAction(queued, "ps")
			require.True(t, ok)
			relayPSMessage(f.a, p, key, "queue-card", button.Value, &CardFormSubmission{})
			preview := relayPSCard(t, p, "send")
			confirm, ok := relayPSAction(preview, "send")
			require.True(t, ok)
			relayPSMessage(f.a, p, key, "stop-or-new", command, nil)
			liveWait(t, func() bool { return !session.Busy() })
			relayPSMessage(f.a, p, key, "queue-card", confirm.Value, &CardFormSubmission{})
			// Stop rotates the queue revision; new changes the conversation scope.
			liveWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), f.a.i18n.T(qStale)) })
			require.Empty(t, parent.inputs, "an old confirmation must never steer a stopped or new conversation")
		})
	}
}

func runRelayPSWakeJourney(t *testing.T) {
	t.Helper()
	runRelayPSWakeWithAnchor(t, false)
}

func runRelayPSWakeWithAnchor(t *testing.T, legacy bool) {
	t.Helper()
	f, p, parent, session, id := startRelayPSParent(t, "original-user-message")
	if legacy {
		require.NoError(t, f.rm.tasks.Update(id, func(task *relaytask.Task) error {
			task.SourceRoute.MessageID = ""
			return nil
		}))
	}
	key, thread := f.request().SessionKey, session.GetAgentSessionID()
	finishRelayPSChild(t, f, parent, session)
	relayPSMessage(f.a, p, key, "queued-supplement", "Also check the mobile layout", nil)
	queued := relayPSCard(t, p, "ps")
	button, ok := relayPSAction(queued, "ps")
	require.True(t, ok)
	relayPSMessage(f.a, p, key, "queue-card", button.Value, &CardFormSubmission{})
	preview := relayPSCard(t, p, "send")
	require.Contains(t, preview.RenderText(), f.a.i18n.T(qSteerWarn))
	confirm, ok := relayPSAction(preview, "send")
	require.True(t, ok)
	relayPSMessage(f.a, p, key, "queue-card", confirm.Value, &CardFormSubmission{})
	select {
	case input := <-parent.inputs:
		require.Equal(t, "Also check the mobile layout", input)
	case <-time.After(3 * time.Second):
		t.Fatal("queue confirmation did not reach the original native parent")
	}
	liveWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), f.a.i18n.T(MsgPsSent)) })
	// Reusing the same confirmation must not deliver another supplement.
	relayPSMessage(f.a, p, key, "queue-card", confirm.Value, &CardFormSubmission{})
	liveWait(t, func() bool { return strings.Contains(strings.Join(p.getSent(), "\n"), f.a.i18n.T(qStale)) })
	require.Empty(t, parent.inputs)
	require.Equal(t, session.ID, f.a.sessions.ActiveSessionID(key))
	require.Equal(t, thread, session.GetAgentSessionID())
	parent.events <- Event{Type: EventResult, Content: "Parent finished with the PS supplement", Done: true}
	liveWait(t, func() bool { return !session.Busy() })
	require.Contains(t, strings.Join(p.getSent(), "\n"), "Parent finished with the PS supplement")
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, destination := range p.keys {
		require.Equal(t, key, destination, "keep every parent reply in its original chat")
	}
}

func TestRelayWakeQueueToPSOriginalChat(t *testing.T) {
	runRelayPSWakeJourney(t)
}

func TestRelayWakeLegacyTaskQueueToPSOriginalChat(t *testing.T) {
	runRelayPSWakeWithAnchor(t, true)
}
