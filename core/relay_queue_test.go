package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func followupOwner(f *liveFixture) relaypeer.Owner {
	return relaypeer.Owner{Project: "a", Session: f.request().SessionKey, Platform: "test", User: "admin"}
}
func followupForm(t *testing.T, e *Engine, owner relaypeer.Owner, args ...string) CardForm {
	t.Helper()
	b, err := e.steerForm(owner, args)
	if err != nil {
		t.Fatal(err)
	}
	return providerFormFromCard(t, b)
}
func previewFollowup(t *testing.T, e *Engine, owner relaypeer.Owner, form CardForm, mode, message, ids string) {
	t.Helper()
	c, err := e.previewSteer(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"mode": mode, "message": message, "targets": ids}})
	if err != nil || !strings.Contains(c.RenderText(), message) {
		t.Fatal(c, err)
	}
}
func sendFollowup(t *testing.T, e *Engine, owner relaypeer.Owner, form CardForm) string {
	t.Helper()
	c, err := e.confirmSteer(context.Background(), owner, "steer-confirm", form.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c.RenderText()
}
func queueForTest(t *testing.T, rm *RelayManager) []relayQueueItem {
	t.Helper()
	items, err := rm.queueSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return items
}
func TestRelayQueueUnsupportedFallbackOnlyAfterSuccess(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	form := followupForm(t, f.a, owner, "task-steer", task.ID)
	previewFollowup(t, f.a, owner, form, "live", "first", "")
	if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "Choose queue") || len(queueForTest(t, f.rm)) != 0 {
		t.Fatal(receipt)
	}
	form = followupForm(t, f.a, owner, "task-steer")
	if !form.Fields[0].Multi || form.Fields[1].Multi || form.Fields[1].DefaultValue != "auto" {
		t.Fatal(form)
	}
	for _, ids := range []string{"", "not-a-task", task.ID + "," + task.ID} {
		_, err := f.a.previewSteer(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"mode": "auto", "message": "next", "targets": ids}})
		if err == nil {
			t.Fatal("accepted invalid selection", ids)
		}
	}
	previewFollowup(t, f.a, owner, form, "auto", "next task", task.ID)
	for range 2 {
		if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "Queued") {
			t.Fatal(receipt)
		}
	}
	f.rm.pollFollowups()
	if len(f.as.prompts) != 0 || len(queueForTest(t, f.rm)) != 1 {
		t.Fatal("premature or duplicate follow-up")
	}
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveAwaitResult(t, done)
	liveWait(t, func() bool { return !f.b.relayActivity.isReserved() })
	f.rm.pollFollowups()
	if got := liveAwaitPrompt(t, f.as); !strings.Contains(got, "next task") {
		t.Fatal(got)
	}
	item := queueForTest(t, f.rm)[0]
	child, err := f.rm.tasks.Get(item.Child)
	if err != nil || child.SourceRoute.ParentID != task.ID || child.SourceRoute.ComposeID != item.ID || item.State != "submitted" {
		t.Fatal(item, err)
	}
	f.rm.pollFollowups()
	if len(f.as.prompts) > 0 {
		t.Fatal("task repeated")
	}
	f.as.events <- Event{Type: EventResult, Content: "done again", Done: true}
	liveWait(t, func() bool { f.rm.pollFollowups(); return queueForTest(t, f.rm)[0].State == "finished" })
}

