package core

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionQueueCreationLayouts(t *testing.T) {
	e := newTestEngine()
	for _, test := range []struct {
		items  []queueItem
		filter string
	}{{nil, ""}, {[]queueItem{testQueueItem(1)}, ""}, {[]queueItem{testQueueItem(1)}, "absent"}} {
		card := e.queueCard(test.items, "", test.filter, "")
		found := 0
		for _, element := range card.Elements {
			if row, ok := element.(CardActions); ok {
				for _, button := range row.Buttons {
					if button.Value == "cmd:/queue add" {
						found++
						require.Equal(t, e.i18n.T(qAdd), button.Text)
					}
				}
			}
		}
		require.Equal(t, 1, found, "empty, populated and filtered cards must offer creation")
	}
}

func queueCreationValues() map[string]string {
	return map[string]string{"prompt": "continue the existing task", "count": "5", "interval": "3s", "failure": "continue", "delay": "idle", "state": "paused"}
}

func openQueueCreation(t *testing.T, e *Engine, p Platform) (*Message, queueCreationDraft) {
	t.Helper()
	msg := &Message{SessionKey: "test:user", Platform: "test", UserID: "user", MessageID: "queue-card"}
	card, reason := e.queueCreationAction(p, msg, []string{"add"})
	require.Empty(t, reason)
	form := providerFormFromCard(t, card)
	args := strings.Fields(strings.TrimPrefix(form.Submit.Value, "cmd:/queue "))
	msg.Form = &CardFormSubmission{ID: form.ID, Values: queueCreationValues()}
	d := e.queue.drafts[args[1]]
	require.Empty(t, e.queue.items, "opening a form must not create runnable work")
	return msg, d
}

func TestCUJ_SessionQueueCreateBeforeDispatch(t *testing.T) {
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}, cards: make(chan *Card, 10)}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	msg := &Message{SessionKey: "test:user", Platform: "test", UserID: "user", MessageID: "queue-card", Content: "/queue"}
	e.ReceiveMessage(p, msg)
	require.Contains(t, (<-p.cards).RenderText(), e.i18n.T(qAdd))
	msg = &Message{SessionKey: msg.SessionKey, Platform: "test", UserID: "user", MessageID: "queue-card", Content: "/queue add", Form: &CardFormSubmission{}}
	e.ReceiveMessage(p, msg)
	form := providerFormFromCard(t, <-p.cards)
	require.Empty(t, e.queue.items)
	conversation := e.sessions.ActiveSessionID(msg.SessionKey)
	other := testQueueItem(2)
	other.Conversation, other.Paused = conversation, true
	_, reason := e.queue.add(other, 100)
	require.Empty(t, reason)
	msg.Content = strings.TrimPrefix(form.Submit.Value, "cmd:")
	msg.Form = &CardFormSubmission{ID: form.ID, Values: queueCreationValues()}
	e.ReceiveMessage(p, msg)
	card := <-p.cards
	require.Contains(t, card.RenderText(), e.i18n.T(qCreated))
	require.Contains(t, card.RenderText(), "0/5")
	require.Len(t, e.queue.items, 2)
	require.Equal(t, conversation, e.sessions.ActiveSessionID(msg.SessionKey))
	require.Equal(t, other, e.queue.items[0], "a queue change while editing must not be overwritten")
	v := e.queue.items[1]
	require.Equal(t, 5, v.Total)
	require.Equal(t, 3*time.Second, v.Interval)
	require.True(t, v.Continue)
	require.True(t, v.Paused)
	require.Equal(t, "queue-card", v.ReplyMessage)
	require.NotEqual(t, v.ReplyMessage, v.Message)
	e.ReceiveMessage(p, msg)
	require.Contains(t, (<-p.cards).RenderText(), e.i18n.T(qAlreadyAdded))
	require.Len(t, e.queue.items, 2)
	require.Empty(t, e.sessions.FindByID(conversation).GetHistory(20), "form fields must not reach an agent")
}

