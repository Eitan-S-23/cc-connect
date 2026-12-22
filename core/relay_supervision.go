package core

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const relayReviewTimeout = 4 * time.Minute

// The worker polls with the same immutable request. Only the supervisor keeps
// the arguments in memory. Durable receipts contain no command or answer text.
type relayReviews struct {
	mu       sync.Mutex
	jobs     map[string]*relayReviewJob
	sessions map[string]string // exact scope -> originating human review ID
	closed   bool
	wg       sync.WaitGroup
}

type relayReviewJob struct {
	request        relayReviewRequest
	verdict        relayVerdict
	deadline       time.Time
	human          chan relayVerdict
	sessionScope   string
	sessionGranted bool
	model          chan relayVerdict
	modelDelivered bool
	modelDecided   bool
	actor          string
	grantID        string
}

func (rr *relayReviews) close() {
	rr.mu.Lock()
	rr.closed = true
	rr.mu.Unlock()
	rr.wg.Wait()
}

func (rm *RelayManager) supervisor(node string, r relayReviewRequest) (*relaytask.Task, Agent, error) {
	t, err := rm.tasks.Get(r.Task)
	if err != nil || t.SourceNode != rm.tasks.Node || t.TargetNode != node || t.StopRequested || t.Terminal() || time.Now().After(t.Expires) || !rm.sourceStillBound(t) || rm.taskOperationAllowed(t, "submit") != nil {
		return nil, nil, errors.New("relay: inactive supervisor binding")
	}
	route := t.SourceRoute
	project := route.Project
	if project == "" {
		project = t.SourceProject
	}
	rm.mu.RLock()
	e := rm.engines[project]
	rm.mu.RUnlock()
	if e == nil || e.ctx.Err() != nil || e.relayCommandDisabled("relay", route.User) {
		return nil, nil, errors.New("relay: supervisor unavailable")
	}
	a, sm := e.sessionContextForKey(route.Session)
	if route.Conversation != "" {
		s := sm.FindByID(route.Conversation)
		if s == nil || sm.ActiveSessionID(route.Session) != route.Conversation || s.GetExplicitActivatedAt().UnixNano() != route.Activation || route.Thread != "" && s.GetAgentSessionID() != route.Thread {
			return nil, nil, errors.New("relay: supervisor conversation changed")
		}
		if w, ok := a.(interface{ GetWorkDir() string }); ok && w.GetWorkDir() != route.WorkDir {
			return nil, nil, errors.New("relay: supervisor workspace changed")
		}
	}
	if route.SupervisorID != "" {
		parent, err := rm.receivedTask(project, route.Session, route.SupervisorID)
		if err == nil && parent.State == relayWaitingChildren {
			_, err = rm.waitingSupervisor(t)
		} else if err == nil && (parent.State != "running" || parent.StopRequested) {
			err = errors.New("relay: parent task inactive")
		}
		if err != nil {
			return nil, nil, errors.New("relay: parent task inactive")
		}
	}
	if len(r.Questions) == 0 && (delegationMode(a) != RelayFullAccess || t.Ceiling != RelayFullAccess || t.Preset != "" && t.Preset != RelayFullAccess) {
		return nil, nil, errors.New("relay: action exceeds the supervisor's authority")
	}
	return t, a, nil
}

func reviewable(t *relaytask.Task, r relayReviewRequest) bool {
	return t.State == "running" || t.State == relayWaitingChildren && r.Depth > 0
}

