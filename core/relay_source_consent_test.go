package core

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type sourceConsentSupervisor struct {
	*conversationReviewSupervisor
	unattended atomic.Bool
	work       atomic.Value
}

func (a *sourceConsentSupervisor) RelayUnattendedToolConsent() bool { return a.unattended.Load() }
func (a *sourceConsentSupervisor) GetMode() string {
	if a.unattended.Load() {
		return "yolo"
	}
	return "default"
}

func (a *sourceConsentSupervisor) GetWorkDir() string {
	if value := a.work.Load(); value != nil {
		return value.(string)
	}
	return "."
}

func startSourceConsentTask(t *testing.T) (*liveFixture, *sourceConsentSupervisor, *relaytask.Task) {
	return startSourceConsentTaskWithGrant(t, true)
}

func startSourceConsentTaskWithGrant(t *testing.T, unattended bool) (*liveFixture, *sourceConsentSupervisor, *relaytask.Task) {
	t.Helper()
	return startSourceConsentTaskConfigured(t, unattended, nil)
}

func startSourceConsentTaskConfigured(t *testing.T, unattended bool, configure func(*liveFixture)) (*liveFixture, *sourceConsentSupervisor, *relaytask.Task) {
	t.Helper()
	f, original, source, gen := startConversationReview(t, true)
	t.Cleanup(func() { source.UnlockWithoutUpdate(gen) })
	a := &sourceConsentSupervisor{conversationReviewSupervisor: original}
	a.unattended.Store(unattended)
	f.a.agent = a
	if !unattended {
		st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(f.request().SessionKey)]
		st.approveAll = true
		f.a.grantMainConsent(st, &Message{SessionKey: f.request().SessionKey, UserID: "admin"}, "explicit-native-session-consent")
	}
	target := f.b.sessions.GetOrCreateActive(chainKey)
	target.SetAgentSessionID("original-supervisor-thread", f.agent.Name())
	f.agent.override = &conversationReviewSession{f.as}
	if configure != nil {
		configure(f)
	}
	r := f.request()
	r.Async = true
	response, err := f.rm.Send(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	task, err := f.rm.tasks.Get(response.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	return f, a, task
}

func TestRelaySourceModeConsentSkipsPerToolReviews(t *testing.T) {
	runSourceModeConsentJourney(t)
}

func runSourceModeConsentJourney(t *testing.T) {
	t.Helper()
	f, a, task := startSourceConsentTask(t)
	for _, command := range []string{"create task-lifecycle.txt", "write task-lifecycle.txt", "read task-lifecycle.txt", "remove task-lifecycle.txt"} {
		f.as.events <- reviewTool(command)
		awaitDecision(t, f.as, "allow")
	}
	saved, err := f.rm.tasks.Get(task.ID)
	if err != nil || len(saved.ReviewAudit) != 4 || saved.ToolConsent == nil {
		t.Fatal("source YOLO consent did not cover each tool", err)
	}
	for _, record := range saved.ReviewAudit {
		if record.Actor != "source-mode" || record.GrantID != task.ID || record.GrantProject != "a" || record.GrantConversation != task.SourceRoute.Conversation || record.GrantMode != "yolo" {
			t.Fatal("YOLO consent lost its original authority", record)
		}
	}
	st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(f.request().SessionKey)]
	if len(st.agentSession.(*steerCardWorker).inputs) != 0 || len(a.reviews) != 0 || st.approveAll || st.relayConsent.ID != "" {
		t.Fatal("YOLO inheritance requested model approval or fabricated human session consent")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "all fixture operations passed"}
	liveWait(t, func() bool {
		return strings.Contains(strings.Join(f.pb.getSent(), " "), "all fixture operations passed")
	})
}

func TestRelaySourceModeConsentNeverAnswersQuestions(t *testing.T) {
	f, a, task := startSourceConsentTask(t)
	f.as.events <- Event{Type: EventPermissionRequest, RequestID: "question", ToolName: "AskUserQuestion", Questions: []UserQuestion{{Question: "AMBER or COPPER?"}}, ToolInputRaw: map[string]any{}}
	st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(f.request().SessionKey)]
	select {
	case prompt := <-st.agentSession.(*steerCardWorker).inputs:
		if !strings.Contains(prompt, "AMBER or COPPER?") {
			t.Fatal("wrong native question")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("YOLO silently answered a question or lost its original supervisor")
	}
	if len(f.as.permissions) != 0 || len(a.reviews) != 0 {
		t.Fatal("question was answered without the original main")
	}
	saved, err := f.rm.tasks.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rm.modelReview("a", f.request().SessionKey, task.ID, saved.ReviewID, `{"Decision":"answer","Answers":["AMBER"]}`); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "question answered"}
}

