package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (rm *RelayManager) awaitHumanReview(ctx context.Context, t *relaytask.Task, j *relayReviewJob) relayVerdict {
	deny := relayVerdict{Decision: "deny"}
	r := j.request
	if _, _, err := rm.supervisor(t.TargetNode, r); err != nil {
		return deny
	}
	project := t.SourceRoute.Project
	if project == "" {
		project = t.SourceProject
	}
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil {
		return deny
	}
	p := e.platformForName(t.SourceRoute.Platform)
	reconstructor, ok := p.(ReplyContextReconstructor)
	if !ok {
		return deny
	}
	reply, err := reconstructor.ReconstructReplyCtx(t.SourceRoute.Session)
	if err != nil {
		return deny
	}
	if err := rm.tasks.Update(t.ID, func(s *relaytask.Task) error {
		if s.ReviewID != r.ID || s.Terminal() || s.StopRequested {
			return errors.New("relay: review closed")
		}
		s.ReviewState = "user"
		return nil
	}); err != nil {
		return deny
	}
	cb := NewCard().Title(e.i18n.T("relay_review_human"), "orange").Note(e.taskIdentity(t))
	cb.Note(r.Tool)
	if r.Input != "" {
		cb.Note(r.Input)
	}
	base := "cmd:/relay manage review " + t.ID + " " + r.ID + " "
	if len(r.Questions) == 0 {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_review_once"), base+"allow"))
	} else {
		var parts []string
		for _, q := range r.Questions {
			parts = append(parts, q.Question)
		}
		cb.Note(strings.Join(parts, "\n"))
		cb.Form(CardForm{ID: r.ID, Submit: PrimaryBtn(e.i18n.T("relay_mode_answer"), base+"answer"), Cancel: DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home"), Fields: []CardFormField{{Name: "reply", Label: e.i18n.T("relay_review_reply"), Required: true}}})
	}
	cb.ButtonsEqual(DangerBtn(e.i18n.T("relay_decision_deny"), base+"deny"))
	if _, cards := p.(CardSender); !cards {
		if len(r.Questions) == 0 {
			cb.Note(strings.TrimPrefix(base, "cmd:") + "allow")
		}
		cb.Note(strings.TrimPrefix(base, "cmd:") + "deny")
	}
	e.sendWithCard(p, reply, cb.Build())
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case v := <-j.human:
			return v
		case <-tick.C:
			if _, _, err := rm.supervisor(t.TargetNode, r); err != nil {
				return deny
			}
		case <-ctx.Done():
			return deny
		}
	}
}

func (rm *RelayManager) decideReview(owner relaypeer.Owner, args []string, form *CardFormSubmission) error {
	if len(args) != 3 {
		return errSteerStale
	}
	t, err := rm.QueryTask(owner.Project, owner.Session, args[0])
	if err != nil || t.SourceRoute.Platform != owner.Platform || t.SourceRoute.User != owner.User || t.ReviewID != args[1] || t.ReviewState != "user" || t.Terminal() || t.StopRequested || t.SourceRoute.SupervisorID != "" {
		return errSteerStale
	}
	rr := &rm.reviews
	rr.mu.Lock()
	defer rr.mu.Unlock()
	j := rr.jobs[args[1]]
	if j == nil || !reviewable(t, j.request) || j.request.Task != t.ID || j.verdict.Decision != "pending" || time.Now().After(j.deadline) {
		return errSteerStale
	}
	v := relayVerdict{Decision: args[2]}
	switch v.Decision {
	case "allow", "deny":
	case "answer":
		if form == nil || form.ID != j.request.ID || len(form.Values["reply"]) > 4096 {
			return errSteerStale
		}
		v.Answers = strings.Split(strings.TrimSpace(form.Values["reply"]), "\n")
	default:
		return errSteerStale
	}
	if !j.request.valid(v) {
		return errSteerStale
	}
	if _, _, err := rm.supervisor(t.TargetNode, j.request); err != nil {
		return err
	}
	if err := rm.tasks.Update(t.ID, func(s *relaytask.Task) error {
		if s.ReviewState != "user" || s.ReviewID != args[1] || s.Terminal() || s.StopRequested {
			return errSteerStale
		}
		s.ReviewState = "decided"
		return nil
	}); err != nil {
		return err
	}
	j.human <- v
	return nil
}
