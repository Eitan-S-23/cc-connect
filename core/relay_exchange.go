package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayAnswer struct{ ID, Answer string }

func (rm *RelayManager) exchange(ctx context.Context, op, from, key, id, ref, text string) (any, error) {
	if len(text) > 4096 || op != "answer-status" && op != "stop-tree" && strings.TrimSpace(text) == "" {
		return nil, errors.New("relay: message required, maximum 4096 bytes")
	}
	if op == "ask" || op == "answer-status" {
		t, err := rm.receivedTask(from, key, id)
		if err != nil {
			return nil, err
		}
		if t.State != "running" || t.StopRequested {
			return nil, errors.New("relay: task no longer running")
		}
		if op == "answer-status" {
			if ref == "" || t.QuestionID != ref {
				return nil, errors.New("relay: question changed")
			}
			return relayAnswer{ref, t.Answer}, nil
		}
		return rm.askSource(t, text)
	}
	t, err := rm.ownedTask(from, key, id)
	if err != nil {
		return nil, err
	}
	if op == "stop-tree" {
		stopped, err := rm.stopTree(t)
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": stopped.ID, "state": stopped.State}, nil
	}
	if !rm.sourceStillBound(t) || rm.taskOperationAllowed(t, "submit") != nil {
		return nil, errors.New("relay: binding no longer permits collaboration")
	}
	if op == "reassign" {
		return rm.reassignTask(ctx, t, RelayRequest{From: from, SessionKey: key, To: ref, Async: true, Message: text})
	}
	if op != "answer" && op != "steer" || t.Terminal() || t.StopRequested {
		return nil, errors.New("relay: inactive task")
	}
	if t.TargetNode == rm.tasks.Node {
		return rm.sendToWorker(op, id, ref, text)
	}
	call, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var result string
	err = rm.peers.Call(call, t.TargetNode, op, relayWireRequest{ID: id, Source: t.SourceProject, Target: t.TargetProject, Query: ref, Data: []byte(text)}, &result)
	return result, err
}

func canReassign(t *relaytask.Task) bool {
	return !t.Reassigned && !t.StopRequested && (t.State == "failed_before_exec" || t.State == "rejected" || t.State == "interrupted")
}

func (rm *RelayManager) reassignTask(ctx context.Context, t *relaytask.Task, req RelayRequest) (*RelayResponse, error) {
	ref, id := req.To, t.ID
	if ref == "" || !canReassign(t) {
		return nil, errors.New("relay: only confirmed failed attempts can be reassigned")
	}
	if ref == t.TargetProject && t.TargetNode == rm.tasks.Node {
		return nil, errors.New("relay: select a different worker")
	}
	if err := rm.tasks.Update(id, func(v *relaytask.Task) error {
		if v.Reassigned || v.StopRequested || v.State != t.State {
			return errors.New("relay: attempt already reassigned or changed")
		}
		v.Reassigned = true
		v.ResumePending = false
		return nil
	}); err != nil {
		return nil, err
	}
	req.parentTask = id
	req.Message = fmt.Sprintf("Follow-up to %s. Verify existing changes before acting.\n%s", id, req.Message)
	result, err := rm.Send(ctx, req)
	if err != nil && result == nil && rm.HasEngine(ref) {
		// Local admission rejection is conclusive. A remote failure may
		// follow delivery, so never clear its guard on a transport error.
		if saveErr := rm.tasks.Update(id, func(v *relaytask.Task) error { v.Reassigned = false; return nil }); saveErr != nil {
			return nil, saveErr
		}
	}
	return result, err
}

func (rm *RelayManager) askSource(t *relaytask.Task, text string) (relayAnswer, error) {
	rm.tasksMu.Lock()
	turn := rm.turns[t.ID]
	rm.tasksMu.Unlock()
	if turn == nil || !turn.active() || !rm.LiveEnabled() {
		return relayAnswer{}, errors.New("relay: no active worker")
	}
	if t.SourceNode == rm.tasks.Node && (!rm.sourceStillBound(t) || t.SourceRoute.Conversation == "") {
		return relayAnswer{}, errors.New("relay: no active source conversation")
	}
	q := relaytask.NewID()
	err := rm.tasks.Update(t.ID, func(v *relaytask.Task) error {
		if v.State != "running" || v.StopRequested || v.Question != "" || v.Questions >= 5 {
			return errors.New("relay: task closed, question pending or question limit reached")
		}
		v.Questions++
		v.QuestionID, v.Question, v.Answer = q, text, ""
		return nil
	})
	if err != nil {
		return relayAnswer{}, err
	}
	select {
	case turn.question <- struct{}{}:
	default:
	}
	rm.wakeTasks()
	return relayAnswer{ID: q}, nil
}

