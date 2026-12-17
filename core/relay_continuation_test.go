package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func relaySourceFixture(t *testing.T) (*liveFixture, *liveTestSession, *Session) {
	t.Helper()
	f := newLiveFixture(t)
	source := &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 10)}
	f.a.agent = &liveTestAgent{session: source}
	f.setup()
	s := f.a.sessions.GetOrCreateActive(f.request().SessionKey)
	t.Cleanup(func() { f.a.cancel(); liveWait(t, func() bool { return !s.Busy() }) })
	return f, source, s
}

func TestRelayRemoteQuestionRoundTrip(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	key := "test:b-chat:admin"
	left.b.sessions.GetOrCreateActive(key)
	ctx := context.Background()
	resp, err := left.rm.Send(ctx, RelayRequest{From: "b", To: "b@right", SessionKey: key, Message: "remote question", Async: true})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	q, err := right.rm.exchange(ctx, "ask", "b", key, resp.TaskID, "", "remote choice?")
	if err != nil {
		t.Fatal(err)
	}
	qid := q.(relayAnswer).ID
	select {
	case got := <-left.as.prompts:
		if !strings.Contains(got, qid) {
			t.Fatal(got)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("source not woken for remote question")
	}
	if _, err = left.rm.exchange(ctx, "answer", "b", key, resp.TaskID, qid, "first"); err != nil {
		t.Fatal(err)
	}
	ans, err := right.rm.exchange(ctx, "answer-status", "b", key, resp.TaskID, qid, "")
	if err != nil || ans.(relayAnswer).Answer != "first" {
		t.Fatal(err, ans)
	}
	left.as.events <- Event{Type: EventResult, Content: "answered", Done: true}
	right.as.events <- Event{Type: EventResult, Content: "remote done", Done: true}
	select {
	case got := <-left.as.prompts:
		if !strings.Contains(got, "remote done") {
			t.Fatal(got)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("no completion")
	}
	left.as.events <- Event{Type: EventResult, Content: "finished", Done: true}
}

func TestRelayTimeoutWakesSameSourceAfterBusy(t *testing.T) {
	f, src, s := relaySourceFixture(t)
	gen, _ := s.TryLock()
	defer s.Unlock(gen)
	f.rm.SetTimeout(20 * time.Millisecond)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	liveAwaitResult(t, done)
	task := waitTask(t, f)
	f.as.events <- Event{Type: EventResult, Content: "result after timeout", Done: true}
	liveWait(t, func() bool { v, _ := f.rm.tasks.Get(task.ID); return v.Terminal() })
	if len(src.prompts) != 0 {
		t.Fatal("interrupted busy owner")
	}
	s.Unlock(gen)
	if got := liveAwaitPrompt(t, src); !strings.Contains(got, "result after timeout") {
		t.Fatal(got)
	}
	src.events <- Event{Type: EventResult, Done: true, Content: "processed"}
	liveWait(t, func() bool { return !s.Busy() })
	v, _ := f.rm.tasks.Get(task.ID)
	if needsRelayWake(v) || v.Continuation != "accepted" || v.ModelRead || v.ToolReturned {
		t.Fatal("incorrect continuation receipt")
	}
}

func TestRelayWorkerQuestionAndFailure(t *testing.T) {
	f, src, s := relaySourceFixture(t)
	req := f.request()
	req.Async = true
	ctx := context.Background()
	resp, err := f.rm.Send(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	id := resp.TaskID
	ask, err := f.rm.exchange(ctx, "ask", "b", "test:b-chat:admin", id, "", "which file?")
	if err != nil {
		t.Fatal(err)
	}
	question := ask.(relayAnswer).ID
	got := liveAwaitPrompt(t, src)
	if !strings.Contains(got, question) || !strings.Contains(got, "which file?") {
		t.Fatal(got)
	}
	if _, err = f.rm.exchange(ctx, "answer", "a", req.SessionKey, id, "old", "wrong"); err == nil {
		t.Fatal("accepted stale answer")
	}
	if _, err = f.rm.exchange(ctx, "answer", "a", req.SessionKey, id, question, "README"); err != nil {
		t.Fatal(err)
	}
	result, err := f.rm.exchange(ctx, "answer-status", "b", "test:b-chat:admin", id, question, "")
	if err != nil || result.(relayAnswer).Answer != "README" {
		t.Fatal(err, result)
	}
	src.events <- Event{Type: EventResult, Content: "answered", Done: true}
	liveWait(t, func() bool { return !s.Busy() })
	f.as.events <- Event{Type: EventText, Content: "partial evidence"}
	close(f.as.events)
	got = liveAwaitPrompt(t, src)
	if !strings.Contains(got, "partial evidence") || !strings.Contains(got, "interrupted") {
		t.Fatal(got)
	}
	src.events <- Event{Type: EventResult, Content: "reviewed failure", Done: true}
}

func TestRelayWakeRejectsChangedSourceOrStoppedTask(t *testing.T) {
	for _, action := range []string{"switch", "stop", "ack", "unbind"} {
		t.Run(action, func(t *testing.T) {
			f, src, _ := relaySourceFixture(t)
			req := f.request()
			req.Async = true
			res, err := f.rm.Send(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			liveAwaitPrompt(t, f.as)
			switch action {
			case "switch":
				f.a.sessions.NewSession(req.SessionKey, "")
			case "stop":
				f.a.cancelRelayFollowups(req.SessionKey)
			case "ack":
				_ = f.rm.tasks.Update(res.TaskID, func(t *relaytask.Task) error { t.ModelRead = true; return nil })
			case "unbind":
				f.command(f.a, f.pa, "a-chat", "/bind -b")
			}
			f.as.events <- Event{Type: EventResult, Content: "late", Done: true}
			liveWait(t, func() bool { v, _ := f.rm.tasks.Get(res.TaskID); return v.Terminal() })
			v, _ := f.rm.tasks.Get(res.TaskID)
			v.Updated = time.Now().Add(-time.Minute)
			f.rm.resumeRelaySources([]relaytask.Task{*v})
			v, _ = f.rm.tasks.Get(res.TaskID)
			if v.Continuation != "" || len(src.prompts) > 0 {
				t.Fatal("stale task woke model")
			}
		})
	}
}

func TestRelayWakeCoalescesAndSkipsToolReturn(t *testing.T) {
	f, src, s := relaySourceFixture(t)
	gen, _ := s.TryLock()
	defer s.Unlock(gen)
	req := f.request()
	req.Async = true
	group := []relaytask.Task{}
	for i, body := range []string{"first result", "second result", "synchronous result"} {
		v, err := f.rm.Send(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		liveAwaitPrompt(t, f.as)
		f.as.events <- Event{Type: EventResult, Content: body, Done: true}
		liveWait(t, func() bool {
			t, _ := f.rm.tasks.Get(v.TaskID)
			return t.Terminal() && !f.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy()
		})
		if i == 2 {
			_ = f.rm.tasks.Update(v.TaskID, func(t *relaytask.Task) error { t.ToolReturned = true; return nil })
		}
		task, _ := f.rm.tasks.Get(v.TaskID)
		task.Updated = time.Now().Add(-time.Minute)
		group = append(group, *task)
	}
	s.Unlock(gen)
	f.rm.resumeRelaySources(group)
	prompt := liveAwaitPrompt(t, src)
	if !strings.Contains(prompt, "first result") || !strings.Contains(prompt, "second result") || strings.Contains(prompt, "synchronous result") {
		t.Fatal(prompt)
	}
	src.events <- Event{Type: EventResult, Content: "merged", Done: true}
	liveWait(t, func() bool { return !s.Busy() })
	f.rm.resumeRelaySources(group)
	if s.Busy() {
		t.Fatal("stale snapshot re-admitted")
	}
}

type relayWakeStartAgent struct {
	*liveTestAgent
	beforeStart func() error
}

func (a *relayWakeStartAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	if err := a.beforeStart(); err != nil {
		return nil, err
	}
	return a.liveTestAgent.StartSession(ctx, id)
}

func TestRelayWakeRechecksBatchBeforeDispatch(t *testing.T) {
	f, src, s := relaySourceFixture(t)
	gen, _ := s.TryLock()
	defer s.Unlock(gen)
	var ids []string
	f.a.agent = &relayWakeStartAgent{f.a.agent.(*liveTestAgent), func() error {
		return f.rm.tasks.Update(ids[1], func(v *relaytask.Task) error { v.ModelRead = true; return nil })
	}}
	req := f.request()
	req.Async = true
	for _, body := range []string{"unread result", "already acknowledged"} {
		v, err := f.rm.Send(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.TaskID)
		liveAwaitPrompt(t, f.as)
		f.as.events <- Event{Type: EventResult, Content: body, Done: true}
		liveWait(t, func() bool {
			task, _ := f.rm.tasks.Get(v.TaskID)
			return task.Terminal() && !f.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy()
		})
	}
	s.Unlock(gen)
	prompt := liveAwaitPrompt(t, src)
	if !strings.Contains(prompt, "unread result") || strings.Contains(prompt, "already acknowledged") {
		t.Fatal(prompt)
	}
	src.events <- Event{Type: EventResult, Done: true, Content: "processed"}
	liveWait(t, func() bool { return !s.Busy() })
	for _, entry := range s.GetHistory(10) {
		if strings.Contains(entry.Content, "already acknowledged") {
			t.Fatal("stale result leaked into history")
		}
	}
}