func TestSessionQueueCreationAtomicAndRestart(t *testing.T) {
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}}
	dir := t.TempDir()
	e := newTestEngine()
	e.SetDataDir(dir)
	require.NoError(t, e.loadSessionQueue())
	msg, draft := openQueueCreation(t, e, p)
	reload := func() *Engine {
		next := newTestEngine()
		next.sessions = e.sessions
		next.SetDataDir(dir)
		require.NoError(t, next.loadSessionQueue())
		return next
	}
	e = reload()
	msg.Form.Values["count"], msg.Form.Values["state"], msg.Form.Values["interval"] = "1", "ready", "0"
	args := strings.Fields("create " + draft.Item.ref())
	var wg sync.WaitGroup
	for n := 0; n < 12; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, reason := e.queueCreationAction(p, msg, args)
			if reason != "" {
				t.Errorf("submit: %s", reason)
			}
		}()
	}
	wg.Wait()
	view := e.queue.view(draft.Item.queueScope)
	require.Len(t, view, 1)
	claimed, err := e.queue.claim(view[0], "run")
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, e.queue.finish(view[0].ID, queueSucceeded))
	e = reload()
	card, reason := e.queueCreationAction(p, msg, args)
	require.Empty(t, reason)
	require.Contains(t, card.RenderText(), e.i18n.T(qAlreadyAdded))
	require.Empty(t, e.queue.items, "a completed task must not be recreated by an old form")
}

func TestSessionQueueCreationScopeValidationAndFailure(t *testing.T) {
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}}
	for _, test := range []string{"actor", "conversation", "workspace", "text", "count", "schedule", "banned", "capacity", "write", "cancel"} {
		t.Run(test, func(t *testing.T) {
			e := newTestEngine()
			msg, d := openQueueCreation(t, e, p)
			args := strings.Fields("create " + d.Item.ref())
			switch test {
			case "actor":
				msg.UserID = "other"
			case "conversation":
				e.sessions.NewSession(msg.SessionKey, "changed")
			case "workspace":
				e.agent = &stubWorkDirAgent{workDir: t.TempDir()}
			case "text":
				msg.Form.Values["prompt"] = strings.Repeat("x", 1001)
			case "count":
				msg.Form.Values["count"] = "1000"
			case "schedule":
				msg.Form.Values["at"] = "2000-01-01 00:00"
			case "banned":
				e.SetBannedWords([]string{"continue"})
			case "capacity":
				e.maxQueuedMessages = 0
			case "write":
				file := filepath.Join(t.TempDir(), "file")
				require.NoError(t, os.WriteFile(file, []byte("block"), 0600))
				e.queue.path = filepath.Join(file, "queue.json")
			case "cancel":
				args[0] = "cancel-create"
			}
			_, reason := e.queueCreationAction(p, msg, args)
			if test == "cancel" {
				require.Empty(t, reason)
				require.Empty(t, e.queue.drafts)
			} else {
				require.NotEmpty(t, reason)
				require.False(t, e.queue.drafts[d.Item.ID].Admitted)
			}
			require.Empty(t, e.queue.items)
		})
	}
}

func TestSessionQueueCreationLegacyArrayAndDraftBudget(t *testing.T) {
	e := newTestEngine()
	dir := t.TempDir()
	e.SetDataDir(dir)
	require.NoError(t, e.loadSessionQueue())
	require.NoError(t, os.MkdirAll(filepath.Dir(e.queue.path), 0700))
	require.NoError(t, os.WriteFile(e.queue.path, []byte("[]"), 0600))
	require.NoError(t, e.loadSessionQueue())
	e.queue.drafts = make(map[string]queueCreationDraft)
	for n := 0; n < 256; n++ {
		v := testQueueItem(n + 1)
		e.queue.drafts[v.ID] = queueCreationDraft{Item: v, Expires: time.Now().Add(time.Minute)}
	}
	require.Equal(t, qDraftLimit, e.queue.newCreation(testQueueItem(257)))
	d := e.queue.drafts["1"]
	d.Expires = time.Now().Add(-time.Minute)
	e.queue.drafts["1"] = d
	require.Empty(t, e.queue.newCreation(testQueueItem(257)))
	require.Len(t, e.queue.drafts, 256)
}
