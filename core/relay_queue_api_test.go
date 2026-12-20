package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func queueAPIRequest(rm *RelayManager, from, key, op, id, request, text string) (int, string) {
	data, _ := json.Marshal(map[string]string{"from": from, "session_key": key, "operation": "queue-" + op, "task_id": id, "reference": request, "text": text})
	w := httptest.NewRecorder()
	server := &APIServer{relay: rm}
	server.handleRelayTask(w, httptest.NewRequest("POST", "/relay/task", bytes.NewReader(data)))
	return w.Code, w.Body.String()
}

func TestRelayQueueAPIThroughWorkerAndCard(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.b.EnableManagedSkills(NewManagedSkills("new"))
	req := f.request()
	req.Async = true
	session := f.a.sessions.GetOrCreateActive(req.SessionKey)
	session.SetAgentSessionID("original", "stub")
	gen, ok := session.TryLock()
	if !ok {
		t.Fatal("source busy")
	}
	defer session.Unlock(gen)
	res, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := liveAwaitPrompt(t, f.as); !strings.Contains(got, "Relay worker") || !strings.Contains(got, "Ceiling: full") || !strings.Contains(got, req.Message) {
		t.Fatal(got)
	}
	liveWait(t, func() bool { task, err := f.rm.tasks.Get(res.TaskID); return err == nil && task.State == "running" })
	call := func(op, id, reference, text string, want int) string {
		t.Helper()
		code, body := queueAPIRequest(f.rm, "a", req.SessionKey, op, id, reference, text)
		if code != want {
			t.Fatalf("%s %d: %s", op, code, body)
		}
		return body
	}
	id := res.TaskID
	call("add", id, "", "secret-text", 400)
	call("add", id, "bad id", "secret-text", 400)
	call("add", id, "valid", strings.Repeat("a", 1001), 400)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, body := queueAPIRequest(f.rm, "a", req.SessionKey, "add", id, "one", "secret-text")
			if code != 200 {
				t.Error(code, body)
			}
		}()
	}
	wg.Wait()
	call("add", id, "one", "changed", 400)
	call("add", id, "two", "work two", 200)
	q := queueForTest(t, f.rm)
	if len(q) != 2 {
		t.Fatal(q)
	}
	list := call("list", "", "", "", 200)
	if !strings.Contains(list, q[0].ID) || strings.Contains(list, "secret-text") || strings.Contains(list, req.SessionKey) {
		t.Fatal(list)
	}
	for _, route := range [][2]string{{"b", req.SessionKey}, {"a", "test:other:admin"}} {
		if code, _ := queueAPIRequest(f.rm, route[0], route[1], "remove", q[0].ID, "", ""); code == 200 {
			t.Fatal("foreign edit")
		}
	}
	call("pause", q[0].ID, "", "", 200)
	card, err := f.a.relayQueueCard(followupOwner(f), 0)
	if err != nil || !strings.Contains(card.RenderText(), "secret-text") {
		t.Fatal(card, err)
	}
	call("resume", q[0].ID, "", "", 200)
	call("first", q[1].ID, "", "", 200)
	if queueForTest(t, f.rm)[0].ID != q[1].ID {
		t.Fatal("ordering")
	}
	call("remove", q[0].ID, "", "", 200)
	call("add", id, "one", "secret-text", 400)
	session.SetAgentSessionID("other", "stub")
	call("pause", q[1].ID, "", "", 400)
	session.SetAgentSessionID("original", "stub")
	f.as.events <- Event{Type: EventResult, Content: "complete", Done: true}
	liveWait(t, func() bool { return !f.b.relayActivity.isReserved() })
	f.rm.pollFollowups()
	if got := liveAwaitPrompt(t, f.as); !strings.Contains(got, "work two") {
		t.Fatal(got)
	}
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveWait(t, func() bool {
		f.rm.pollFollowups()
		q := queueForTest(t, f.rm)
		return len(q) == 1 && q[0].State == "finished"
	})
	if !strings.Contains(call("list", "", "", "", 200), "child_id") {
		t.Fatal("missing receipt")
	}
}

