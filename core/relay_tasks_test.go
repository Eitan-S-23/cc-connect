package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func waitTask(t *testing.T, f *liveFixture) *relaytask.Task {
	t.Helper()
	var task *relaytask.Task
	liveWait(t, func() bool {
		list, err := f.rm.PendingTasks("a", "test:a-chat:admin")
		if err == nil && len(list) > 0 {
			task = &list[0]
			return true
		}
		return false
	})
	return task
}

func TestRelayDurableResultWhenSourceBusyAndDeliveryFails(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.rm.SetTimeout(10 * time.Millisecond)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	liveAwaitResult(t, done)
	task := waitTask(t, f)
	sourceSession := f.a.sessions.GetOrCreateActive("test:a-chat:admin")
	gen, ok := sourceSession.TryLock()
	if !ok {
		t.Fatal("source lock")
	}
	defer sourceSession.Unlock(gen)
	f.pa.mu.Lock()
	f.pa.fail = true
	f.pa.mu.Unlock()
	f.as.events <- Event{Type: EventResult, Content: "durable late result", Done: true}
	liveWait(t, func() bool {
		v, err := f.rm.QueryTask("a", "test:a-chat:admin", task.ID)
		return err == nil && v.State == "completed" && v.SourceReceived
	})
	got, err := f.rm.QueryTask("a", "test:a-chat:admin", task.ID)
	if err != nil || got.SourceChat == "delivered" || got.ModelRead {
		t.Fatal(got, err)
	}
	f.pa.mu.Lock()
	f.pa.fail = false
	f.pa.mu.Unlock()
	f.rm.wakeTasks()
	liveWait(t, func() bool {
		v, _ := f.rm.QueryTask("a", "test:a-chat:admin", task.ID)
		return v.SourceChat == "delivered"
	})
	if !sourceSession.Busy() {
		t.Fatal("notification interrupted source turn")
	}
	if _, err = f.rm.QueryTask("a", "test:other:admin", task.ID); err == nil {
		t.Fatal("task exposed to another chat")
	}
}

func TestRelaySilentResultHasNoControlMarker(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventResult, Content: "NO_REPLY", Done: true}
	got := liveAwaitResult(t, done)
	if got.err != nil || got.text != "" {
		t.Fatal(got)
	}
	task := waitTask(t, f)
	if !task.Silent || task.Text != "" || task.State != "completed" {
		t.Fatal(task)
	}
}

func TestRelayClosedEventStreamRetainsPartialResult(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventText, Content: "partial evidence"}
	close(f.as.events)
	got := liveAwaitResult(t, done)
	if got.err == nil || !strings.Contains(got.text, "partial evidence") {
		t.Fatal(got)
	}
	task := waitTask(t, f)
	if task.State != "interrupted" {
		t.Fatal(task)
	}
}

func TestRelayEventErrorRetainsPartialResult(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventText, Content: "partial evidence"}
	f.as.events <- Event{Type: EventError, Error: errors.New("worker failed")}
	got := liveAwaitResult(t, done)
	task := waitTask(t, f)
	if got.err == nil || task.State != "interrupted" || task.Text != "partial evidence" || task.Error != "worker failed" {
		t.Fatalf("state=%q partial=%q error=%q", task.State, task.Text, task.Error)
	}
}

func TestRelayOldStopCannotCancelLaterHumanTurn(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
	liveAwaitResult(t, done)
	liveWait(t, func() bool { return !f.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy() })
	f.command(f.b, f.pb, "b-chat", "a new human question")
	liveAwaitPrompt(t, f.as)
	if _, err := f.rm.StopTask("a", "test:a-chat:admin", task.ID); err != nil {
		t.Fatal(err)
	}
	if f.as.closed.Load() {
		t.Fatal("old stop closed new session")
	}
	if !f.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy() {
		t.Fatal("old stop unlocked new turn")
	}
	f.as.events <- Event{Type: EventResult, Content: "human answer", Done: true}
}

func TestRelayCompletionSurvivesManagerRestart(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.pa.mu.Lock()
	f.pa.fail = true
	f.pa.mu.Unlock()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventResult, Content: "restart delivery", Done: true}
	liveAwaitResult(t, done)
	task := waitTask(t, f)
	liveWait(t, func() bool { return !f.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy() })
	if err := f.rm.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := NewRelayManager(filepath.Dir(f.rm.livePath))
	defer func() { _ = recovered.Close() }()
	recovered.RegisterEngine("a", f.a)
	f.pa.mu.Lock()
	f.pa.fail = false
	f.pa.mu.Unlock()
	recovered.wakeTasks()
	liveWait(t, func() bool {
		got, err := recovered.QueryTask("a", "test:a-chat:admin", task.ID)
		return err == nil && got.SourceChat == "delivered"
	})
}