func TestRelaySourceModeConsentRevokesWithOriginalAuthority(t *testing.T) {
	for _, change := range []string{"mode", "source-thread", "source-workdir", "target-thread", "binding", "ceiling", "preset", "boundary", "stop", "grant-scope"} {
		t.Run(change, func(t *testing.T) {
			f, a, task := startSourceConsentTask(t)
			if f.rm.inheritedTaskToolConsent(task, 0) == nil {
				t.Fatal("missing initial source consent")
			}
			switch change {
			case "mode":
				a.unattended.Store(false)
			case "source-thread":
				f.a.sessions.GetOrCreateActive(f.request().SessionKey).SetAgentSessionID("changed", a.Name())
			case "source-workdir":
				a.work.Store("changed")
			case "target-thread":
				f.b.sessions.GetOrCreateActive(chainKey).SetAgentSessionID("changed", f.agent.Name())
			case "binding":
				f.command(f.a, f.pa, "a-chat", "/bind -b")
			default:
				if err := f.rm.tasks.Update(task.ID, func(saved *relaytask.Task) error {
					switch change {
					case "ceiling":
						saved.Ceiling = RelayReadOnly
					case "preset":
						saved.Preset = RelayReadOnly
					case "boundary":
						saved.ExecutionBoundary = RelayReadOnly
					case "stop":
						saved.StopRequested = true
					case "grant-scope":
						saved.ToolConsent.Scope = "revoked"
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			fresh, err := f.rm.tasks.Get(task.ID)
			if err != nil || f.rm.inheritedTaskToolConsent(fresh, 0) != nil {
				t.Fatal("stale source consent survived " + change)
			}
			f.as.events <- Event{Type: EventResult, Done: true, Content: "revoked"}
		})
	}
}

func TestRelaySourceModeConsentCannotBypassSensitiveRequestFilter(t *testing.T) {
	f, a, task := startSourceConsentTask(t)
	f.as.events <- reviewTool("read api_key from credentials")
	awaitDecision(t, f.as, "deny")
	saved, err := f.rm.tasks.Get(task.ID)
	if err != nil || len(saved.ReviewAudit) != 0 || len(a.reviews) != 0 {
		t.Fatal("source consent bypassed the existing sensitive-input boundary", err)
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "sensitive operation denied"}
}

func TestRelaySourceModeConsentIntermediateYOLOCannotMintAuthority(t *testing.T) {
	f, _, parent := startSourceConsentTaskConfigured(t, true, func(f *liveFixture) {
		middle := &sourceConsentSupervisor{conversationReviewSupervisor: &conversationReviewSupervisor{newSupervisor(f.b)}}
		middle.unattended.Store(true)
		f.b.agent = middle
	})
	if err := f.rm.tasks.Update(parent.ID, func(saved *relaytask.Task) error {
		saved.ToolConsent = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	worker := &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 10), permissions: make(chan PermissionResult, 4)}
	agent := &liveTestAgent{session: worker, override: &conversationReviewSession{worker}}
	c := NewEngine("c", agent, []Platform{f.pb}, "", LangEnglish)
	c.SetAdminFrom("admin")
	c.SetRelayManager(f.rm)
	c.platformReady[f.pb] = true
	c.SetStreamPreviewCfg(StreamPreviewCfg{})
	f.rm.RegisterEngine("c", c)
	t.Cleanup(c.cancel)
	f.command(c, f.pb, "c-chat", "/bind here")
	f.command(f.b, f.pb, "b-chat", "/bind c")
	c.sessions.GetOrCreateActive("test:c-chat:admin").SetAgentSessionID("original-supervisor-thread", agent.Name())
	response, err := f.rm.Send(t.Context(), RelayRequest{From: "b", To: "c", SessionKey: chainKey, Async: true, Message: "no upstream consent"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, worker)
	child, err := f.rm.tasks.Get(response.TaskID)
	if err != nil || child.ToolConsent != nil || f.rm.inheritedTaskToolConsent(child, 0) != nil {
		t.Fatal("intermediate YOLO minted consent missing from its parent", err)
	}
	worker.events <- Event{Type: EventResult, Done: true, Content: "no authority minted"}
	chainAwait(t, f, child.ID, "completed")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "parent done"}
}

func TestRelaySourceModeConsentCannotBeAddedAfterDispatch(t *testing.T) {
	f, a, task := startSourceConsentTask(t)
	if err := f.rm.tasks.Update(task.ID, func(saved *relaytask.Task) error { saved.ToolConsent = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	fresh, _ := f.rm.tasks.Get(task.ID)
	if f.rm.inheritedTaskToolConsent(fresh, 0) != nil || !a.unattended.Load() {
		t.Fatal("a later YOLO selection retroactively created a grant")
	}
	if f.rm.captureTaskToolConsent(task.ID) == nil {
		t.Fatal("running task retroactively captured a new YOLO grant")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "not retroactive"}
}

func TestRelaySourceModeConsentCrossesDefaultChildWithoutReview(t *testing.T) {
	for _, mode := range []bool{true, false} {
		name := "user-session"
		if mode {
			name = "source-mode"
		}
		t.Run(name, func(t *testing.T) { runConsentAcrossDefaultChild(t, mode, name) })
	}
}

func runConsentAcrossDefaultChild(t *testing.T, unattended bool, actor string) {
	t.Helper()
	f, a, parent := startSourceConsentTaskWithGrant(t, unattended)
	worker := &liveTestSession{events: make(chan Event, 20), prompts: make(chan string, 10), permissions: make(chan PermissionResult, 4)}
	agent := &liveTestAgent{session: worker, override: &conversationReviewSession{worker}}
	c := NewEngine("c", agent, []Platform{f.pb}, "", LangEnglish)
	c.SetAdminFrom("admin")
	c.SetRelayManager(f.rm)
	c.platformReady[f.pb] = true
	c.SetStreamPreviewCfg(StreamPreviewCfg{})
	f.rm.RegisterEngine("c", c)
	t.Cleanup(c.cancel)
	f.command(c, f.pb, "c-chat", "/bind here")
	f.command(f.b, f.pb, "b-chat", "/bind c")
	c.sessions.GetOrCreateActive("test:c-chat:admin").SetAgentSessionID("original-supervisor-thread", agent.Name())
	// The middle agent is deliberately not a YOLO-consent implementation.
	if _, ok := any(f.agent).(RelayUnattendedToolConsent); ok {
		t.Fatal("middle fixture unexpectedly supplies its own grant")
	}
	response, err := f.rm.Send(t.Context(), RelayRequest{From: "b", To: "c", SessionKey: chainKey, Async: true, Message: "authorized descendant fixture"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, worker)
	worker.events <- reviewTool("read descendant fixture")
	awaitDecision(t, worker, "allow")
	child, err := f.rm.tasks.Get(response.TaskID)
	if err != nil || child.SourceRoute.SupervisorID != parent.ID || len(child.ReviewAudit) != 1 {
		t.Fatal("missing exact child provenance", err)
	}
	record := child.ReviewAudit[0]
	if record.Actor != actor || record.Project != "b" || record.GrantProject != "a" || record.GrantID != parent.ToolConsent.ID || len(a.reviews) != 0 {
		t.Fatal("descendant lost the original YOLO source", record)
	}
	if unattended {
		a.unattended.Store(false)
	} else {
		st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(f.request().SessionKey)]
		st.mu.Lock()
		st.approveAll = false
		st.mu.Unlock()
	}
	if f.rm.inheritedTaskToolConsent(child, 0) != nil {
		t.Fatal("descendant retained revoked upstream authority")
	}
	worker.events <- Event{Type: EventResult, Done: true, Content: "descendant done"}
	chainAwait(t, f, child.ID, "completed")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "parent done"}
}

func TestRelaySourceModeConsentRemoteUsesSourceProofOnly(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	a := &sourceConsentSupervisor{conversationReviewSupervisor: &conversationReviewSupervisor{newSupervisor(left.b)}}
	a.unattended.Store(true)
	left.b.agent = a
	left.b.sessions.GetOrCreateActive(chainKey).SetAgentSessionID("source-thread", a.Name())
	connectFixtures(t, left, right)
	response, err := left.rm.Send(t.Context(), RelayRequest{From: "b", To: "b@right", SessionKey: chainKey, Async: true, Message: "authorized remote fixture"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	right.as.events <- reviewTool("read remote fixture")
	awaitDecision(t, right.as, "allow")
	source, err := left.rm.tasks.Get(response.TaskID)
	if err != nil || source.ToolConsent == nil || len(source.ReviewAudit) != 1 || source.ReviewAudit[0].Actor != "source-mode" {
		t.Fatal("remote request lost source-only authority", err)
	}
	receiver, err := right.rm.tasks.Get(response.TaskID)
	if err != nil || receiver.ToolConsent != nil {
		t.Fatal("private tool-consent state was transmitted to a receiver", err)
	}
	right.as.events <- Event{Type: EventResult, Done: true, Content: "remote done"}
}
