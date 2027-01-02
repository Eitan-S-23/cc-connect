package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

// ProtectionRequest is fixed for the lifetime of one native conversation.
// No runtime API key, session key or account file belongs in project state.
type ProtectionRequest struct {
	Provider                   ProviderConfig
	DataDir, ConfigPath, Scope string
	Access                     credentialguard.Access
	ToolInstructions           string
	accessKey                  string
	policy                     protectionPolicy
	catalog                    *protectionCatalog
	sessionPolicy, suspended   bool
}

var errProtectionState = fmt.Errorf("project state cannot be read: %w", credentialguard.ErrUnavailable)

type CredentialProtectionAgent interface {
	ProviderSwitcher
	SetCredentialProtectionCheck(required func() bool)
	CheckCredentialProtection(context.Context, ProtectionRequest) error
	StartProtectedSession(context.Context, string, ProtectionRequest) (AgentSession, error)
}

// StoreProtectedInputs places attachments in just one native conversation.
// No daemon attachment directory is mounted in a protected process.
func StoreProtectedInputs(dst interface {
	StoreInput(string, []byte) (string, error)
}, files []FileAttachment, images []ImageAttachment) ([]string, []string, error) {
	var filePaths, imagePaths []string
	for _, f := range files {
		path, err := dst.StoreInput(sanitizeAttachmentFileName(f.FileName), f.Data)
		if err != nil {
			return nil, nil, err
		}
		filePaths = append(filePaths, path)
	}
	for _, img := range images {
		path, err := dst.StoreInput("image"+ExtFromMime(img.MimeType), img.Data)
		if err != nil {
			return nil, nil, err
		}
		imagePaths = append(imagePaths, path)
	}
	return filePaths, imagePaths, nil
}

func (ps *ProjectStateStore) protection() (bool, uint64) {
	if ps == nil {
		return false, 0
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	// An unreadable existing policy must never silently become "off".
	return ps.loadFailed || ps.state.CredentialProtection, ps.state.ProtectionRevision
}

func (ps *ProjectStateStore) setProtection(on bool, revision uint64) error {
	if ps == nil || ps.storePath == "" {
		return errors.New("project_state: no persistent store")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.loadFailed || ps.state.ProtectionRevision != revision {
		return errors.New("project_state: stale or unreadable protection policy")
	}
	old, access := ps.state.CredentialProtection, ps.state.ProtectionAccess
	if !on {
		ps.state.ProtectionAccess = access.revokeElevated()
	}
	ps.state.CredentialProtection = on
	ps.state.ProtectionRevision++
	if err := ps.saveLocked(); err != nil {
		ps.state.CredentialProtection = old
		ps.state.ProtectionAccess = access
		ps.state.ProtectionRevision = revision
		return err
	}
	return nil
}

func (e *Engine) SetProtectionConfigPath(path string) { e.protectionConfigPath = path }
func (e *Engine) protectionRequired() bool            { on, _ := e.projectState.protection(); return on }

func (e *Engine) bindCredentialProtection(a Agent) {
	if guard, ok := a.(CredentialProtectionAgent); ok {
		guard.SetCredentialProtectionCheck(e.protectionRequired)
	}
}

func selectedProtectionProvider(switcher ProviderSwitcher, s *Session) *ProviderConfig {
	name := s.GetActiveProvider()
	if name == "" {
		return switcher.GetActiveProvider()
	}
	for _, p := range switcher.ListProviders() {
		if p.Name == name {
			return &p
		}
	}
	return nil
}

func providerBinding(p *ProviderConfig) string {
	if p == nil {
		return "default"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.Name+"\x00"+p.BaseURL)))
}

func (e *Engine) protectionRequest(a Agent, s *Session) (ProtectionRequest, error) {
	guard, ok := a.(CredentialProtectionAgent)
	if !ok {
		return ProtectionRequest{}, credentialguard.ErrRuntime
	}
	if e.projectState == nil || e.projectState.loadFailed {
		return ProtectionRequest{}, errProtectionState
	}
	p := selectedProtectionProvider(guard, s)
	if p == nil || p.APIKey == "" {
		return ProtectionRequest{}, credentialguard.ErrEndpoint
	}
	wd := ""
	if agent, ok := a.(interface{ GetWorkDir() string }); ok {
		wd = agent.GetWorkDir()
	}
	// Side runs can use independent in-memory stores, each starting at s1.
	created := s.CreatedAt.UTC().Format(time.RFC3339Nano)
	identity := e.name + "\x00" + a.Name() + "\x00" + wd + "\x00" + s.ID + "\x00" + created
	binding := providerBinding(p)
	scope := sha256.Sum256([]byte(identity + "\x00" + binding))
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
	catalog := e.protectionCatalogSnapshot()
	policy, local := e.projectState.policy(key)
	effective, access, suspended := policy.resolve(binding, catalog)
	return ProtectionRequest{Provider: *p, DataDir: e.dataDir, ConfigPath: e.protectionConfigPath, Scope: fmt.Sprintf("%x", scope), Access: access, policy: effective, sessionPolicy: local, catalog: catalog, accessKey: key, suspended: suspended}, nil
}

