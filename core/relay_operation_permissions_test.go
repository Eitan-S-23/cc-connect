package core

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestRelayLocalImmediateResultHonorsBoundOperationIdentity(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.rm.SetTimeout(time.Second)
	a, _ := workflowOwners(f)
	if err := f.rm.updateLive(func(s *relayLiveState) error {
		key := relaySourceKey("a", a.Session)
		link := s.Links[key]["b"]
		link.BindingID = "native-reviewed-binding"
		link.DeniedOperations = "query"
		s.Links[key]["b"] = link
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		response *RelayResponse
		err      error
	}
	done := make(chan outcome, 1)
	go func() { response, err := f.rm.Send(context.Background(), f.request()); done <- outcome{response, err} }()
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventResult, Content: "HIDDEN_LOCAL_RESULT", Done: true}
	result := <-done
	if result.err != nil || result.response == nil || strings.Contains(result.response.Response, "HIDDEN_LOCAL_RESULT") {
		t.Fatal(result)
	}
	task, err := f.rm.tasks.Get(result.response.TaskID)
	if err != nil || task.BindingID != "native-reviewed-binding" || task.Text != "HIDDEN_LOCAL_RESULT" || task.SourceReceived {
		t.Fatal(task, err)
	}
	if _, err := f.rm.QueryTask("a", a.Session, task.ID); err == nil {
		t.Fatal("query bypassed the source restriction")
	}
}

func TestRelaySetupGuideDoesNotDiscoverSharesWhenReadIsBlocked(t *testing.T) {
	left, right, owner, _, rroot := sharingFixture(t)
	if err := right.rm.addShare(relaySharedRoot{Node: left.rm.tasks.Node, Source: "b", Project: "b", Name: "PRIVATE_SHARE", Path: rroot}); err != nil {
		t.Fatal(err)
	}
	left.rm.peersMu.Lock()
	key := relaySourceKey(owner.Project, owner.Session)
	for name, binding := range left.rm.remote.Bindings[key] {
		binding.DeniedOperations = "read"
		left.rm.remote.Bindings[key][name] = binding
	}
	left.rm.peersMu.Unlock()
	guide, _, err := left.rm.buildRelaySetupGuide(context.Background(), relaySetupOperation{ID: "guide-check", Owner: owner})
	if err != nil || strings.Contains(guide, "PRIVATE_SHARE") || !strings.Contains(guide, "file reading is blocked") {
		t.Fatal(guide, err)
	}
	left.rm.peersMu.Lock()
	for name, binding := range left.rm.remote.Bindings[key] {
		binding.Disabled = true
		left.rm.remote.Bindings[key][name] = binding
	}
	left.rm.peersMu.Unlock()
	targets, err := left.rm.BoundTargets(owner.Project, owner.Session)
	if err != nil || len(targets) != 0 {
		t.Fatal(targets, err)
	}
}
