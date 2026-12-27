package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type defaultReviewSupervisor struct{ *supervisorFixture }

func (*defaultReviewSupervisor) GetMode() string                { return "default" }
func (*defaultReviewSupervisor) RelayToolReviewAutomatic() bool { return true }

func TestRelayDefaultSupervisorReviewsBeforeEscalating(t *testing.T) {
	f := newLiveFixture(t)
	a := &defaultReviewSupervisor{newSupervisor(f.a)}
	f.a.agent = a
	f.setup()
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go version")
	a.respond(t, "go version", `{"Decision":"allow"}`)
	awaitDecision(t, f.as, "allow")
	if strings.Contains(strings.Join(f.pa.getSent(), " "), "Supervisor requests") {
		t.Fatal("authorized request bypassed supervisor review")
	}
	f.as.events <- reviewTool("go env")
	a.respond(t, "go env", `{"Decision":"escalate"}`)
	task := waitHumanReview(t, f)
	if err := f.rm.decideReview(followupOwner(f), []string{task.ID, task.ReviewID, "deny"}, nil); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "deny")
	if a.GetMode() != "default" {
		t.Fatal("supervision changed native permission mode")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "reviewed"}
	liveAwaitResult(t, done)
}

func waitHumanReview(t *testing.T, f *liveFixture) *relaytask.Task {
	t.Helper()
	task := waitTask(t, f)
	liveWait(t, func() bool {
		var err error
		task, err = f.rm.tasks.Get(task.ID)
		return err == nil && task.ReviewState == "user"
	})
	return task
}

func TestRelayHumanReviewSessionAuthorizationIsScoped(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.a.sessions.GetOrCreateActive(f.request().SessionKey)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go version")
	task := waitHumanReview(t, f)
	liveWait(t, func() bool {
		return strings.Contains(strings.Join(f.pa.getSent(), " "), f.a.i18n.T("relay_review_session"))
	})
	args := []string{task.ID, task.ReviewID, "session"}
	wrong := followupOwner(f)
	wrong.User = "guest"
	if f.rm.decideReview(wrong, args, nil) == nil {
		t.Fatal("another actor granted session approval")
	}
	if err := f.rm.decideReview(followupOwner(f), args, nil); err != nil {
		t.Fatal("session approval unavailable", err)
	}
	awaitDecision(t, f.as, "allow")
	if f.rm.decideReview(followupOwner(f), args, nil) == nil {
		t.Fatal("session approval replayed")
	}
	f.as.events <- reviewTool("go env")
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventPermissionRequest, RequestID: "question", ToolName: "AskUserQuestion", Questions: []UserQuestion{{Question: "which branch?"}}, ToolInputRaw: map[string]any{}}
	task = waitHumanReview(t, f)
	if f.rm.decideReview(followupOwner(f), []string{task.ID, task.ReviewID, "session"}, nil) == nil {
		t.Fatal("session tool approval answered a user question")
	}
	if err := f.rm.decideReview(followupOwner(f), []string{task.ID, task.ReviewID, "deny"}, nil); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "deny")
	before := f.rm.reviewSessionScope(task, f.a.agent)
	if before == "" {
		t.Fatal("session scope missing")
	}
	other := *task
	other.BindingID += "changed"
	if before == f.rm.reviewSessionScope(&other, f.a.agent) {
		t.Fatal("approval leaked to a changed binding")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "first done"}
	liveAwaitResult(t, done)
	liveWait(t, func() bool { return !f.b.relayActivity.isReserved() })
	done = f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go list")
	awaitDecision(t, f.as, "allow")
	targetSession := f.b.sessions.GetOrCreateActive(task.TargetRoute.Session)
	targetSession.SetAgentSessionID("different-native-thread", f.b.agent.Name())
	if before == f.rm.reviewSessionScope(task, f.a.agent) {
		t.Fatal("approval leaked to another native worker conversation")
	}
	f.a.sessions.NewSession(f.request().SessionKey, "new")
	if before == f.rm.reviewSessionScope(task, f.a.agent) {
		t.Fatal("approval survived a new supervisor conversation")
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}

type relayReviewAttentionPlatform struct {
	*liveTestPlatform
	notifications chan attentionCall
}

func (p *relayReviewAttentionPlatform) NotifyAttention(_ context.Context, reply any, user, name, text string) error {
	p.notifications <- attentionCall{replyCtx: reply, userID: user, userName: name, text: text}
	return nil
}

func TestRelayHumanReviewEscalationMentionsOriginalAdministrator(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	p := &relayReviewAttentionPlatform{f.pa, make(chan attentionCall, 4)}
	f.a.platforms[0] = p
	f.a.platformReady[p] = true
	f.a.SetAttentionNotify(AttentionNotifyCfg{Enabled: true, OnPermission: true, MentionUser: true})
	done := f.send()
	liveAwaitPrompt(t, f.as)
	f.as.events <- reviewTool("go version")
	task := waitHumanReview(t, f)
	var notice attentionCall
	select {
	case notice = <-p.notifications:
	case <-time.After(5 * time.Second):
		t.Fatal("approval escalation did not mention the original administrator")
	}
	if notice.userID != "admin" || notice.replyCtx.(liveTestContext).key != f.request().SessionKey || notice.text != f.a.i18n.T("relay_review_attention") {
		t.Fatal("approval alert did not mention the original administrator")
	}
	if strings.Contains(notice.text, "go version") {
		t.Fatal("notification copied private tool arguments")
	}
	if err := f.rm.decideReview(followupOwner(f), []string{task.ID, task.ReviewID, "allow"}, nil); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "allow")
	f.as.events <- Event{Type: EventResult, Done: true, Content: "done"}
	liveAwaitResult(t, done)
}