func TestRelayQueuePersistsAndGuardsChanges(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	for _, msg := range []string{"first", "second", "third"} {
		form := followupForm(t, f.a, owner, "task-steer", task.ID)
		previewFollowup(t, f.a, owner, form, "queue", msg, "")
		sendFollowup(t, f.a, owner, form)
	}
	items := queueForTest(t, f.rm)
	if len(items) != 3 {
		t.Fatal(items)
	}
	stranger := owner
	stranger.User = "guest"
	if f.rm.manageFollowup(stranger, items[0].ID, "remove") == nil {
		t.Fatal("removed another owner's item")
	}
	for i, op := range []string{"remove", "pause", "first"} {
		if err := f.rm.manageFollowup(owner, items[i].ID, op); err != nil {
			t.Fatal(err)
		}
	}
	card, err := f.a.relayQueueCard(owner, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, allowed, hidden string
	}{
		{items[1].ID, "resume", "pause"},
		{items[2].ID, "pause", "resume"},
	} {
		for _, op := range []string{tc.allowed, tc.hidden, "first", "remove"} {
			action := "cmd:/relay manage queue-edit " + op + " " + tc.id
			if _, found := findCardAction(card, action); found != (op != tc.hidden) {
				t.Fatalf("unexpected visibility for %q: %v", action, found)
			}
		}
	}
	if err := f.rm.manageFollowup(owner, items[2].ID, "pause"); err != nil {
		t.Fatal(err)
	}
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveAwaitResult(t, done)
	liveWait(t, func() bool { return !f.b.relayActivity.isReserved() })
	if err := f.rm.Close(); err != nil {
		t.Fatal(err)
	}
	rm := NewRelayManager(filepath.Dir(f.rm.livePath))
	defer func() {
		if err := rm.Close(); err != nil {
			t.Error(err)
		}
	}()
	rm.RegisterEngine("a", f.a)
	rm.RegisterEngine("b", f.b)
	got := queueForTest(t, rm)
	if len(got) != 2 || got[0].Message != "third" || got[1].Message != "second" || got[1].State != "paused" {
		t.Fatal(got)
	}
	if err := rm.manageFollowup(owner, got[0].ID, "resume"); err != nil {
		t.Fatal(err)
	}
	f.a.SetAdminFrom("stranger")
	rm.pollFollowups()
	if queueForTest(t, rm)[0].State != "blocked" || len(f.as.prompts) > 0 {
		t.Fatal("revoked authorization ignored")
	}
}

type uncertainSteerWorker struct{ *liveTestSession }

func (*uncertainSteerWorker) SteerUserInput(string) (bool, error) {
	return false, context.DeadlineExceeded
}
func TestRelaySteerUnknownOrChangedIsNeverQueued(t *testing.T) {
	f := newLiveFixture(t)
	f.agent.override = &uncertainSteerWorker{f.as}
	f.setup()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	form := followupForm(t, f.a, owner, "task-steer", task.ID)
	previewFollowup(t, f.a, owner, form, "auto", "do it", "")
	if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "Unconfirmed") {
		t.Fatal(receipt)
	}
	form = followupForm(t, f.a, owner, "task-steer", task.ID)
	previewFollowup(t, f.a, owner, form, "queue", "do it", "")
	other := owner
	other.Session = "test:other:admin"
	if _, err := f.a.confirmSteer(context.Background(), other, "steer-confirm", form.ID); !errors.Is(err, errSteerStale) {
		t.Fatal(err)
	}
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveAwaitResult(t, done)
	if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "changed") || len(queueForTest(t, f.rm)) != 0 {
		t.Fatal(receipt)
	}
}

func TestRelaySteerBatchMultipleWorkersAndConcurrentConfirm(t *testing.T) {
	f, worker, id := startSteerCardTask(t)
	owner := followupOwner(f)
	p := &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	session := &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 4)}
	other := NewEngine("other", &liveTestAgent{session: session}, []Platform{p}, "", LangEnglish)
	defer other.cancel()
	other.SetAdminFrom("admin")
	other.SetRelayManager(f.rm)
	other.platformReady[p] = true
	f.rm.RegisterEngine("other", other)
	f.command(other, p, "other-chat", "/bind here")
	f.command(f.a, f.pa, "a-chat", "/bind other")
	req := f.request()
	req.To = "other"
	req.Async = true
	req.composeID = "other"
	resp, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, session)
	form := followupForm(t, f.a, owner, "task-steer")
	if len(form.Fields[0].Options) != 2 {
		t.Fatal(form)
	}
	previewFollowup(t, f.a, owner, form, "auto", "both", id+","+resp.TaskID)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.a.confirmSteer(context.Background(), owner, "steer-confirm", form.ID); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	receipt := sendFollowup(t, f.a, owner, form)
	if !strings.Contains(receipt, "sent") || !strings.Contains(receipt, "Queued") || len(worker.inputs) != 1 || len(queueForTest(t, f.rm)) != 1 {
		t.Fatal(receipt)
	}
	item := queueForTest(t, f.rm)[0]
	if err := f.rm.manageFollowup(owner, item.ID, "remove"); err != nil {
		t.Fatal(err)
	}
	session.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveWait(t, func() bool { return !other.relayActivity.isReserved() })
}
