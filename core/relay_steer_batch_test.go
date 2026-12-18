package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelaySteerRemoteFallbackAndQueue(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	owner := relaypeer.Owner{Project: "b", Session: "test:b-chat:admin", Platform: "test", User: "admin"}
	left.b.sessions.GetOrCreateActive(owner.Session)
	resp, err := left.rm.Send(context.Background(), RelayRequest{From: "b", SessionKey: owner.Session, To: "b@right", Message: "initial", Async: true, composeID: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	liveWait(t, func() bool { v, _ := left.rm.tasks.Get(resp.TaskID); return v.State == "running" })
	form := followupForm(t, left.b, owner, "task-steer", resp.TaskID)
	previewFollowup(t, left.b, owner, form, "auto", "on remote", "")
	if receipt := sendFollowup(t, left.b, owner, form); !strings.Contains(receipt, "Queued") || !strings.Contains(receipt, "@right") {
		t.Fatal(receipt)
	}
	right.as.events <- Event{Type: EventResult, Content: "initial result", Done: true}
	select {
	case got := <-right.as.prompts:
		if !strings.Contains(got, "on remote") {
			t.Fatal(got)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("remote queue did not dispatch", queueForTest(t, left.rm))
	}
	right.as.events <- Event{Type: EventResult, Content: "final result", Done: true}
	liveWait(t, func() bool { left.rm.pollFollowups(); return queueForTest(t, left.rm)[0].State == "finished" })
}

func TestRelayQueueCrashAfterClaimIsNeverRepeated(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := followupOwner(f)
	if err := f.rm.enqueueFollowup(owner, "conversation", steerTarget{Task: "task"}, "work"); err != nil {
		t.Fatal(err)
	}
	item := queueForTest(t, f.rm)[0]
	if err := f.rm.advanceFollowup(item, "sending", ""); err != nil {
		t.Fatal(err)
	}
	f.rm.pollFollowups()
	f.rm.pollFollowups()
	if got := queueForTest(t, f.rm)[0]; got.State != "uncertain" || got.Message != "" || len(f.as.prompts) > 0 {
		t.Fatal(got)
	}
}

func TestRelayQueueFailedParentBlocked(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	form := followupForm(t, f.a, owner, "task-steer", task.ID)
	previewFollowup(t, f.a, owner, form, "queue", "do it", "")
	sendFollowup(t, f.a, owner, form)
	close(f.as.events)
	liveAwaitResult(t, done)
	f.rm.pollFollowups()
	if got := queueForTest(t, f.rm); len(got) != 1 || got[0].State != "blocked" || len(f.as.prompts) > 0 {
		t.Fatal(got)
	}
}

func TestRelaySteerActiveBeforeRecentHistoryAndQuestion(t *testing.T) {
	f, worker, id := startSteerCardTask(t)
	owner := followupOwner(f)
	for range 22 {
		task, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "a", TargetProject: "b", TargetNode: f.rm.tasks.Node, Generation: f.rm.tasks.Generation, Message: "record"}, relaytask.Route{Session: owner.Session, Platform: owner.Platform, User: owner.User}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.rm.tasks.Finish(task.ID, "failed_before_exec", "", "test", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.rm.tasks.Update(id, func(task *relaytask.Task) error { task.Question = "Which file?"; task.QuestionID = "q1"; return nil }); err != nil {
		t.Fatal(err)
	}
	list, err := f.a.taskListCard(owner, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"task-steer " + id, "task-answer " + id, "tasks 1"} {
		if _, ok := findCardAction(list, "cmd:/relay manage "+action); !ok {
			t.Fatal(list.RenderText())
		}
	}
	form := followupForm(t, f.a, owner, "task-steer", id)
	previewFollowup(t, f.a, owner, form, "auto", "wait", "")
	if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "Waiting") || len(worker.inputs) > 0 || len(queueForTest(t, f.rm)) != 0 {
		t.Fatal(receipt)
	}
	answer := followupForm(t, f.a, owner, "task-answer", id)
	previewFollowup(t, f.a, owner, answer, "", "main.go", "")
	if receipt := sendFollowup(t, f.a, owner, answer); !strings.Contains(receipt, "Answer delivered") {
		t.Fatal(receipt)
	}
	task, _ := f.rm.tasks.Get(id)
	if task.Answer != "main.go" || task.Question != "" {
		t.Fatal(task.Answer)
	}
}

func TestRelayQueueReassignFailedTaskOnlyOnce(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	close(f.as.events)
	liveAwaitResult(t, done)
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
	form := followupForm(t, f.a, owner, "task-reassign", task.ID)
	if len(form.Fields[0].Options) != 1 {
		t.Fatal(form)
	}
	preview, err := f.a.previewSteer(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"message": "verify changes", "replacement": form.Fields[0].Options[0].Value}})
	if err != nil || !strings.Contains(preview.RenderText(), "other") || len(session.prompts) > 0 {
		t.Fatal(err)
	}
	for range 2 {
		if receipt := sendFollowup(t, f.a, owner, form); !strings.Contains(receipt, "Submitted") {
			t.Fatal(receipt)
		}
	}
	if got := liveAwaitPrompt(t, session); !strings.Contains(got, "verify changes") || !strings.Contains(got, task.ID) || len(session.prompts) != 0 {
		t.Fatal(got)
	}
	session.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveWait(t, func() bool { return !other.relayActivity.isReserved() })
	saved, err := f.rm.tasks.Get(task.ID)
	if err != nil || canReassign(saved) {
		t.Fatal("second reassign allowed")
	}
}

type relayDeliveryRecorder struct {
	*liveTestPlatform
	receipts chan durableNoticeCall
}

func (p *relayDeliveryRecorder) SendOrUpdateCard(_ context.Context, _ any, id, key string, c *Card) (string, error) {
	p.receipts <- durableNoticeCall{messageID: id, deliveryID: key, content: c.RenderText()}
	return "receipt-1", nil
}
func TestRelayDeliveryCardQuestionToResult(t *testing.T) {
	f := newLiveFixture(t)
	p := &relayDeliveryRecorder{liveTestPlatform: f.pa, receipts: make(chan durableNoticeCall, 8)}
	f.a.platforms = []Platform{p}
	f.a.platformReady[p] = true
	f.setup()
	p.clearSent()
	owner := followupOwner(f)
	f.a.sessions.GetOrCreateActive(owner.Session)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	id := waitTask(t, f).ID
	if err := f.rm.tasks.Update(id, func(task *relaytask.Task) error { task.Question = "Which test?"; task.QuestionID = "pick"; return nil }); err != nil {
		t.Fatal(err)
	}
	f.rm.wakeTasks()
	read := func() durableNoticeCall {
		t.Helper()
		select {
		case got := <-p.receipts:
			return got
		case <-time.After(3 * time.Second):
			t.Fatal("missing delivery card")
			return durableNoticeCall{}
		}
	}
	first := read()
	if first.messageID != "" || !strings.Contains(first.content, "Which test?") || !strings.Contains(first.content, "Answer question") {
		t.Fatal(first)
	}
	f.as.events <- Event{Type: EventResult, Content: "tested", Done: true}
	liveAwaitResult(t, done)
	final := read()
	if final.messageID != "receipt-1" || !strings.Contains(final.content, "tested") || strings.Contains(final.content, "Answer question") {
		t.Fatal(final)
	}
	liveWait(t, func() bool { v, _ := f.rm.tasks.Get(id); return v.SourceChat == "delivered" })
	if len(p.receipts) > 0 || len(p.getSent()) > 0 {
		t.Fatalf("unexpected additional cards %d or text replies %v", len(p.receipts), p.getSent())
	}
}
