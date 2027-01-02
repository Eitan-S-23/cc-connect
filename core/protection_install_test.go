package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

type testProtectionInstaller struct {
	manager                              string
	managerErr, installErr, postCheckErr error
	calls                                atomic.Int32
	installed                            atomic.Bool
	duringInstall                        func()
}

func (i *testProtectionInstaller) Manager() (string, error) { return i.manager, i.managerErr }

func (i *testProtectionInstaller) Install(_ context.Context, manager string) error {
	i.calls.Add(1)
	if manager != i.manager {
		return credentialguard.ErrPackageManager
	}
	if i.duringInstall != nil {
		i.duringInstall()
	}
	if i.installErr == nil {
		i.installed.Store(true)
	}
	return i.installErr
}

func missingProtectionEnv(t *testing.T) (*cujEnv, *protectionAgent, *testProtectionInstaller) {
	t.Helper()
	env, agent := protectionEnv(t)
	i := &testProtectionInstaller{manager: "apt-get"}
	env.engine.protectionInstaller = i
	agent.check = func() error {
		if i.installed.Load() {
			return i.postCheckErr
		}
		return credentialguard.ErrBwrapMissing
	}
	return env, agent, i
}

func protectionInstallOffer(t *testing.T, e *Engine) (install, cancel string) {
	t.Helper()
	open := e.handleAuthenticatedCardNav("nav:/protect", "test:admin", "admin")
	if !e.protectionRequired() {
		open = e.handleAuthenticatedCardNav(open.CollectButtons()[0][0].Data, "test:admin", "admin")
	}
	require.Contains(t, open.RenderText(), "Bubblewrap")
	require.Contains(t, open.RenderText(), "apt-get")
	require.NotContains(t, open.RenderText(), "first-test")
	buttons := open.CollectButtons()
	require.Len(t, buttons, 1)
	require.Len(t, buttons[0], 2)
	install = buttons[0][0].Data
	cancel = buttons[0][1].Data
	require.True(t, strings.HasPrefix(install, "act:/protect install "))
	require.True(t, strings.HasPrefix(cancel, "act:/protect cancel "))
	require.NotContains(t, install, "admin")
	require.NotContains(t, install, "apt-get")
	return install, cancel
}

func TestProtectInstallConsentBoundToOriginalAdminAndProject(t *testing.T) {
	env, a, i := missingProtectionEnv(t)
	e := env.engine
	other, _, otherInstaller := missingProtectionEnv(t)
	install, skip := protectionInstallOffer(t, e)
	require.True(t, a.required())
	require.Zero(t, i.calls.Load())
	for _, input := range [][3]string{
		{install, "test:admin", "guest"},
		{install, "test:admin", "second-admin"},
		{install, "test:forwarded", "admin"},
		{"act:/protect install", "test:admin", "admin"},
		{install + " extra", "test:admin", "admin"},
	} {
		e.handleAuthenticatedCardNav(input[0], input[1], input[2])
	}
	e.SetDisabledCommands([]string{"protect"})
	e.handleAuthenticatedCardNav(install, "test:admin", "admin")
	e.SetDisabledCommands(nil)
	other.engine.handleAuthenticatedCardNav(install, "test:admin", "admin")
	require.Zero(t, otherInstaller.calls.Load())
	require.False(t, other.engine.protectionRequired())
	require.Zero(t, i.calls.Load())
	click := func(action string) string {
		return e.handleAuthenticatedCardNav(action, "test:admin", "admin").RenderText()
	}
	require.Contains(t, click(skip), "skipped")
	require.Contains(t, click(install), "expired")
	require.True(t, a.required())
	require.Zero(t, i.calls.Load())
	// An already blocked .94 project can request a fresh offer without disabling.
	install, _ = protectionInstallOffer(t, e)
	fresh, _ := protectionInstallOffer(t, e)
	require.Contains(t, click(install), "expired")
	require.Contains(t, click(fresh), "Isolation check passed")
	require.Contains(t, click(fresh), "expired")
	require.EqualValues(t, 1, i.calls.Load())
	require.True(t, a.required())
	require.False(t, other.engine.protectionRequired())
	require.Empty(t, a.starts())
}

