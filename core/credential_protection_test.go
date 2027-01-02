package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

type protectionAgent struct {
	stubProviderAgent
	mu        sync.Mutex
	required  func() bool
	started   []string
	sessions  []*protectedTestSession
	waitDaily <-chan struct{}
	fail      bool
	check     func() error
}

type protectedTestSession struct {
	*cujAgentSession
	id   string
	wait <-chan struct{}
}

func (s *protectedTestSession) Send(prompt, id string, images []ImageAttachment, files []FileAttachment) error {
	if s.wait != nil {
		select {
		case <-s.wait:
		case <-time.After(10 * time.Second):
			return context.DeadlineExceeded
		}
	}
	return s.cujAgentSession.Send(prompt, id, images, files)
}

func (s *protectedTestSession) CurrentSessionID() string              { return s.id }
func (a *protectionAgent) SetCredentialProtectionCheck(f func() bool) { a.required = f }
func (a *protectionAgent) CheckCredentialProtection(context.Context, ProtectionRequest) error {
	if a.check != nil {
		return a.check()
	}
	if a.fail {
		return credentialguard.ErrUnavailable
	}
	return nil
}
func (a *protectionAgent) start(name, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.started = append(a.started, name+"/"+id)
	s := &protectedTestSession{cujAgentSession: newCUJAgentSession(), id: "native-" + name}
	s.reply = "received by " + name
	if name == "daily" {
		s.wait = a.waitDaily
	}
	a.sessions = append(a.sessions, s)
	return s, nil
}
func (a *protectionAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	return a.start("daily", id)
}
func (a *protectionAgent) StartProtectedSession(ctx context.Context, id string, r ProtectionRequest) (AgentSession, error) {
	if err := a.CheckCredentialProtection(ctx, r); err != nil {
		return nil, err
	}
	return a.start(r.Provider.Name, id)
}
func (a *protectionAgent) starts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.started...)
}

func protectionEnv(t *testing.T) (*cujEnv, *protectionAgent) {
	t.Helper()
	env := newCUJEnv(t)
	a := &protectionAgent{stubProviderAgent: stubProviderAgent{providers: []ProviderConfig{{Name: "first", APIKey: "first-test", BaseURL: "https://example.invalid"}, {Name: "second", APIKey: "second-test", BaseURL: "https://other.invalid"}}, active: "first"}}
	env.engine.agent = a
	env.engine.SetAdminFrom("admin,second-admin")
	env.engine.SetProjectStateStore(NewProjectStateStore(filepath.Join(env.tempDir, "project.json")))
	env.engine.SetDataDir(env.tempDir)
	t.Cleanup(env.engine.cancel)
	return env, a
}

func TestProtectCardRequiresOriginalAdminAndConfirmedDisable(t *testing.T) {
	env, a := protectionEnv(t)
	other, _ := protectionEnv(t)
	e := env.engine
	key := "test:admin"
	require.False(t, a.required())
	require.Nil(t, e.handleCardNav("act:/protect on", key))
	card := e.handleAuthenticatedCardNav("nav:/protect", key, "admin")
	require.NotNil(t, card)
	require.Len(t, card.CollectButtons()[0], 1)
	act := card.CollectButtons()[0][0].Data
	require.NotContains(t, act, "admin")
	for _, scope := range [][2]string{{key, ""}, {key, "guest"}, {key, "second-admin"}, {"other", "admin"}} {
		e.handleAuthenticatedCardNav(act, scope[0], scope[1])
		require.False(t, a.required())
	}
	require.False(t, other.engine.protectionRequired())
	other.engine.handleAuthenticatedCardNav(act, key, "admin")
	require.False(t, other.engine.protectionRequired())
	card = e.handleAuthenticatedCardNav(act, key, "admin")
	require.True(t, a.required())
	require.Contains(t, card.RenderText(), "Isolation check passed")
	require.NotContains(t, card.RenderText(), "first-test")
	require.False(t, other.engine.protectionRequired())
	saved, rev := NewProjectStateStore(filepath.Join(env.tempDir, "project.json")).protection()
	require.True(t, saved)
	require.EqualValues(t, 1, rev)
	require.Contains(t, e.handleAuthenticatedCardNav(act, key, "admin").RenderText(), "expired")
	off := card.CollectButtons()[0][0].Data
	confirm := e.handleAuthenticatedCardNav(off, key, "admin")
	require.True(t, a.required())
	confirmAction := confirm.CollectButtons()[0][0].Data
	require.Contains(t, confirmAction, "confirm")
	e.handleAuthenticatedCardNav(confirmAction, key, "second-admin")
	require.True(t, a.required())
	e.handleAuthenticatedCardNav(confirmAction, key, "admin")
	require.False(t, a.required())
	e.handleAuthenticatedCardNav(act, key, "admin")
	require.False(t, a.required())
}

func TestProtectFailureNeverFallsBackToNormalProcess(t *testing.T) {
	env, a := protectionEnv(t)
	a.fail = true
	env.userSends("admin", "/protect on")
	require.True(t, a.required())
	require.Contains(t, env.lastSent(), "blocked")
	env.userSends("admin", "do not dispatch")
	waitAttentionSessionIdle(t, env.engine, "test:admin")
	require.Empty(t, a.starts())
	env.userSends("admin", "/status")
	require.Contains(t, env.lastSent(), "blocked")
	env.userSends("admin", "/protect off")
	require.True(t, a.required())
	confirm := strings.Split(env.lastSent(), "/protect confirm ")
	require.Len(t, confirm, 2)
	env.userSends("admin", "/protect confirm "+strings.TrimSpace(confirm[1]))
	require.False(t, a.required())
}