// Native state lives in separate homes. Never copy a daily CLI account or
// replay its transcript to a different provider to simulate continuity.
func (s *Session) dailyThread() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ProtectionScope == "" {
		return s.AgentSessionID
	}
	return s.ProtectionThreads[""]
}

func (s *Session) rememberDailyProvider(binding string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ProtectionScope == "" && s.AgentSessionID != "" && s.DailyProviderBinding == "" {
		s.DailyProviderBinding = binding
	}
}

func (sm *SessionManager) selectProtectionScope(s *Session, scope, binding string) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s.mu.Lock()
	if scope == "" && s.DailyProviderBinding != "" && binding != s.DailyProviderBinding {
		s.mu.Unlock()
		return ErrSessionResumeUnsafe
	}
	if s.ContextBlockedThreadID != "" || s.EncryptedBlockedThreadID != "" || s.ContextProtectedThreadID != "" || s.RecoveryContext != "" || len(s.RetryCleanupReceipts) > 0 {
		s.mu.Unlock()
		return ErrSessionResumeUnsafe
	}
	oldScope, oldThread, oldBinding := s.ProtectionScope, s.AgentSessionID, s.DailyProviderBinding
	oldThreads := maps.Clone(s.ProtectionThreads)
	if scope != oldScope {
		if s.ProtectionThreads == nil {
			s.ProtectionThreads = map[string]string{}
		}
		if oldThread != "" {
			s.ProtectionThreads[oldScope] = oldThread
			if oldScope == "" && oldBinding == "" {
				s.DailyProviderBinding = binding
			}
		}
		s.AgentSessionID = s.ProtectionThreads[scope]
		delete(s.ProtectionThreads, scope)
		s.ProtectionScope = scope
	}
	if scope == "" {
		s.DailyProviderBinding = ""
	}
	s.mu.Unlock()
	if err := sm.persistLocked(); err != nil {
		s.mu.Lock()
		s.ProtectionScope, s.AgentSessionID, s.DailyProviderBinding = oldScope, oldThread, oldBinding
		s.ProtectionThreads = oldThreads
		s.mu.Unlock()
		return ErrSessionResumeUnsafe
	}
	return nil
}

func (e *Engine) prepareProtection(a Agent, s *Session, sm *SessionManager) (*ProtectionRequest, error) {
	var request *ProtectionRequest
	scope := ""
	if e.protectionRequired() {
		req, err := e.protectionRequest(a, s)
		if err != nil {
			return nil, err
		}
		request = &req
		scope = req.Scope
	}
	s.mu.Lock()
	changed := scope != s.ProtectionScope || scope == "" && s.DailyProviderBinding != ""
	s.mu.Unlock()
	if !changed {
		return request, nil
	}
	binding := ""
	if request != nil {
		if err := a.(CredentialProtectionAgent).CheckCredentialProtection(e.ctx, *request); err != nil {
			return nil, err
		}
		binding = providerBinding(&request.Provider)
	} else if switcher, ok := a.(ProviderSwitcher); ok {
		binding = providerBinding(selectedProtectionProvider(switcher, s))
	}
	if err := sm.selectProtectionScope(s, scope, binding); err != nil {
		return nil, err
	}
	return request, nil
}

func (e *Engine) startCredentialSession(a Agent, s *Session, id string, request *ProtectionRequest) (AgentSession, error) {
	if request != nil {
		guard, ok := a.(CredentialProtectionAgent)
		if !ok || !e.protectionRequired() {
			return nil, credentialguard.ErrRuntime
		}
		return guard.StartProtectedSession(e.ctx, id, *request)
	}
	if e.protectionRequired() {
		return nil, credentialguard.ErrUnavailable
	}
	return startSessionForRecovery(e.ctx, a, s, id)
}