func TestProtectInstallStaleApprovalAndRevocation(t *testing.T) {
	for _, change := range []string{"expire", "disable", "manager", "admin", "command", "auto", "fixed"} {
		t.Run(change, func(t *testing.T) {
			env, _, i := missingProtectionEnv(t)
			e := env.engine
			install, _ := protectionInstallOffer(t, e)
			args := strings.Fields(strings.TrimPrefix(install, "act:/protect "))
			switch change {
			case "expire":
				a := e.protectionCards[args[1]]
				a.expires = time.Now().Add(-time.Minute)
				e.protectionCards[args[1]] = a
			case "disable":
				require.NoError(t, e.changeProtection(false, 1))
			case "manager":
				i.manager = "dnf"
			case "auto":
				e.SetProtectionAutoInstall(true)
				args = []string{"on"}
			}
			card, work := e.protectionPanelFor(args, "test:admin", "admin", false, false, false, nil)
			switch change {
			case "admin":
				e.SetAdminFrom("second-admin")
			case "command":
				e.SetDisabledCommands([]string{"protect"})
			case "auto":
				e.SetProtectionAutoInstall(false)
			case "fixed":
				i.installed.Store(true)
			}
			if work != nil {
				card = work()
			}
			if change == "fixed" {
				require.Contains(t, card.RenderText(), "Isolation check passed")
			} else {
				require.Contains(t, card.RenderText(), "expired")
			}
			require.Zero(t, i.calls.Load())
		})
	}
}

func TestProtectPreauthorizedInstallOnlyOnExplicitAdminEnable(t *testing.T) {
	env, _, i := missingProtectionEnv(t)
	e := env.engine
	e.SetProtectionAutoInstall(true)
	env.userSends("guest", "/protect on")
	env.userSends("admin", "/protect")
	env.userSends("admin", "/protect install")
	require.Zero(t, i.calls.Load())
	require.False(t, e.protectionRequired())
	require.NoError(t, e.changeProtection(true, 0))
	env.userSends("admin", "/status")
	env.userSends("admin", "/protect")
	env.userSends("admin", "blocked turn")
	waitAttentionSessionIdle(t, e, "test:admin")
	require.Zero(t, i.calls.Load())
	env.userSends("admin", "/protect on")
	env.waitFor("automatic setup", 5*time.Second, func() bool { return env.sentContains("Isolation check passed") })
	require.EqualValues(t, 1, i.calls.Load())
	env.userSends("admin", "/protect on")
	require.EqualValues(t, 1, i.calls.Load())
}

func TestProtectInstallNeverTreatsOtherFailuresAsMissing(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want MsgKey
	}{
		{credentialguard.ErrPlatform, MsgProtectPlatform}, {credentialguard.ErrNamespaces, MsgProtectNamespaces},
		{credentialguard.ErrBwrapUnsafe, MsgProtectUnsafe}, {credentialguard.ErrBwrapIncompatible, MsgProtectIncompatible},
		{credentialguard.ErrIsolation, MsgProtectIsolation}, {errProtectionState, MsgProtectState},
		{credentialguard.ErrUnavailable, "protect_unavailable"}, {credentialguard.ErrEndpoint, "protect_provider"},
		{credentialguard.ErrEntrypoint, "protect_entrypoint"}, {credentialguard.ErrRuntime, "protect_unsupported"}, {credentialguard.ErrWorkspace, "protect_workspace"},
	} {
		env, a, i := missingProtectionEnv(t)
		a.check = func() error { return tc.err }
		env.engine.SetProtectionAutoInstall(true)
		env.userSends("admin", "/protect on")
		require.Contains(t, env.lastSent(), env.engine.i18n.T(tc.want))
		require.NotContains(t, env.lastSent(), "/protect install ")
		require.Zero(t, i.calls.Load())
		require.True(t, a.required())
	}
}