func (rm *RelayManager) pollReview(node string, r relayReviewRequest) (relayVerdict, error) {
	encoded, err := json.Marshal(r)
	if !validProviderSyncID(r.ID) || r.Depth < 0 || r.Depth >= 6 || err != nil || len(encoded) > 8192 || r.Tool == "" || len(r.Tool) > 100 || (len(r.Questions) > 0) != (r.Tool == "AskUserQuestion") || sensitiveReview.Match(encoded) {
		return relayVerdict{}, errors.New("relay: invalid review")
	}
	t, a, err := rm.supervisor(node, r)
	if err != nil {
		return relayVerdict{}, err
	}
	if t.State == "submitting" || t.State == "accepted" {
		return relayVerdict{Decision: "pending"}, nil
	}
	if !reviewable(t, r) {
		return relayVerdict{}, errors.New("relay: worker inactive")
	}
	rr := &rm.reviews
	rr.mu.Lock()
	defer rr.mu.Unlock()
	if rr.closed {
		return relayVerdict{}, context.Canceled
	}
	// A previous approval may have committed while this poll waited for the lock.
	t, err = rm.tasks.Get(r.Task)
	if err != nil || t.StopRequested || !reviewable(t, r) {
		return relayVerdict{}, errors.New("relay: review no longer active")
	}
	if rr.jobs == nil {
		rr.jobs = make(map[string]*relayReviewJob)
	}
	for id, j := range rr.jobs {
		if time.Now().After(j.deadline) {
			delete(rr.jobs, id)
		}
	}
	if j := rr.jobs[r.ID]; j != nil {
		if bindingValueSnapshot(j.request) != bindingValueSnapshot(r) {
			return relayVerdict{}, errors.New("relay: changed review request")
		}
		return j.verdict, nil
	}
	if len(rr.jobs) >= 256 || len(t.ReviewLog) >= 64 || t.ReviewID != "" {
		return relayVerdict{}, errors.New("relay: review busy or exhausted")
	}
	for _, record := range t.ReviewLog {
		if strings.HasPrefix(record, r.ID+" ") {
			return relayVerdict{}, errors.New("relay: expired review")
		}
	}
	job := &relayReviewJob{request: r, verdict: relayVerdict{Decision: "pending"}, deadline: time.Now().Add(relayReviewTimeout), human: make(chan relayVerdict, 1), model: make(chan relayVerdict, 1)}
	job.sessionScope = rm.reviewSessionScope(t, a)
	job.grantID = rr.sessions[job.sessionScope]
	sessionApproved := len(r.Questions) == 0 && job.sessionScope != "" && job.grantID != ""
	reuse := false
	if r.Depth == 0 && len(r.Questions) == 0 && relayToolReviewAutomatic(a) {
		for _, prev := range rr.jobs {
			if prev.request.Task == r.Task && prev.request.Depth == 0 && prev.request.Tool == r.Tool && prev.request.Input == r.Input && prev.verdict.Decision == "repeat" {
				reuse = true
				job.grantID = prev.request.ID
				break
			}
		}
	}
	if err := rm.tasks.Update(t.ID, func(v *relaytask.Task) error {
		if !reviewable(v, r) || v.StopRequested || v.ReviewID != "" {
			return errors.New("relay: task changed")
		}
		v.ReviewID, v.ReviewState = r.ID, "agent"
		return nil
	}); err != nil {
		return relayVerdict{}, err
	}
	rr.jobs[r.ID] = job
	rr.wg.Add(1)
	if relayReviewsInConversation(a) {
		// A synchronous native relay command must return its pending receipt
		// before the same main model can consume the child's review supplement.
		rm.tasksMu.Lock()
		turn := rm.turns[t.ID]
		rm.tasksMu.Unlock()
		if turn != nil {
			select {
			case turn.question <- struct{}{}:
			default:
			}
		}
	}
	go rm.runReview(t, a, job, reuse, sessionApproved)
	rm.wakeTasks()
	return job.verdict, nil
}

