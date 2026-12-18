package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Hold the worker turn open while the source interacts with the native forms.
type journeyWorker struct {
	*readinessRelaySession
	prompts chan string
}

func (w *journeyWorker) Send(text, _ string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	w.prompts <- text
	return nil
}

type journeyLiveWorker struct {
	*journeyWorker
	inputs chan string
}

func (w *journeyLiveWorker) SteerUserInput(text string) (bool, error) {
	w.inputs <- text
	return true, nil
}

type journeyAgent struct {
	*readinessRelayAgent
	worker core.AgentSession
}

func (a *journeyAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.worker, nil
}

func (f *nativeFormFixture) openAction(t *testing.T, card map[string]any, action string, values map[string]any) map[string]any {
	t.Helper()
	response := f.click(t, card, "/relay manage "+action, values)
	if response.Card == nil {
		t.Fatalf("%s: %+v", action, response.Toast)
	}
	return nativeFormJSON(t, response.Card.Data)
}

func relayAction(t *testing.T, card map[string]any, prefix string, index int) string {
	t.Helper()
	var action string
	nativeFormFind(card, func(item map[string]any) bool {
		value, _ := item["value"].(map[string]any)
		key, _ := value["action"].(string)
		if !strings.HasPrefix(key, "cmd:/relay manage "+prefix) {
			return false
		}
		if index > 0 {
			index--
			return false
		}
		action = strings.TrimPrefix(key, "cmd:/relay manage ")
		return true
	})
	if action == "" {
		t.Fatalf("missing %s on %v", prefix, card)
	}
	return action
}

func relayOptions(t *testing.T, card map[string]any, field string, multi bool) []any {
	t.Helper()
	control := nativeFormFind(card, func(item map[string]any) bool { return item["name"] == field })
	tag := "select_static"
	if multi {
		tag = "multi_select_static"
	}
	if control["tag"] != tag || control["required"] != true || control["width"] != "fill" {
		t.Fatal(field, control)
	}
	var values []any
	for _, item := range control["options"].([]any) {
		values = append(values, item.(map[string]any)["value"])
	}
	return values
}

func newJourneyWorker(id string) *journeyWorker {
	return &journeyWorker{readinessRelaySession: &readinessRelaySession{id: id, events: make(chan core.Event, 10)}, prompts: make(chan string, 10)}
}