func TestRelayFixedTurnRejectsLateCompletion(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	task := waitTask(t, f)
	f.rm.tasksMu.Lock()
	turn := f.rm.turns[task.ID]
	f.rm.tasksMu.Unlock()
	if _, err := f.rm.StopTask("a", "test:a-chat:admin", task.ID); err != nil {
		t.Fatal(err)
	}
	_ = turn.finish("late success", nil, false)
	liveAwaitResult(t, done)
	got, _ := f.rm.QueryTask("a", "test:a-chat:admin", task.ID)
	if got.State == "completed" {
		t.Fatal("cancelled turn became successful")
	}
	if !got.StopRequested || got.TargetChat != "suppressed" {
		t.Fatalf("unexpected stopped worker receipt: stop=%t target=%q", got.StopRequested, got.TargetChat)
	}
	if err := turn.dispatch(); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestRelayForcedUnlockCannotDispatchRetryOrOverwriteNewTurn(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.rm.SetTimeout(time.Millisecond)
	result, err := f.rm.Send(context.Background(), RelayRequest{From: "a", To: "b", SessionKey: "test:a-chat:admin", Message: "old work"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	f.rm.tasksMu.Lock()
	turn := f.rm.turns[result.TaskID]
	f.rm.tasksMu.Unlock()
	turn.mu.Lock()
	session := turn.session
	turn.mu.Unlock()
	if !session.ForceUnlock() {
		t.Fatal("no active lock")
	}
	gen, ok := session.TryLock()
	if !ok {
		t.Fatal("new turn could not lock")
	}
	defer session.Unlock(gen)
	path := filepath.Join(t.TempDir(), "late-artifact.txt")
	if err = os.WriteFile(path, []byte("old turn output"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.rm.ExportArtifact("b", "test:b-chat:admin", result.TaskID, path); err == nil {
		t.Fatal("stale turn exported after force unlock")
	}
	if err = turn.dispatch(); err == nil {
		t.Fatal("stale retry dispatched")
	}
	if err = turn.finish("late success", nil, false); err != nil {
		t.Fatal(err)
	}
	saved, err := f.rm.tasks.Get(result.TaskID)
	if err != nil || saved.State != "interrupted" {
		t.Fatal(saved, err)
	}
	if !session.ownsTurn(gen) {
		t.Fatal("old completion changed new lock")
	}
	f.as.events <- Event{Type: EventResult, Content: "late old event", Done: true}
}

func TestRelayAutoRetryPreservesTaskIDAndSealsOneResult(t *testing.T) {
	f := newLiveFixture(t)
	retry := &retryTestSession{attentionControlledSession: newAttentionControlledSession(), prompts: make(chan string, 16), id: "same-agent-thread"}
	f.agent.override = retry
	f.b.SetProjectStateStore(NewProjectStateStore(filepath.Join(t.TempDir(), "state.json")))
	f.b.autoRetryCommandCard([]string{"on"}, "test:b-chat:admin", "admin", false)
	f.setup()
	f.rm.SetTimeout(time.Millisecond)
	response, err := f.rm.Send(context.Background(), RelayRequest{From: "a", To: "b", SessionKey: "test:a-chat:admin", Message: "retry task"})
	if err != nil {
		t.Fatal(err)
	}
	if prompt := retryPrompt(t, retry); !strings.Contains(prompt, response.TaskID) {
		t.Fatal("missing task context")
	}
	var run *autoRetryRun
	liveWait(t, func() bool {
		f.b.autoRetryMu.Lock()
		defer f.b.autoRetryMu.Unlock()
		run = f.b.autoRetryRuns["test:b-chat:admin"]
		return run != nil
	})
	run.mu.Lock()
	run.delays = [3]time.Duration{}
	run.mu.Unlock()
	retry.events <- Event{Type: EventError, Error: errors.New("rate limit exceeded")}
	if prompt := retryPrompt(t, retry); prompt != f.b.i18n.T(MsgAutoRetryPrompt) {
		t.Fatal(prompt)
	}
	retry.events <- Event{Type: EventResult, Content: "retried result", Done: true}
	liveWait(t, func() bool {
		task, err := f.rm.QueryTask("a", "test:a-chat:admin", response.TaskID)
		return err == nil && task.State == "completed" && task.Attempts == 2 && task.Text == "retried result"
	})
	tasks, err := f.rm.tasks.List()
	if err != nil || len(tasks) != 1 {
		t.Fatal("retry allocated another task", tasks, err)
	}
}