func (rm *RelayManager) runReview(t *relaytask.Task, a Agent, j *relayReviewJob, reuse, sessionApproved bool) {
	defer rm.reviews.wg.Done()
	ctx, cancel := context.WithDeadline(rm.taskCtx, j.deadline)
	defer cancel()
	r := j.request
	v := relayVerdict{Decision: "allow"}
	actor := "isolated-reviewer"
	mainConsent, mainScope := "", ""
	var sourceConsent *relaytask.ToolConsent
	if len(r.Questions) == 0 && !sessionApproved {
		mainConsent, mainScope = rm.inheritedMainConsent(t, a)
		if mainConsent == "" {
			sourceConsent = rm.inheritedTaskToolConsent(t, 0)
		}
	}
	if sessionApproved || mainConsent != "" {
		actor = "user-session"
	} else if reuse {
		actor = "task-repeat"
	}
	if sourceConsent != nil {
		actor = sourceConsent.Actor
		j.grantID = sourceConsent.ID
	}
	automatic := len(r.Questions) == 0 && !sessionApproved
	if mainConsent != "" || sourceConsent != nil {
		automatic = false
	} else if automatic && !relayToolReviewAutomatic(a) {
		v = relayVerdict{Decision: "escalate"}
		automatic = false
	} else if !reuse && !sessionApproved {
		if relayReviewsInConversation(a) {
			actor = "main-agent"
			v = rm.awaitConversationReview(ctx, t, j)
		} else {
			v = reviewWithAgent(ctx, a, t.Message, r)
		}
	}
	if v.Decision == "escalate" && ctx.Err() == nil {
		automatic = false
		if id := t.SourceRoute.SupervisorID; id != "" {
			actor = "upstream-supervisor"
			rm.tasksMu.Lock()
			parent := rm.turns[id]
			rm.tasksMu.Unlock()
			v = relayVerdict{Decision: "deny"}
			if saved, err := rm.waitingSupervisor(t); err == nil {
				parent = &relayTurn{rm: rm, id: saved.ID, request: saved.Request, authorize: func() error { _, e := rm.waitingSupervisor(t); return e }}
			}
			if parent != nil {
				next := r
				next.ID = relaytask.NewID()
				next.Task = id
				next.Depth++
				j.grantID = next.ID
				v = parent.obtainReview(ctx, next)
			}
		} else {
			actor = "user"
			v = rm.awaitHumanReview(ctx, t, j)
		}
	}
	if _, _, err := rm.supervisor(t.TargetNode, r); err != nil || !r.valid(v) || v.Decision == "escalate" || ctx.Err() != nil || automatic && !relayToolReviewAutomatic(a) {
		v = relayVerdict{Decision: "deny"}
		actor = "policy"
		if ctx.Err() != nil {
			actor = "timeout"
		}
	}
	rm.reviews.mu.Lock()
	defer rm.reviews.mu.Unlock()
	if (sessionApproved || j.sessionGranted) && rm.reviewSessionScope(t, a) != j.sessionScope {
		v = relayVerdict{Decision: "deny"}
		actor = "policy"
	}
	if mainConsent != "" {
		consent, scope := rm.inheritedMainConsent(t, a)
		if consent != mainConsent || scope != mainScope {
			v, actor = relayVerdict{Decision: "deny"}, "policy"
		}
		j.grantID = mainConsent
	}
	if sourceConsent != nil {
		current := rm.inheritedTaskToolConsent(t, 0)
		if current == nil || *current != *sourceConsent {
			v, actor = relayVerdict{Decision: "deny"}, "policy"
		}
	}
	if err := rm.tasks.Update(t.ID, func(s *relaytask.Task) error {
		if s.ReviewID != r.ID {
			return errors.New("relay: stale review")
		}
		if s.Terminal() || s.StopRequested {
			v = relayVerdict{Decision: "deny"}
			actor = "policy"
		}
		s.ReviewID, s.ReviewState = "", ""
		decision := v.Decision
		if j.sessionGranted && decision == "allow" {
			decision = "allow-session"
			j.grantID = r.ID
		}
		s.ReviewLog = append(s.ReviewLog, r.ID+" "+decision+" "+time.Now().UTC().Format(time.RFC3339))
		actorID := t.SourceProject
		if actor == "user" || actor == "user-session" {
			actorID = t.SourceRoute.User
		}
		record := relaytask.ReviewRecord{ID: r.ID, Decision: decision, Actor: actor,
			ActorID: actorID, Node: rm.tasks.Node,
			Project: t.SourceProject, Conversation: t.SourceRoute.Conversation,
			GrantID: j.grantID, Tool: r.Tool, Time: time.Now().UTC()}
		if sourceConsent != nil {
			record.GrantProject, record.GrantConversation, record.GrantMode = sourceConsent.Project, sourceConsent.Conversation, sourceConsent.Mode
			if actor == "source-mode" {
				record.ActorID = sourceConsent.Project
			}
		}
		s.ReviewAudit = append(s.ReviewAudit, record)
		return nil
	}); err != nil {
		v = relayVerdict{Decision: "deny"}
		actor = "policy"
	}
	if j.sessionGranted && v.Decision == "allow" {
		if rm.reviews.sessions == nil || len(rm.reviews.sessions) >= 256 {
			rm.reviews.sessions = make(map[string]string)
		}
		rm.reviews.sessions[j.sessionScope] = r.ID
	}
	j.verdict = v
	j.actor = actor
	slog.Info("relay: supervisor decision", "task", t.ID, "review", r.ID, "decision", v.Decision,
		"actor", actor, "reviewer_project", t.SourceProject, "conversation", t.SourceRoute.Conversation, "grant", j.grantID)
	if sourceConsent != nil {
		slog.Info("relay: inherited tool consent", "task", t.ID, "review", r.ID,
			"actor", actor, "grant", sourceConsent.ID, "grant_project", sourceConsent.Project,
			"grant_conversation", sourceConsent.Conversation, "grant_mode", sourceConsent.Mode)
	}
	rm.wakeTasks()
}