func TestRelayNativeSteerJourney(t *testing.T) {
	b := &journeyLiveWorker{journeyWorker: newJourneyWorker("session-b"), inputs: make(chan string, 10)}
	c := newJourneyWorker("session-c")
	f := newNativeFormWorkers(t, map[string]core.Agent{
		"b": &journeyAgent{&readinessRelayAgent{session: b.readinessRelaySession}, b},
		"c": &journeyAgent{&readinessRelayAgent{session: c.readinessRelaySession}, c},
	}, "b", "c")
	text := func(card map[string]any) string {
		data, err := json.Marshal(card)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	await := func(ch chan string, want string) {
		t.Helper()
		select {
		case got := <-ch:
			if !strings.Contains(got, want) {
				t.Fatal(got, want)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("worker did not receive %q", want)
		}
	}
	home := f.command(t, "/relay")
	for name, prompts := range map[string]chan string{"b": b.prompts, "c": c.prompts} {
		compose := f.openAction(t, home, "compose", nil)
		var target any
		for _, option := range relayOptions(t, compose, "target", false) {
			if option == name {
				target = option
			}
		}
		if target == nil {
			t.Fatalf("missing bound worker %s", name)
		}
		result := f.openAction(t, compose, "compose-submit", map[string]any{"target": target, "message": "start-" + name})
		await(prompts, "start-"+name)
		home = f.openAction(t, result, "home", nil)
	}
	agents := f.openAction(t, home, "agents", nil)
	if strings.Count(text(agents), "cmd:/relay manage task ") != 2 {
		t.Fatal("active worker links missing", text(agents))
	}
	home = f.openAction(t, agents, "home", nil)
	tasks := f.openAction(t, home, "tasks", nil)
	preview := func(tasks map[string]any, mode, message string, target string) map[string]any {
		t.Helper()
		form := f.openAction(t, tasks, "task-steer", nil)
		targets := relayOptions(t, form, "targets", true)
		if len(targets) != 2 || targets[0] == targets[1] {
			t.Fatal(targets)
		}
		if target != "" {
			field := nativeFormFind(form, func(m map[string]any) bool { return m["name"] == "targets" })
			option := nativeFormFind(field, func(m map[string]any) bool {
				label, _ := m["text"].(map[string]any)
				str, _ := label["content"].(string)
				return strings.HasPrefix(str, target+" ") || strings.HasPrefix(str, target+"@")
			})
			if option == nil {
				t.Fatal(field)
			}
			targets = []any{option["value"]}
		}
		var selected any
		for _, key := range relayOptions(t, form, "mode", false) {
			if key == mode {
				selected = key
			}
		}
		if selected == nil {
			t.Fatal(mode)
		}
		check := f.openAction(t, form, "steer-preview", map[string]any{"targets": targets, "mode": selected, "message": message})
		if !strings.Contains(text(check), message) {
			t.Fatal(check)
		}
		return check
	}
	confirm := func(check map[string]any) map[string]any {
		t.Helper()
		return f.openAction(t, check, relayAction(t, check, "steer-confirm ", 0), nil)
	}
	check := preview(tasks, "live", "cancel-this", "")
	tasks = f.openAction(t, check, relayAction(t, check, "steer-cancel ", 0), nil)
	if len(b.inputs) != 0 {
		t.Fatal("cancelled preview sent a message")
	}
	check = preview(tasks, "live", "immediate", "")
	receipt := confirm(check)
	if !strings.Contains(text(receipt), "sent to the active turn") || !strings.Contains(text(receipt), "Choose queue") {
		t.Fatal(receipt)
	}
	await(b.inputs, "immediate")
	confirm(check)
	if len(b.inputs) != 0 {
		t.Fatal("duplicate click sent a second message")
	}
	tasks = f.openAction(t, receipt, "tasks", nil)
	check = preview(tasks, "auto", "batch-instruction", "")
	receipt = confirm(check)
	await(b.inputs, "batch-instruction")
	if !strings.Contains(text(receipt), "Queued") || !strings.Contains(text(receipt), "sent to the active turn") {
		t.Fatal(receipt)
	}
	tasks = f.openAction(t, receipt, "tasks", nil)
	receipt = confirm(preview(tasks, "queue", "queued-second", "c"))
	queue := f.openAction(t, receipt, "queue", nil)
	edit := func(op string, index int) {
		t.Helper()
		queue = f.openAction(t, queue, relayAction(t, queue, "queue-edit "+op+" ", index), nil)
	}
	if strings.Count(text(queue), "queue-edit pause ") != 2 {
		t.Fatal(queue)
	}
	edit("first", 1)
	if strings.Index(text(queue), "queued-second") > strings.Index(text(queue), "batch-instruction") {
		t.Fatal("queue order unchanged")
	}
	edit("pause", 0)
	if !strings.Contains(text(queue), "Paused") {
		t.Fatal(queue)
	}
	edit("resume", 0)
	edit("remove", 0)
	if strings.Contains(text(queue), "queued-second") || !strings.Contains(text(queue), "batch-instruction") || len(c.prompts) != 0 || len(b.inputs) != 0 {
		t.Fatal(queue)
	}
	finish := func(w *journeyWorker, result string) {
		w.events <- core.Event{Type: core.EventResult, Done: true, SessionID: w.id, Content: result}
	}
	finish(b.journeyWorker, "first-completed")
	finish(c, "second-completed")
	await(c.prompts, "batch-instruction")
	finish(c, "queued-completed")
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		queue = f.openAction(t, queue, "queue 0", nil)
		if strings.Contains(text(queue), "Completed") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(text(queue), "Completed") {
		t.Fatal("child task did not complete", text(queue))
	}
	detail := f.openAction(t, queue, relayAction(t, queue, "task ", 0), nil)
	if !strings.Contains(text(detail), "queued-completed") || len(c.prompts) != 0 || len(b.prompts) != 0 {
		t.Fatal(detail)
	}
}

func TestRelayNativeFailureReassignAndStop(t *testing.T) {
	b, c := newJourneyWorker("session-b"), newJourneyWorker("session-c")
	f := newNativeFormWorkers(t, map[string]core.Agent{
		"b": &journeyAgent{&readinessRelayAgent{session: b.readinessRelaySession}, b},
		"c": &journeyAgent{&readinessRelayAgent{session: c.readinessRelaySession}, c},
	}, "b", "c")
	compose := f.openAction(t, f.command(t, "/relay"), "compose", nil)
	detail := f.openAction(t, compose, "compose-submit", map[string]any{"target": "b", "message": "first attempt"})
	select {
	case <-b.prompts:
	case <-time.After(3 * time.Second):
		t.Fatal("first task did not start")
	}
	b.events <- core.Event{Type: core.EventError, Error: errors.New("worker interrupted")}
	tasks := f.openAction(t, detail, "tasks", nil)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := json.Marshal(tasks)
		if strings.Contains(string(raw), "task-reassign ") {
			break
		}
		time.Sleep(50 * time.Millisecond)
		tasks = f.openAction(t, tasks, "tasks 0", nil)
	}
	from := relayAction(t, tasks, "task-reassign ", 0)
	oldID := strings.TrimPrefix(from, "task-reassign ")
	form := f.openAction(t, tasks, from, nil)
	options := relayOptions(t, form, "replacement", false)
	if len(options) != 1 {
		t.Fatal("expected only the other worker", form)
	}
	preview := f.openAction(t, form, "steer-preview", map[string]any{"replacement": options[0], "message": "verify partial work"})
	if len(c.prompts) != 0 {
		t.Fatal("replacement started without confirmation")
	}
	confirm := relayAction(t, preview, "steer-confirm ", 0)
	receipt := f.openAction(t, preview, confirm, nil)
	if raw, _ := json.Marshal(receipt); !strings.Contains(string(raw), "Submitted") {
		t.Fatal(receipt)
	}
	select {
	case prompt := <-c.prompts:
		if !strings.Contains(prompt, oldID) || !strings.Contains(prompt, "verify partial work") {
			t.Fatal(prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("replacement task did not start")
	}
	f.openAction(t, preview, confirm, nil)
	tasks = f.openAction(t, receipt, "tasks", nil)
	stop := relayAction(t, tasks, "task-stop ", 0)
	if strings.HasSuffix(stop, oldID) {
		t.Fatal("stop targets the wrong task")
	}
	stopped := f.openAction(t, tasks, stop, nil)
	tasks = f.openAction(t, stopped, "tasks", nil)
	if raw, _ := json.Marshal(tasks); strings.Contains(string(raw), "task-stop ") || strings.Contains(string(raw), from) || len(c.prompts) != 0 || len(b.prompts) != 0 {
		t.Fatal("duplicate work or stale controls after stop", tasks)
	}
}
