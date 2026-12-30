package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (e *Engine) quotaAmount(value *float64, unit string) string {
	if value == nil {
		return e.i18n.T(MsgQuotaUnknown)
	}
	if unit == "" {
		unit = e.i18n.T(MsgQuotaRawUnit)
	}
	return fmt.Sprintf("%.2f %s", *value, unit)
}

func (e *Engine) quotaRemaining(snapshot *ProviderQuotaSnapshot) string {
	if snapshot.Unlimited {
		return e.i18n.T(MsgQuotaUnlimited)
	}
	return e.quotaAmount(snapshot.Remaining, snapshot.Unit)
}

func (e *Engine) quotaSnapshotText(name string, snapshot *ProviderQuotaSnapshot, err error) string {
	var lines []string
	if name != "" {
		lines = append(lines, e.i18n.T(MsgQuotaTitle)+": "+strings.NewReplacer("\n", " ", "\r", " ").Replace(name))
	}
	if snapshot != nil {
		scope := MsgQuotaBalanceScope
		if snapshot.Scope == "key" {
			scope = MsgQuotaKeyScope
		}
		lines = append(lines, e.i18n.T(scope), e.i18n.Tf(MsgQuotaRemaining, e.quotaRemaining(snapshot)), e.i18n.Tf(MsgQuotaUsed, e.quotaAmount(snapshot.Used, snapshot.Unit)))
		if snapshot.Granted != nil {
			lines = append(lines, e.i18n.Tf(MsgQuotaGranted, e.quotaAmount(snapshot.Granted, snapshot.Unit)))
		}
		if snapshot.AccountRemaining != nil {
			lines = append(lines, e.i18n.Tf(MsgQuotaAccount, e.quotaAmount(snapshot.AccountRemaining, snapshot.Unit)))
		}
		if !snapshot.ExpiresAt.IsZero() {
			lines = append(lines, e.i18n.Tf(MsgQuotaExpires, snapshot.ExpiresAt.In(e.completionLocation()).Format("2006-01-02 15:04:05")))
		}
		if !snapshot.ObservedAt.IsZero() {
			lines = append(lines, e.i18n.Tf(MsgQuotaObserved, snapshot.ObservedAt.In(e.completionLocation()).Format("2006-01-02 15:04:05")))
		}
	}
	if err != nil {
		key := MsgQuotaUnavailable
		if errors.Is(err, errQuotaUnsupported) {
			key = MsgQuotaUnsupported
		}
		lines = append(lines, e.i18n.T(key))
	}
	return strings.Join(lines, "\n")
}

type usageQueryResult struct {
	report *UsageReport
	err    error
}
type quotaQueryResult struct {
	snapshot *ProviderQuotaSnapshot
	err      error
}

func (e *Engine) queryUsage(p Platform, msg *Message, includeNative bool) {
	agent, sm, _, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	native := make(chan usageQueryResult, 1)
	if reporter, ok := agent.(UsageReporter); ok && includeNative {
		go func() { report, err := reporter.GetUsage(ctx); native <- usageQueryResult{report, err} }()
	} else {
		native <- usageQueryResult{}
	}
	session := sm.FindByID(sm.ActiveSessionID(msg.SessionKey))
	credentials, name, configured := activeQuotaCredentials(agent, session)
	quota := make(chan quotaQueryResult, 1)
	if configured {
		go func() {
			fetchCtx, fetchCancel := context.WithTimeout(ctx, 5*time.Second)
			defer fetchCancel()
			snapshot, err := e.quotaService().Refresh(fetchCtx, credentials, quotaManualCooldown)
			quota <- quotaQueryResult{snapshot, err}
		}()
	} else {
		quota <- quotaQueryResult{err: errQuotaUnsupported}
	}
	var usage usageQueryResult
	var balance quotaQueryResult
	select {
	case usage = <-native:
	case <-ctx.Done():
		usage.err = ctx.Err()
	}
	select {
	case balance = <-quota:
	case <-ctx.Done():
		balance.err = errQuotaUnavailable
	}
	var nativeText string
	if usage.report != nil {
		nativeText = formatUsageReport(usage.report, e.i18n.CurrentLang())
	} else if usage.err != nil {
		nativeText = e.i18n.Tf(MsgUsageFetchFailed, e.contextMaintenanceError(agent, usage.err))
	} else if includeNative {
		nativeText = e.i18n.T(MsgUsageNotSupported)
	}
	quotaText := e.quotaSnapshotText(name, balance.snapshot, balance.err)
	if supportsCards(p) {
		card := NewCard().Title(usageCardTitle(e.i18n.CurrentLang()), "blue").Markdown(nativeText).Divider().Markdown(quotaText).
			Buttons(DefaultBtn(e.i18n.T(MsgQuotaRefresh), "cmd:/usage refresh")).Buttons(DefaultBtn(e.i18n.T(MsgQuotaSettings), "cmd:/usage quota")).
			Buttons(e.cardBackButton()).Build()
		e.replyWithCard(p, msg.ReplyCtx, card)
	} else {
		e.reply(p, msg.ReplyCtx, strings.TrimSpace(nativeText+"\n\n"+quotaText)+"\n\n"+e.i18n.T(MsgQuotaUsage))
	}
}

type richQuotaStatus struct {
	engine      *Engine
	credentials QuotaCredentials
	configured  bool
}

func (e *Engine) newRichQuota(agent Agent, session *Session) *richQuotaStatus {
	c, _, configured := activeQuotaCredentials(agent, session)
	if _, _, err := quotaEndpoint(c); err != nil {
		configured = false
	}
	return &richQuotaStatus{engine: e, credentials: c, configured: configured}
}

func (r *richQuotaStatus) line(live bool) string {
	if r == nil {
		return ""
	}
	settings := r.engine.quotaSettings()
	if !settings.Show {
		return ""
	}
	if !r.configured {
		return r.engine.i18n.T(MsgQuotaUnsupported)
	}
	service := r.engine.quotaService()
	if settings.AutoRefresh {
		if live {
			service.RefreshAsync(r.engine.ctx, r.credentials, time.Duration(settings.IntervalSeconds)*time.Second)
		} else {
			ctx, cancel := context.WithTimeout(r.engine.ctx, 1500*time.Millisecond)
			_, _ = service.Refresh(ctx, r.credentials, quotaManualCooldown)
			cancel()
		}
	}
	snapshot, err := service.Cached(r.credentials)
	if snapshot == nil {
		if err != nil {
			return r.engine.i18n.T(MsgQuotaUnavailable)
		}
		return r.engine.i18n.T(MsgQuotaNotQueried)
	}
	key := MsgQuotaFooter
	if snapshot.Scope == "key" {
		key = MsgQuotaKeyFooter
	}
	line := r.engine.i18n.Tf(key, r.engine.quotaRemaining(snapshot), r.engine.quotaAmount(snapshot.Used, snapshot.Unit))
	if !snapshot.ObservedAt.IsZero() {
		line += " [" + snapshot.ObservedAt.In(r.engine.completionLocation()).Format("15:04:05") + "]"
	}
	if snapshot.Stale || err != nil {
		line += " · " + r.engine.i18n.T(MsgQuotaStale)
	}
	return line
}