// Never interpret a worker answer as an approval or a new user command.
func (rm *RelayManager) sendToWorker(op, id, ref, text string) (string, error) {
	if !rm.LiveEnabled() || strings.TrimSpace(text) == "" || len(text) > 4096 {
		return "", errors.New("relay: invalid exchange")
	}
	rm.tasksMu.Lock()
	turn := rm.turns[id]
	rm.tasksMu.Unlock()
	if turn == nil || !turn.active() {
		return "", errors.New("relay: no active worker")
	}
	if turn.authorize != nil {
		if err := turn.authorize(); err != nil {
			return "", err
		}
	}
	if op == "answer" {
		err := rm.tasks.Update(id, func(t *relaytask.Task) error {
			if t.State != "running" || t.Question == "" || t.QuestionID != ref || t.StopRequested {
				return errors.New("relay: no matching open question")
			}
			t.Question, t.Answer = "", text
			return nil
		})
		return "answered", err
	}
	turn.mu.Lock()
	key, session, gen := turn.key, turn.session, turn.lockGen
	turn.mu.Unlock()
	e := turn.engine
	e.interactiveMu.Lock()
	st := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if st == nil || session == nil || !session.ownsTurn(gen) {
		return "", errors.New("relay: worker changed")
	}
	st.mu.Lock()
	steer, ok := st.agentSession.(UserInputSteerer)
	ready := st.activeRelayTurn == turn && !turn.reviewing.Load() && !st.stopped && !st.compacting && st.pending == nil && st.pendingUserInput == nil
	st.mu.Unlock()
	if ref == "card-v1" && op == "steer" {
		task, err := rm.tasks.Get(id)
		if err != nil || task.State != "running" || task.StopRequested {
			return "", errors.New("relay: inactive task")
		}
		if task.Question != "" || task.ReviewID != "" {
			return "waiting", nil
		}
		if !ready {
			return "waiting", nil
		}
		if !ok {
			return "unsupported", nil
		}
	}
	if !ok || !ready {
		return "", errors.New("relay: worker does not support live input or is waiting for the user")
	}
	sent, err := steer.SteerUserInput(text)
	if err != nil || !sent {
		return "", errors.New("relay: live input not confirmed")
	}
	return "sent", nil
}

func (rm *RelayManager) stopTree(t *relaytask.Task) (*relaytask.Task, error) {
	if err := rm.taskOperationAllowed(t, "stop"); err != nil {
		return nil, err
	}
	from := t.SourceRoute.Project
	if from == "" {
		from = t.SourceProject
	}
	if err := rm.tasks.Update(t.ID, func(s *relaytask.Task) error {
		// A parallel sibling may already have delivered a successful result.
		// Cancel its queued work without invalidating that receipt.
		if s.State == "completed" {
			s.FollowupsStopped = true
		} else {
			s.StopRequested = true
		}
		s.ResumePending = false
		return nil
	}); err != nil {
		return nil, err
	}
	if t.TargetNode != rm.tasks.Node {
		if err := rm.ensurePeers(); err != nil {
			return nil, err
		}
		var out relayWireResult
		ctx, cancel := context.WithTimeout(rm.taskCtx, 12*time.Second)
		defer cancel()
		if err := rm.peers.Call(ctx, t.TargetNode, "stop", relayWireRequest{Source: t.SourceProject, Target: t.TargetProject, ID: t.ID, Query: "cascade"}, &out); err != nil {
			return nil, err
		}
		if err := rm.receiveRemoteResult(out); err != nil {
			return nil, err
		}
		return rm.tasks.Get(t.ID)
	}
	stopped, err := rm.StopTask(from, t.SourceRoute.Session, t.ID)
	if err == nil {
		rm.stopDescendants(t.ID)
	}
	return stopped, err
}

func (rm *RelayManager) stopDescendants(id string) {
	tasks, err := rm.tasks.List()
	if err != nil {
		slog.Warn("relay: cannot list descendants")
		return
	}
	for _, t := range tasks {
		if t.SourceNode != rm.tasks.Node || t.SourceRoute.ParentID != id {
			continue
		}
		owned, err := rm.ownedTask(t.SourceRoute.Project, t.SourceRoute.Session, t.ID)
		if err == nil {
			_, err = rm.stopTree(owned)
		}
		if err != nil {
			slog.Warn("relay: child stop unconfirmed", "task", t.ID)
		}
	}
}
