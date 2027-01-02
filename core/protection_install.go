package core

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

type protectionInstaller interface {
	Manager() (string, error)
	Install(context.Context, string) error
}

// Packages are shared by every project in the daemon. Never queue a privileged
// operation behind another one with a potentially obsolete approval.
var protectionInstallRunning atomic.Bool

func (e *Engine) SetProtectionAutoInstall(allowed bool) {
	e.protectionAutoInstall.Store(allowed)
}

func (e *Engine) installer() protectionInstaller {
	if e.protectionInstaller != nil {
		return e.protectionInstaller
	}
	return credentialguard.Installer{}
}

func installMessage(err error) MsgKey {
	switch {
	case errors.Is(err, credentialguard.ErrInstallPermission):
		return MsgProtectInstallPermission
	case errors.Is(err, credentialguard.ErrPackageManager):
		return MsgProtectNoManager
	case errors.Is(err, context.DeadlineExceeded):
		return MsgProtectInstallTimeout
	default:
		return MsgProtectInstallFailed
	}
}

func (p protectionPanel) offerInstall(b *CardBuilder) bool {
	i := p.e.i18n
	if protectionInstallRunning.Load() {
		b.Note(i.T(MsgProtectInstallBusy))
		return false
	}
	manager, err := p.e.installer().Manager()
	if err != nil {
		b.Markdown(i.T(installMessage(err)))
		return false
	}
	token := p.token("install", manager)
	b.Markdown(i.Tf(MsgProtectInstallInfo, manager)).ButtonsEqual(
		PrimaryBtn(i.T(MsgProtectInstall), p.prefix()+"install "+token),
		DefaultBtn(i.T("protect_cancel"), p.prefix()+"cancel "+token),
	)
	b.Note(i.T(MsgProtectInstallCancelInfo))
	if !p.inPlace {
		b.Note("/protect install " + token)
	}
	return true
}

func (p protectionPanel) current() bool {
	on, rev := p.e.projectState.protection()
	return on && rev == p.revision && p.e.ctx.Err() == nil && p.e.isAdmin(p.user) && !p.e.relayCommandDisabled("protect", p.user)
}

func (p protectionPanel) prepareInstall(approved string, automatic bool) (*Card, func() *Card) {
	e := p.e
	manager, err := e.installer().Manager()
	if err != nil {
		return p.render(installMessage(err), ""), nil
	}
	if !p.current() || !automatic && approved != manager {
		return p.stale(), nil
	}
	pending := e.simpleCard(e.i18n.T("protect_title")+" · "+e.name, "blue", e.i18n.T(MsgProtectInstalling))
	return pending, func() *Card {
		if !protectionInstallRunning.CompareAndSwap(false, true) {
			return p.render(MsgProtectInstallBusy, "")
		}
		defer protectionInstallRunning.Store(false)
		// Recheck in the worker, after any progress reply or concurrent
		// changes. A read-only status request can never enter this worker.
		if !p.current() || automatic && !e.protectionAutoInstall.Load() {
			return p.stale()
		}
		if status := e.protectionStatus(p.session); status != MsgProtectMissing {
			return p.render(status, "")
		}
		if !p.current() || automatic && !e.protectionAutoInstall.Load() {
			return p.stale()
		}
		err := e.installer().Install(e.ctx, manager)
		if !p.current() {
			return p.stale()
		}
		// dpkg can place a working executable before failing to finish
		// configuration. A partial install must not get a green success card.
		if err != nil {
			return p.render(installMessage(err), "")
		}
		// Only the project's real read-only preflight can report success.
		// Never write the policy again, even when installation succeeds.
		status := e.protectionStatus(p.session)
		if !p.current() {
			return p.stale()
		}
		if status == MsgProtectMissing {
			status = MsgProtectInstallFailed
		}
		return p.render(status, "")
	}
}
