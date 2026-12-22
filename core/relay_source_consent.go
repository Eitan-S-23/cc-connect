package core

import (
	"errors"
	"slices"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// RelayUnattendedToolConsent distinguishes explicit native YOLO consent from a
// full delegation ceiling that still requires the original main to review tools.
type RelayUnattendedToolConsent interface {
	RelayUnattendedToolConsent() bool
}

func (rm *RelayManager) captureTaskToolConsent(id string) error {
	t, err := rm.tasks.Get(id)
	if err != nil || t.SourceNode != rm.tasks.Node {
		return err
	}
	if t.DispatchStarted || t.State != "allocated" && t.State != "accepted" {
		return errors.New("relay: tool consent must be captured before execution")
	}
	grant := rm.currentTaskToolConsent(t, 0)
	if grant == nil {
		return nil
	}
	return rm.tasks.Update(id, func(task *relaytask.Task) error {
		if task.DispatchStarted || task.State != t.State || task.StopRequested || task.ToolConsent != nil {
			return errors.New("relay: tool consent capture is no longer active")
		}
		task.ToolConsent = grant
		return nil
	})
}

func (rm *RelayManager) inheritedTaskToolConsent(t *relaytask.Task, depth int) *relaytask.ToolConsent {
	fresh, err := rm.tasks.Get(t.ID)
	if err != nil || fresh.ToolConsent == nil {
		return nil
	}
	t = fresh
	current := rm.currentTaskToolConsent(t, depth)
	if current == nil || *current != *t.ToolConsent {
		return nil
	}
	return current
}

func (rm *RelayManager) currentTaskToolConsent(t *relaytask.Task, depth int) *relaytask.ToolConsent {
	if depth >= 6 || t.SourceRoute.Conversation == "" || t.SourceRoute.Thread == "" {
		return nil
	}
	fresh, a, err := rm.supervisor(t.TargetNode, relayReviewRequest{Task: t.ID, Tool: "ToolConsent"})
	if err != nil || !relayToolReviewAutomatic(a) || fresh.TargetNode == rm.tasks.Node && fresh.ExecutionBoundary != RelayFullAccess {
		return nil
	}
	t = fresh
	rm.mu.RLock()
	e := rm.engines[t.SourceProject]
	rm.mu.RUnlock()
	if e == nil {
		return nil
	}
	grant := &relaytask.ToolConsent{}
	origin := ""
	if parentID := t.SourceRoute.SupervisorID; parentID != "" {
		// A daily YOLO preference on an intermediate worker cannot enlarge its
		// parent's authority. Inherit only through this exact registered child.
		parent, err := rm.receivedTask(t.SourceProject, t.SourceRoute.Session, parentID)
		if err != nil || !slices.Contains(parent.Children, t.ID) {
			return nil
		}
		inherited := rm.inheritedTaskToolConsent(parent, depth+1)
		if inherited == nil {
			return nil
		}
		*grant, origin = *inherited, inherited.Scope
	} else if policy, ok := a.(RelayUnattendedToolConsent); ok && policy.RelayUnattendedToolConsent() {
		origin = e.mainConsentScope(t.SourceRoute.Session)
		grant.ID, grant.Actor = t.ID, "source-mode"
		grant.Project, grant.Conversation = t.SourceProject, t.SourceRoute.Conversation
		if mode, ok := a.(interface{ GetMode() string }); ok {
			grant.Mode = mode.GetMode()
		}
	} else {
		grant.ID, origin = rm.inheritedMainConsent(fresh, a)
		grant.Actor, grant.Project, grant.Conversation = "user-session", t.SourceProject, t.SourceRoute.Conversation
	}
	scope := rm.reviewSessionScope(fresh, a)
	if grant.ID == "" || origin == "" || scope == "" {
		return nil
	}
	grant.Scope = bindingValueSnapshot(struct{ Task, Review, Origin, Process string }{t.ID, scope, origin, rm.tasks.Generation})
	return grant
}
