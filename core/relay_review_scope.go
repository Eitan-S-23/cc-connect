package core

import "github.com/chenhg5/cc-connect/internal/relaytask"

// Grants live only in this daemon and pin both native conversations when local.
// Missing conversation identity must not become a chat-wide permission grant.
func (rm *RelayManager) reviewSessionScope(t *relaytask.Task, a Agent) string {
	route := t.SourceRoute
	project := route.Project
	if project == "" {
		project = t.SourceProject
	}
	route.Project = project
	rm.mu.RLock()
	source, target := rm.engines[project], rm.engines[t.TargetProject]
	rm.mu.RUnlock()
	if source == nil {
		return ""
	}
	snapshot := func(e *Engine, r relaytask.Route) (relaytask.Route, string, bool) {
		agent, sm := e.sessionContextForKey(r.Session)
		s := sm.FindByID(sm.ActiveSessionID(r.Session))
		if s == nil {
			return r, "", false
		}
		r.Conversation, r.Thread = s.ID, s.GetAgentSessionID()
		r.Activation = s.GetExplicitActivatedAt().UnixNano()
		r.ComposeID, r.ParentID, r.SupervisorID, r.Depth, r.QueueWake = "", "", "", 0, false
		if wd, ok := agent.(interface{ GetWorkDir() string }); ok {
			r.WorkDir = wd.GetWorkDir()
		}
		mode := ""
		if policy, ok := agent.(interface{ GetMode() string }); ok {
			mode = policy.GetMode()
		}
		return r, mode, true
	}
	src, sourceMode, ok := snapshot(source, route)
	if !ok {
		return ""
	}
	dst, targetMode, remoteTask := t.TargetRoute, "", ""
	dst.Project = t.TargetProject
	if t.TargetNode == rm.tasks.Node {
		if target == nil {
			return ""
		}
		dst, targetMode, ok = snapshot(target, dst)
		if !ok {
			return ""
		}
	} else {
		// The source cannot inspect a peer's private conversation identity.
		remoteTask = t.ID
	}
	return bindingValueSnapshot(struct {
		Source, Target         relaytask.Route
		SourceMode, TargetMode string
		Ceiling, Preset        string
		Binding, Generation    string
		Inbox, Node, Project   string
		RemoteTask, Authority  string
	}{
		Source: src, Target: dst, SourceMode: sourceMode, TargetMode: targetMode,
		Ceiling: t.Ceiling, Preset: t.Preset, Binding: t.BindingID,
		Generation: t.Generation, Inbox: t.InboxGeneration,
		Node: t.TargetNode, Project: t.TargetProject, RemoteTask: remoteTask,
		Authority: delegationMode(a),
	})
}
