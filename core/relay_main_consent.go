package core

import (
	"log/slog"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayMainConsent struct {
	ID, Scope string
}

// Parent consent pins the native conversation, mode/workdir and the outgoing
// bindings already present when the human selected Allow All.
func (e *Engine) mainConsentScope(key string) string {
	rm := e.relayManager
	if rm == nil {
		return ""
	}
	a, sm := e.sessionContextForKey(key)
	if !relayToolReviewAutomatic(a) || delegationMode(a) != RelayFullAccess {
		return ""
	}
	s := sm.FindByID(sm.ActiveSessionID(key))
	if s == nil || s.GetAgentSessionID() == "" {
		return ""
	}
	r := relaytask.Route{Project: e.name, Session: key, Conversation: s.ID,
		Thread: s.GetAgentSessionID(), Activation: s.GetExplicitActivatedAt().UnixNano()}
	if work, ok := a.(interface{ GetWorkDir() string }); ok {
		r.WorkDir = work.GetWorkDir()
	}
	mode := ""
	if policy, ok := a.(interface{ GetMode() string }); ok {
		mode = policy.GetMode()
	}
	source := relaySourceKey(e.name, key)
	rm.mu.RLock()
	local := bindingValueSnapshot(rm.live.Links[source])
	rm.mu.RUnlock()
	rm.peersMu.Lock()
	remote := bindingValueSnapshot(rm.remote.Bindings[source])
	rm.peersMu.Unlock()
	return bindingValueSnapshot(struct {
		Route               relaytask.Route
		Mode, Local, Remote string
	}{r, mode, local, remote})
}

func (e *Engine) grantMainConsent(st *interactiveState, msg *Message, request string) {
	if msg.UserID == "" || !e.isAdmin(msg.UserID) {
		return
	}
	scope := e.mainConsentScope(msg.SessionKey)
	if scope == "" {
		return
	}
	grant := relayMainConsent{ID: relaytask.NewID(), Scope: scope}
	st.mu.Lock()
	st.relayConsent = grant
	st.mu.Unlock()
	slog.Info("relay: parent session consent", "grant", grant.ID, "request", request,
		"actor", "user", "project", e.name)
}

func (rm *RelayManager) inheritedMainConsent(t *relaytask.Task, a Agent) (string, string) {
	if !relayToolReviewAutomatic(a) || delegationMode(a) != RelayFullAccess {
		return "", ""
	}
	rm.mu.RLock()
	e := rm.engines[t.SourceProject]
	rm.mu.RUnlock()
	if e == nil {
		return "", ""
	}
	key := e.interactiveKeyForSessionKey(t.SourceRoute.Session)
	e.interactiveMu.Lock()
	st := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if st == nil {
		return "", ""
	}
	st.mu.Lock()
	grant := st.relayConsent
	allowed := st.approveAll && !st.stopped
	st.mu.Unlock()
	if !allowed || grant.Scope == "" || grant.Scope != e.mainConsentScope(t.SourceRoute.Session) {
		return "", ""
	}
	return grant.ID, grant.Scope
}