func TestRelayQueueAPIRejectsChangedSource(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	req := f.request()
	req.Async = true
	f.a.sessions.GetOrCreateActive(req.SessionKey)
	res, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	defer func() {
		f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
		liveWait(t, func() bool { return !f.b.relayActivity.isReserved() })
	}()
	f.a.sessions.NewSession(req.SessionKey, "changed")
	if code, _ := queueAPIRequest(f.rm, "a", req.SessionKey, "add", res.TaskID, "one", "must not run"); code == 200 || len(queueForTest(t, f.rm)) != 0 {
		t.Fatal("edited stale conversation")
	}
}

func TestRelayQueueAPIRemoteRevocation(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	id := chainSend(t, left, right)
	defer func() { right.as.events <- Event{Type: EventResult, Content: "done", Done: true} }()
	if code, body := queueAPIRequest(left.rm, "b", chainKey, "add", id, "one", "must not escape"); code != 200 {
		t.Fatal(body)
	}
	items := queueForTest(t, left.rm)
	if len(items) != 1 {
		t.Fatal(items)
	}
	q := items[0]
	if code, body := queueAPIRequest(left.rm, "b", chainKey, "pause", q.ID, "", ""); code != 200 {
		t.Fatal(body)
	}
	binding := left.rm.selectionBindings(q.Owner)[0]
	toggle := relayBindingToggle{Before: binding, Operation: "submit", Denied: true}
	if err := left.rm.applyBindingToggles(&relayBindingBatch{ID: "revoke", Owner: q.Owner, Toggles: []relayBindingToggle{toggle}}); err != nil {
		t.Fatal(err)
	}
	if code, _ := queueAPIRequest(left.rm, "b", chainKey, "resume", q.ID, "", ""); code == 200 {
		t.Fatal("resumed after revocation")
	}
	if code, _ := queueAPIRequest(left.rm, "b", chainKey, "add", id, "new", "blocked"); code == 200 {
		t.Fatal("accepted after revocation")
	}
	if code, body := queueAPIRequest(left.rm, "b", chainKey, "list", "", "", ""); code != 200 || strings.Contains(body, q.ID) {
		t.Fatal("disclosed revoked task", body)
	}
}

func TestRelayQueueAPIWakesSupervisorAfterChild(t *testing.T) {
	f, src, s := relaySourceFixture(t)
	f.a.EnableManagedSkills(NewManagedSkills("test"))
	req := f.request()
	req.Async = true
	res, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	liveWait(t, func() bool { task, err := f.rm.tasks.Get(res.TaskID); return err == nil && task.State == "running" })
	if code, body := queueAPIRequest(f.rm, "a", req.SessionKey, "add", res.TaskID, "one", "after parent"); code != 200 {
		t.Fatal(body)
	}
	f.as.events <- Event{Type: EventResult, Content: "parent complete", Done: true}
	if got := liveAwaitPrompt(t, f.as); !strings.Contains(got, "after parent") {
		t.Fatal(got)
	}
	first := liveAwaitPrompt(t, src)
	src.events <- Event{Type: EventResult, Content: "noted", Done: true}
	liveWait(t, func() bool { return !s.Busy() })
	if !strings.Contains(first, "parent complete") {
		t.Fatal(first)
	}
	f.as.events <- Event{Type: EventResult, Content: "child complete", Done: true}
	second := liveAwaitPrompt(t, src)
	src.events <- Event{Type: EventResult, Content: "summarized", Done: true}
	liveWait(t, func() bool { return !s.Busy() })
	q := queueForTest(t, f.rm)
	child, err := f.rm.tasks.Get(q[0].Child)
	if err != nil || child.ModelRead || child.Continuation != "accepted" || !strings.Contains(second, "Relay supervisor") || !strings.Contains(second, "child complete") {
		t.Fatal(second, err)
	}
}
