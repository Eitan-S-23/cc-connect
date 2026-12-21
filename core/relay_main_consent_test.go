package core

import (
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayParentSessionConsentInheritedWithoutAnotherReviewer(t *testing.T) {
	f, a, source, gen := startConversationReview(t, true)
	t.Cleanup(func() { source.UnlockWithoutUpdate(gen) })
	r := f.request()
	key := f.a.interactiveKeyForSessionKey(r.SessionKey)
	st := f.a.interactiveStates[key]
	st.approveAll = true
	f.a.grantMainConsent(st, &Message{SessionKey: r.SessionKey, UserID: "admin"}, "native-human-approval")
	r.Async = true
	response, err := f.rm.Send(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go version")
	awaitDecision(t, f.as, "allow")
	if len(a.reviews) != 0 || len(st.agentSession.(*steerCardWorker).inputs) != 0 {
		t.Fatal("existing human consent caused another review")
	}
	task, _ := f.rm.tasks.Get(response.TaskID)
	if len(task.ReviewAudit) != 1 || task.ReviewAudit[0].Actor != "user-session" || task.ReviewAudit[0].GrantID != st.relayConsent.ID {
		t.Fatal("inherited consent lost its human origin")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
}

func TestRelayParentConsentExpiresWithBindingThreadAndSession(t *testing.T) {
	f, a, source, gen := startConversationReview(t, true)
	t.Cleanup(func() { source.UnlockWithoutUpdate(gen) })
	r := f.request()
	st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(r.SessionKey)]
	st.approveAll = true
	f.a.grantMainConsent(st, &Message{SessionKey: r.SessionKey, UserID: "admin"}, "human")
	task := &relaytask.Task{Request: relaytask.Request{SourceProject: "a"}, SourceRoute: relaytask.Route{Session: r.SessionKey}}
	if id, _ := f.rm.inheritedMainConsent(task, a); id == "" {
		t.Fatal("missing parent consent")
	}
	source.SetAgentSessionID("new-thread", a.Name())
	if id, _ := f.rm.inheritedMainConsent(task, a); id != "" {
		t.Fatal("consent survived changed native thread")
	}
	source.SetAgentSessionID("original-supervisor-thread", a.Name())
	f.rm.mu.Lock()
	links := f.rm.live.Links[relaySourceKey("a", r.SessionKey)]
	link := links["b"]
	link.BindingID += "changed"
	links["b"] = link
	f.rm.mu.Unlock()
	if id, _ := f.rm.inheritedMainConsent(task, a); id != "" {
		t.Fatal("consent survived changed binding")
	}
}