func TestProtectSeparateNativeThreadsSurviveRestart(t *testing.T) {
	env, a := protectionEnv(t)
	e := env.engine
	sm := e.sessions
	s := sm.GetOrCreateActive("test:admin")
	s.SetAgentSessionID("normal", a.Name())
	require.NoError(t, e.changeProtection(true, 0))
	req, err := e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	require.Empty(t, s.GetAgentSessionID())
	s.SetAgentSessionID("one", a.Name())
	s.SetActiveProvider("second")
	second, err := e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	require.NotEqual(t, req.Scope, second.Scope)
	require.Empty(t, s.GetAgentSessionID())
	s.SetAgentSessionID("two", a.Name())
	require.NoError(t, sm.SaveChecked())
	sm = NewSessionManager(filepath.Join(env.tempDir, "sessions.json"), e.relayActivity)
	s = sm.GetOrCreateActive("test:admin")
	s.SetActiveProvider("first")
	_, err = e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	require.Equal(t, "one", s.GetAgentSessionID())
	require.NoError(t, e.changeProtection(false, 1))
	_, err = e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	require.Equal(t, "normal", s.GetAgentSessionID())
}

func TestProtectPreflightAndSessionSavePreserveDailyThread(t *testing.T) {
	env, a := protectionEnv(t)
	e, sm := env.engine, env.engine.sessions
	s := sm.GetOrCreateActive("test:admin")
	s.SetAgentSessionID("original", a.Name())
	require.NoError(t, e.changeProtection(true, 0))
	a.fail = true
	_, err := e.prepareProtection(a, s, sm)
	require.ErrorIs(t, err, credentialguard.ErrUnavailable)
	require.Equal(t, "original", s.GetAgentSessionID())
	a.fail = false
	sm.storePath = env.tempDir
	_, err = e.prepareProtection(a, s, sm)
	require.ErrorIs(t, err, ErrSessionResumeUnsafe)
	require.Equal(t, "original", s.GetAgentSessionID())
	require.Empty(t, s.ProtectionScope)
	require.Empty(t, s.ProtectionThreads)
	require.Empty(t, s.DailyProviderBinding)
}

func TestProtectCannotResumeDailyThreadAtAnotherEndpoint(t *testing.T) {
	env, a := protectionEnv(t)
	e, sm := env.engine, env.engine.sessions
	s := sm.GetOrCreateActive("test:admin")
	s.SetAgentSessionID("original", a.Name())
	require.NoError(t, e.changeProtection(true, 0))
	req, err := e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	other := &Session{ID: s.ID, CreatedAt: s.CreatedAt.Add(time.Nanosecond)}
	second, err := e.protectionRequest(a, other)
	require.NoError(t, err)
	require.NotEqual(t, req.Scope, second.Scope)
	s.SetAgentSessionID("protected", a.Name())
	a.providers[0].BaseURL = "https://different.invalid"
	require.NoError(t, e.changeProtection(false, 1))
	_, err = e.prepareProtection(a, s, sm)
	require.ErrorIs(t, err, ErrSessionResumeUnsafe)
	require.Equal(t, "protected", s.GetAgentSessionID())
	a.providers[0].BaseURL = req.Provider.BaseURL
	_, err = e.prepareProtection(a, s, sm)
	require.NoError(t, err)
	require.Equal(t, "original", s.GetAgentSessionID())
}

func TestProtectStateRollbackAndUnreadablePolicy(t *testing.T) {
	env, _ := protectionEnv(t)
	ps := env.engine.projectState
	ps.storePath = env.tempDir
	require.Error(t, env.engine.changeProtection(true, 0))
	require.False(t, env.engine.protectionRequired())
	bad := filepath.Join(env.tempDir, "invalid.json")
	require.NoError(t, os.WriteFile(bad, []byte("{"), 0600))
	e := env.engine
	e.SetProjectStateStore(NewProjectStateStore(bad))
	require.True(t, e.protectionRequired())
	require.Error(t, e.changeProtection(false, 0))
	data, err := os.ReadFile(bad)
	require.NoError(t, err)
	require.Equal(t, "{", string(data))
	require.NoError(t, os.WriteFile(bad, []byte("null"), 0600))
	e.SetProjectStateStore(NewProjectStateStore(bad))
	require.True(t, e.protectionRequired())
	require.Error(t, e.changeProtection(false, 0))
}

func runProtectionJourney(t *testing.T) {
	env, a := protectionEnv(t)
	release := make(chan struct{})
	a.waitDaily = release
	env.userSends("admin", "daily turn")
	env.waitFor("daily launch", 4*time.Second, func() bool { return len(a.starts()) == 1 })
	env.userSends("admin", "/protect on")
	require.True(t, a.required())
	require.True(t, env.sentContains("Current turns"))
	env.userSends("admin", "queued while switching")
	close(release)
	env.waitFor("protected queued answer", 5*time.Second, func() bool { return env.sentContains("received by first") })
	waitAttentionSessionIdle(t, env.engine, "test:admin")
	require.True(t, env.sentContains("received by daily"))
	require.Equal(t, []string{"daily/", "first/"}, a.starts())
	require.Len(t, a.sessions[0].getSentPrompts(), 1)
	require.True(t, a.sessions[0].closed.Get())
	require.Len(t, a.sessions[1].getSentPrompts(), 1)
	require.Contains(t, a.sessions[1].getSentPrompts()[0], "queued while switching")
	env.userSends("admin", "/status")
	require.Contains(t, env.lastSent(), "Isolation check passed")
}
