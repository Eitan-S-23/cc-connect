package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const richRefreshInterval = 3 * time.Second

type richStatusStreamer interface {
	StreamRichStatus(context.Context, any, string) error
}

// Only the foreground event loop owns this snapshot. Never re-read mutable
// project defaults after a provider/model switch or a queued message.
// updated 只记录卡片正文最近一次变化的时间，运行计时的定时刷新不会改变它；
// pending 表示这次变化还没有渲染进状态栏，此时不能复用 3 秒缓存。
type richTurnStatus struct {
	engine                       *Engine
	session                      AgentSession
	start, refreshed, updated    time.Time
	pending                      bool
	provider, model, effort, dir string
	usage                        *ContextUsage
	cached                       string
	estimate                     string
	sampleAt                     time.Time
	sampleOutput                 int
	rate                         float64
	quota                        *richQuotaStatus
}

func (e *Engine) newRichStatus(mode string, start time.Time, agent Agent, session AgentSession, chat *Session, dir string) *richTurnStatus {
	if mode != "rich" || !e.replyFooterEnabled {
		return nil
	}
	r := &richTurnStatus{engine: e, session: session, start: start, quota: e.newRichQuota(agent, chat)}
	if e.showWorkdirIndicator {
		r.dir = replyFooterWorkDir(session, agent, dir)
	}
	if !e.showContextIndicator {
		return r
	}
	r.model = replyFooterModel(nil, agent)
	r.effort = replyFooterReasoningEffort(nil, agent)
	r.provider = turnProvider(agent, chat)
	return r
}

func turnProvider(agent Agent, chat *Session) string {
	var provider string
	if _, ok := agent.(ThreadProviderSwitcher); ok && chat != nil {
		provider = chat.GetActiveProvider()
	}
	if provider == "" {
		if sw, ok := agent.(ProviderSwitcher); ok {
			if p := sw.GetActiveProvider(); p != nil {
				provider = p.Name
			}
		}
	}
	provider = strings.TrimSpace(provider)
	if strings.ContainsAny(provider, "/<>[]\r\n") || strings.HasPrefix(strings.ToLower(provider), "www.") {
		return ""
	}
	return provider
}

func (r *richTurnStatus) identity() string {
	var parts []string
	if r.provider != "" {
		parts = append(parts, r.engine.i18n.Tf(MsgRichProvider, r.provider))
	}
	if r.usage == nil && r.estimate != "" {
		parts = append(parts, r.estimate)
	}
	model, effort := r.model, r.effort
	var currentModel, currentEffort string
	if cached, ok := r.session.(interface{ CachedTurnSettings() (string, string) }); ok {
		currentModel, currentEffort = cached.CachedTurnSettings()
	} else {
		currentModel = replyFooterModel(r.session, nil)
		currentEffort = replyFooterReasoningEffort(r.session, nil)
	}
	if currentModel != "" {
		model = currentModel
	}
	if currentEffort != "" {
		effort = currentEffort
	}
	var reported string
	if reporter, ok := r.session.(interface {
		ReportedSettingsSince(time.Time) (string, string)
	}); ok {
		m, v := reporter.ReportedSettingsSince(r.start)
		if m != "" {
			model = m
		}
		reported = v
	}
	if model != "" {
		parts = append(parts, model)
	}
	if reported != "" {
		if effort != "" && reported != effort {
			reported = effort + " → " + reported
		}
		parts = append(parts, reported)
	} else if effort != "" {
		parts = append(parts, effort)
	}
	return strings.Join(parts, " · ")
}