func (t *relayTurn) obtainReview(ctx context.Context, r relayReviewRequest) relayVerdict {
	denied := relayVerdict{Decision: "deny", Reason: "Relay review not authorized or expired"}
	tick := time.NewTicker(750 * time.Millisecond)
	defer tick.Stop()
	for {
		if !t.active() || t.authorize != nil && t.authorize() != nil || ctx.Err() != nil {
			return denied
		}
		var v relayVerdict
		var err error
		if t.request.SourceNode == t.rm.tasks.Node {
			v, err = t.rm.pollReview(t.rm.tasks.Node, r)
		} else {
			err = t.rm.peers.Call(ctx, t.request.SourceNode, "task_review", r, &v)
		}
		if err != nil {
			return denied
		}
		if v.Decision != "pending" {
			if !r.valid(v) || !t.active() || t.authorize != nil && t.authorize() != nil {
				return denied
			}
			return v
		}
		select {
		case <-ctx.Done():
			return denied
		case <-tick.C:
		}
	}
}

// Async questions must never be delivered as a new message to a later turn.
func (t *relayTurn) reviewAsyncQuestion(ctx context.Context, as AgentSession, ev Event) {
	sender, ok := as.(UserInputSteerer)
	if !ok || ev.RequestID == "" || len(ev.Questions) == 0 || !t.active() {
		return
	}
	t.mu.Lock()
	if t.asyncReviewIDs == nil {
		t.asyncReviewIDs = make(map[string]bool)
	}
	if t.asyncReviewIDs[ev.RequestID] || len(t.asyncReviewIDs) >= 32 {
		t.mu.Unlock()
		return
	}
	t.asyncReviewIDs[ev.RequestID] = true
	t.mu.Unlock()
	ev.ToolName = "AskUserQuestion"
	go func() {
		r, ok := workerReviewRequest(t.id, ev)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, relayReviewTimeout)
		defer cancel()
		v := t.obtainReview(ctx, r)
		if v.Decision != "answer" || ctx.Err() != nil || !t.active() {
			return
		}
		var parts []string
		for i, answer := range v.Answers {
			parts = append(parts, r.Questions[i].Question+": "+answer)
		}
		if sent, err := sender.SteerUserInput(strings.Join(parts, "\n")); err != nil || !sent {
			slog.Warn("relay: async reply not delivered to active turn", "task", t.id)
		}
	}()
}

func (t *relayTurn) reviewPermission(ctx context.Context, ev Event) PermissionResult {
	result := PermissionResult{Behavior: "deny", Message: "Outside delegated permissions"}
	if t.boundary != RelayFullAccess && len(ev.Questions) == 0 || ev.RequestID == "" || !t.active() {
		return result
	}
	r, ok := workerReviewRequest(t.id, ev)
	if !ok {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, relayReviewTimeout)
	defer cancel()
	v := t.obtainReview(ctx, r)
	if !t.active() || ctx.Err() != nil || t.authorize != nil && t.authorize() != nil {
		return result
	}
	switch v.Decision {
	case "allow", "repeat":
		result = PermissionResult{Behavior: "allow", UpdatedInput: ev.ToolInputRaw}
	case "answer":
		if len(ev.Questions) == 0 {
			// Supply the answer in the declined tool response. No shell runs.
			result.Message = "Relay answered directly. Do not retry the command. Answer: " + v.Answers[0]
		} else {
			values := map[int]string{}
			for i, x := range v.Answers {
				values[i] = x
			}
			result = PermissionResult{Behavior: "allow", UpdatedInput: buildAskQuestionResponse(ev.ToolInputRaw, ev.Questions, values)}
		}
	case "deny":
		result.Message = v.Reason
	}
	return result
}