func protectionFailure(err error) MsgKey {
	switch {
	case errors.Is(err, errProtectionState):
		return MsgProtectState
	case errors.Is(err, credentialguard.ErrPlatform):
		return MsgProtectPlatform
	case errors.Is(err, credentialguard.ErrNamespaces):
		return MsgProtectNamespaces
	case errors.Is(err, credentialguard.ErrBwrapMissing):
		return MsgProtectMissing
	case errors.Is(err, credentialguard.ErrBwrapUnsafe):
		return MsgProtectUnsafe
	case errors.Is(err, credentialguard.ErrBwrapIncompatible):
		return MsgProtectIncompatible
	case errors.Is(err, credentialguard.ErrIsolation):
		return MsgProtectIsolation
	case errors.Is(err, credentialguard.ErrEntrypoint):
		return "protect_entrypoint"
	case errors.Is(err, credentialguard.ErrRuntime):
		return "protect_unsupported"
	case errors.Is(err, credentialguard.ErrWorkspace):
		return "protect_workspace"
	case errors.Is(err, credentialguard.ErrEndpoint):
		return "protect_provider"
	case errors.Is(err, ErrSessionResumeUnsafe):
		return "protect_session"
	default:
		return "protect_unavailable"
	}
}

func (e *Engine) protectionStatus(key string) MsgKey {
	return e.checkProtection(key, nil)
}

func (e *Engine) checkProtection(key string, report func(credentialguard.ToolReport)) MsgKey {
	pending := false
	e.interactiveMu.Lock()
	for _, state := range e.interactiveStates {
		state.mu.Lock()
		pending = pending || state.protectionRestart && !state.stopped
		state.mu.Unlock()
	}
	e.interactiveMu.Unlock()
	if !e.protectionRequired() {
		if pending {
			return "protect_pending_off"
		}
		return "protect_off"
	}
	a, sm := e.sessionContextForKey(key)
	if sm == nil {
		return "protect_unsupported"
	}
	s := sm.FindByID(sm.ActiveSessionID(key))
	if s == nil {
		s = &Session{ID: "probe"}
	}
	req, err := e.protectionRequest(a, s)
	if err == nil {
		req.Access.InspectTools = report
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		err = a.(CredentialProtectionAgent).CheckCredentialProtection(ctx, req)
	}
	if err != nil {
		return protectionFailure(err)
	}
	if pending {
		return "protect_pending_on"
	}
	return "protect_on"
}

// Commit and invalidate reusable processes under the same lock used to start
// sessions. Never interrupt a turn, close another project's process, or run
// queued messages on the old side of the boundary.
func (e *Engine) changeProtection(on bool, revision uint64) error {
	return e.updateProtection("", func() error { return e.projectState.setProtection(on, revision) })
}

func (e *Engine) updateProtection(accessKey string, apply func() error) error {
	idle := map[string]*interactiveState{}
	e.interactiveMu.Lock()
	if err := apply(); err != nil {
		e.interactiveMu.Unlock()
		return err
	}
	for key, state := range e.interactiveStates {
		state.mu.Lock()
		if state.agentSession != nil && !state.stopped && (accessKey == "" || state.protectedClient != nil && state.protectedClient.accessKey == accessKey) {
			state.protectionRestart = true
			if state.busySession == nil || !state.busySession.Busy() {
				idle[key] = state
			}
		}
		state.mu.Unlock()
	}
	e.interactiveMu.Unlock()
	for key, state := range idle {
		e.cleanupInteractiveState(key, state)
	}
	return nil
}

func (e *Engine) restartProtection(state *interactiveState, s *Session, sm *SessionManager, key string, gen uint64) bool {
	state.mu.Lock()
	p, reply, a, old := state.platform, state.replyCtx, state.agent, state.agentSession
	queued := len(state.pendingMessages) > 0
	source := key
	if queued && state.pendingMessages[0].msgSessionKey != "" {
		source = state.pendingMessages[0].msgSessionKey
	}
	state.mu.Unlock()
	if !queued {
		e.cleanupInteractiveState(key, state)
		return false
	}
	e.interactiveMu.Lock()
	state.mu.Lock()
	if e.interactiveStates[key] != state || state.stopped || state.agentSession != old || !s.ownsTurn(gen) {
		state.mu.Unlock()
		e.interactiveMu.Unlock()
		return false
	}
	state.agentSession = nil
	state.mu.Unlock()
	e.interactiveMu.Unlock()
	if !e.closeAgentSessionWithTimeout(key, old, p, reply) {
		e.cleanupInteractiveState(key, state)
		return false
	}
	if !s.ownsTurn(gen) || state.isStopped() {
		return false
	}
	restored := e.getOrCreateInteractiveStateWithPolicy(key, p, reply, s, sm, a, source, true, state)
	state.mu.Lock()
	ready := restored == state && state.agentSession != nil && state.agentSession.Alive() && state.startError == nil && !state.protectionRestart
	state.mu.Unlock()
	if !ready {
		e.send(p, reply, e.i18n.T("protect_blocked"))
		e.notifyDroppedQueuedMessages(state, credentialguard.ErrUnavailable)
		e.cleanupInteractiveState(key, state)
	}
	return ready
}
