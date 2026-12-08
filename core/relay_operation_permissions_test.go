package core

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayBulkChangesOneOperationAcrossOnlySelectedProjects(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	a, _ := workflowOwners(f)
	for _, name := range []string{"c", "d"} {
		e := NewEngine(name, &stubAgent{}, []Platform{f.pb}, "", LangEnglish)
		e.SetAdminFrom("admin")
		f.rm.RegisterEngine(name, e)
		t.Cleanup(e.cancel)
		if err := f.rm.registerInbox(name, relayInbox{Platform: "test", SessionKey: "test:" + name + ":admin", UserID: "admin"}); err != nil {
			t.Fatal(err)
		}
		if err := f.rm.bindLive("a", relayInbox{Platform: "test", SessionKey: a.Session, UserID: "admin"}, name); err != nil {
			t.Fatal(err)
		}
	}
	before := f.rm.selectionBindings(a)
	if len(before) != 3 {
		t.Fatal(before)
	}
	card, err := f.a.bindingEditCard(a)
	if err != nil {
		t.Fatal(err)
	}
	var rendered CardForm
	for _, element := range card.Elements {
		if form, ok := element.(CardForm); ok {
			rendered = form
		}
	}
	if rendered.ID == "" {
		t.Fatal("missing native selector")
	}
	selected := []string{projectChoiceID(before[0].Target), projectChoiceID(before[1].Target)}
	form, err := f.rm.saveBulkForm(a, &CardFormSubmission{ID: rendered.ID, Values: map[string]string{"items": strings.Join(selected, ","), "action": "permission", "value": "query", "decision": "deny"}}, "bulk-preview")
	if err != nil {
		t.Fatal(err)
	}
	batch, err := f.rm.bulkBindingBatch(form)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Toggles) != 2 || len(batch.Edges) != 0 {
		t.Fatal("permission edit recreated bindings", batch)
	}
	if err := f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	after := f.rm.selectionBindings(a)
	for i, b := range after {
		task := &relaytask.Task{Request: relaytask.Request{TargetNode: f.rm.tasks.Node, SourceProject: "a", TargetProject: b.Target.Project, BindingID: b.Local.BindingID}, SourceRoute: relaytask.Route{Project: "a", Session: a.Session, User: "admin", Platform: "test"}}
		if (f.rm.taskOperationAllowed(task, "query") != nil) != (i < 2) {
			t.Fatal("query permission applied to wrong selection", i)
		}
		if err := f.rm.taskOperationAllowed(task, "stop"); err != nil {
			t.Fatal("another operation changed", err)
		}
		if i == 2 && bindingValueSnapshot(b) != bindingValueSnapshot(before[i]) {
			t.Fatal("unselected binding changed")
		}
		if i < 2 && !sameLiveExecutionLink(*b.Local, *before[i].Local) {
			t.Fatal("query-only edit interrupts running execution")
		}
	}
	if err := f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal("duplicate confirmation", err)
	}
}

func TestRelaySingleSubmissionDenyStopsDispatchWithoutRemovingBinding(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	a, _ := workflowOwners(f)
	before := f.rm.selectionBindings(a)[0]
	batch := relayBindingBatch{ID: "operation-test", Owner: a, Toggles: []relayBindingToggle{{Before: before, Operation: "submit", Denied: true}}}
	if err := f.rm.applyBindingToggles(&batch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.rm.Send(context.Background(), f.request()); err == nil {
		t.Fatal("blocked submit reached agent")
	}
	if len(f.rm.selectionBindings(a)) != 1 || f.agent.starts.Load() != 0 {
		t.Fatal("deny removed binding or started agent")
	}
	if sameLiveExecutionLink(*f.rm.selectionBindings(a)[0].Local, *before.Local) {
		t.Fatal("submission deny did not revoke active execution")
	}
}

func TestRelayStopDoesNotRevealBlockedQueryResults(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	a, _ := workflowOwners(f)
	if err := f.rm.ensureTasks(); err != nil {
		t.Fatal(err)
	}
	before := f.rm.selectionBindings(a)[0]
	batch := relayBindingBatch{ID: "query-deny", Owner: a, Toggles: []relayBindingToggle{{Before: before, Operation: "query", Denied: true}}}
	if err := f.rm.applyBindingToggles(&batch); err != nil {
		t.Fatal(err)
	}
	task, err := f.rm.tasks.Allocate(relaytask.Request{SourceProject: "a", TargetProject: "b", TargetNode: f.rm.tasks.Node, Message: "private request"}, relaytask.Route{Project: "a", Session: a.Session, Platform: "test", User: "admin"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.tasks.Update(task.ID, func(task *relaytask.Task) error { task.State = "completed"; task.Text = "PRIVATE_RESULT"; return nil }); err != nil {
		t.Fatal(err)
	}
	api := &APIServer{relay: f.rm}
	request, _ := json.Marshal(map[string]string{"from": "a", "session_key": a.Session, "task_id": task.ID, "operation": "stop"})
	w := httptest.NewRecorder()
	api.handleRelayTask(w, httptest.NewRequest("POST", "/relay/task", strings.NewReader(string(request))))
	if w.Code != 200 || strings.Contains(w.Body.String(), "PRIVATE_RESULT") || !strings.Contains(w.Body.String(), task.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
}