func (r *richTurnStatus) metrics(now time.Time, live bool, output int) string {
	if sample := replyFooterSessionContextUsage(r.session); sample != nil && (sample.ObservedAt.IsZero() || !sample.ObservedAt.Before(r.start)) {
		u := *sample
		r.usage = &u
	}
	if r.usage == nil && output <= 0 {
		return ""
	}
	var u ContextUsage
	if r.usage != nil {
		u = *r.usage
	}
	if output <= 0 {
		output = u.TurnOutputTokens
	}
	if output > 0 {
		u.OutputTokens = output
	}
	line := "out " + formatStatusTokenCount(output)
	if r.usage != nil {
		line = buildClaudeStatusLineFooter("", "", &u)
		line = strings.Replace(line, " · ctx ", "\nctx ", 1)
	}
	if u.UsedTokens > 0 && u.ContextWindow > 0 {
		line += fmt.Sprintf(" (%s/%s)", formatStatusTokenCount(u.UsedTokens), formatStatusTokenCount(u.ContextWindow))
	}
	if output <= 0 {
		return line
	}
	if !live {
		if elapsed := now.Sub(r.start).Seconds(); elapsed > 0 {
			line += " · " + r.engine.i18n.Tf(MsgRichAverage, float64(output)/elapsed)
		}
		return line
	}
	// A thread total or a last-call output alone cannot establish a generation rate.
	if u.ObservedAt.After(r.sampleAt) {
		r.rate = 0
		if !r.sampleAt.IsZero() && output > r.sampleOutput {
			r.rate = float64(output-r.sampleOutput) / u.ObservedAt.Sub(r.sampleAt).Seconds()
		}
		r.sampleAt, r.sampleOutput = u.ObservedAt, output
	}
	if r.rate > 0 && now.Sub(r.sampleAt) < 2*richRefreshInterval {
		line += fmt.Sprintf(" · %.1f TPS", r.rate)
	}
	return line
}

func (r *richTurnStatus) render(now time.Time, live bool, failure MsgKey, output int) string {
	if r == nil {
		return ""
	}
	e := r.engine
	if live && !r.refreshed.IsZero() && now.Sub(r.refreshed) < richRefreshInterval && !r.pending {
		return r.cached
	}
	lines := []string{formatElapsed(now.Sub(r.start), live, e.i18n.CurrentLang())}
	if failure != "" {
		lines = append([]string{e.i18n.T(failure)}, lines...)
	}
	if e.showContextIndicator {
		metrics := r.metrics(now, live, output)
		if id := r.identity(); id != "" {
			lines = append(lines, id)
		}
		if metrics != "" {
			lines = append(lines, metrics)
		}
	}
	if r.dir != "" {
		lines = append(lines, r.dir)
	}
	if quota := r.quota.line(live); quota != "" {
		lines = append(lines, quota)
	}
	if live {
		updated := r.updated
		if updated.IsZero() {
			updated = r.start
		}
		lines = append(lines, e.updatedTimeFooter(r.start, updated))
		r.refreshed, r.cached, r.pending = now, strings.Join(lines, "\n"), false
		return r.cached
	}
	if failure != "" {
		lines = append(lines, e.i18n.Tf(MsgRichEnded, now.In(e.completionLocation()).Format("2006-01-02 15:04:05 (UTC-07:00)")))
	} else {
		lines = append(lines, e.completionTimeFooter(now))
	}
	return strings.Join(lines, "\n")
}

func (r *richTurnStatus) live() string { return r.render(time.Now(), true, "", 0) }

// contentChanged 在创建卡片或整卡更新正文时调用，返回带新“最近更新”时间的状态栏。
func (r *richTurnStatus) contentChanged() string {
	if r == nil {
		return ""
	}
	now := time.Now()
	r.markContent(now)
	return r.render(now, true, "", 0)
}

// markContent 只记录正文变化时间，用于仅更新正文元素的流式输出；状态栏由下一次刷新推送。
func (r *richTurnStatus) markContent(at time.Time) {
	if r != nil {
		r.updated, r.pending = at, true
	}
}

func (r *richTurnStatus) refresh(p Platform, handle any) {
	streamer, ok := p.(richStatusStreamer)
	if !ok || handle == nil || (time.Since(r.refreshed) < richRefreshInterval && !r.pending) {
		return
	}
	ctx, cancel := context.WithTimeout(r.engine.ctx, time.Second)
	defer cancel()
	if err := streamer.StreamRichStatus(ctx, handle, r.live()); err != nil && !errors.Is(err, ErrNotSupported) && !errors.Is(err, ErrPreviewUpdateSkipped) {
		slog.Debug("rich status refresh failed", "error", err)
	}
}