func TestProtectFailedInstallAndPostCheckStayBlocked(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		managerErr, installErr, postCheck error
		want                              MsgKey
	}{
		{"permission", credentialguard.ErrInstallPermission, nil, nil, MsgProtectInstallPermission},
		{"manager", credentialguard.ErrPackageManager, nil, nil, MsgProtectNoManager},
		{"timeout", nil, context.DeadlineExceeded, nil, MsgProtectInstallTimeout},
		{"failed", nil, errors.New("private repository output"), nil, MsgProtectInstallFailed},
		{"still missing", nil, nil, credentialguard.ErrBwrapMissing, MsgProtectInstallFailed},
		{"too old", nil, nil, credentialguard.ErrBwrapIncompatible, MsgProtectIncompatible},
		{"isolation", nil, nil, credentialguard.ErrIsolation, MsgProtectIsolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, a, i := missingProtectionEnv(t)
			i.managerErr, i.installErr, i.postCheckErr = tc.managerErr, tc.installErr, tc.postCheck
			e := env.engine
			e.SetProtectionAutoInstall(true)
			card := e.handleAuthenticatedCardNav("nav:/protect", "test:admin", "admin")
			result := e.handleAuthenticatedCardNav(card.CollectButtons()[0][0].Data, "test:admin", "admin")
			require.Contains(t, result.RenderText(), e.i18n.T(tc.want))
			require.NotContains(t, result.RenderText(), "private repository output")
			require.NotContains(t, result.RenderText(), "Isolation check passed")
			require.True(t, a.required())
			env.userSends("admin", "still blocked")
			waitAttentionSessionIdle(t, e, "test:admin")
			require.Empty(t, a.starts())
			if tc.managerErr != nil {
				require.Zero(t, i.calls.Load())
			} else {
				require.EqualValues(t, 1, i.calls.Load())
			}
		})
	}
}

func TestProtectPartialInstallRequiresExplicitRecheck(t *testing.T) {
	env, _, i := missingProtectionEnv(t)
	e := env.engine
	install, _ := protectionInstallOffer(t, e)
	// The package can place the executable before its configuration fails.
	i.duringInstall = func() { i.installed.Store(true) }
	i.installErr = credentialguard.ErrInstallFailed
	card := e.handleAuthenticatedCardNav(install, "test:admin", "admin")
	require.Equal(t, "orange", card.Header.Color)
	require.Contains(t, card.RenderText(), e.i18n.T(MsgProtectInstallFailed))
	recheck := card.CollectButtons()[0][0]
	require.Equal(t, e.i18n.T(MsgProtectRecheck), recheck.Text)
	result := e.handleAuthenticatedCardNav(recheck.Data, "test:admin", "admin")
	require.Contains(t, result.RenderText(), "Isolation check passed")
	require.EqualValues(t, 1, i.calls.Load())
}

func TestProtectOnlyOneInstallAcrossProjectsAndNoReenable(t *testing.T) {
	env, _, i := missingProtectionEnv(t)
	other, _, j := missingProtectionEnv(t)
	first, _ := protectionInstallOffer(t, env.engine)
	second, _ := protectionInstallOffer(t, other.engine)
	i.duringInstall = func() {
		card := other.engine.handleAuthenticatedCardNav(second, "test:admin", "admin")
		require.Contains(t, card.RenderText(), "already running")
		require.NoError(t, env.engine.changeProtection(false, 1))
	}
	result := env.engine.handleAuthenticatedCardNav(first, "test:admin", "admin")
	require.Contains(t, result.RenderText(), "expired")
	require.False(t, env.engine.protectionRequired())
	require.True(t, other.engine.protectionRequired())
	require.EqualValues(t, 1, i.calls.Load())
	require.Zero(t, j.calls.Load())
}

func runProtectionInstallJourney(t *testing.T) {
	env, a, i := missingProtectionEnv(t)
	env.userSends("admin", "/protect on")
	require.Contains(t, env.lastSent(), "Bubblewrap")
	_, token, ok := strings.Cut(env.lastSent(), "/protect install ")
	require.True(t, ok)
	confirm := "/protect install " + strings.TrimSpace(token)
	env.userSends("admin", "do not start without protection")
	waitAttentionSessionIdle(t, env.engine, "test:admin")
	require.True(t, env.sentContains("Startup blocked"))
	require.Empty(t, a.starts())
	require.Zero(t, i.calls.Load())
	env.userSends("admin", confirm)
	env.waitFor("installed and verified", 5*time.Second, func() bool { return env.sentContains("Isolation check passed") })
	require.True(t, env.sentContains("Setting up Bubblewrap"))
	require.Empty(t, a.starts())
	env.userSends("admin", confirm)
	require.Contains(t, env.lastSent(), "expired")
	env.userSends("admin", "now start the protected session")
	env.waitFor("protected reply", 5*time.Second, func() bool { return env.sentContains("received by first") })
	waitAttentionSessionIdle(t, env.engine, "test:admin")
	require.EqualValues(t, 1, i.calls.Load())
	require.Equal(t, []string{"first/"}, a.starts())
}
