package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type richSettingsSession struct{ *controllableAgentSession }

func (*richSettingsSession) ReportedSettingsSince(time.Time) (string, string) {
	return "runtime-model", "none"
}

type richStatusProbe struct {
	stubCompactProgressPlatform
	updates []string
}

func (p *richStatusProbe) StreamRichStatus(_ context.Context, _ any, text string) error {
	p.updates = append(p.updates, text)
	return nil
}

func TestRichLiveDirectoryAndShortEffort(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	e.SetShowContextIndicator(true)
	e.SetShowWorkdirIndicator(true)
	s := newControllableSession("session")
	s.model = "sample"
	s.reasoningEffort = "high"
	got := e.newRichStatus("rich", time.Now(), nil, s, nil, "/work/demo").live()
	if !strings.Contains(got, "sample · high") || !strings.Contains(got, "demo") || strings.Contains(got, "Requested") {
		t.Fatal(got)
	}
	e.SetShowWorkdirIndicator(false)
	if strings.Contains(e.newRichStatus("rich", time.Now(), nil, s, nil, "/work/demo").live(), "demo") {
		t.Fatal("workdir visible")
	}
}

func TestRichRefreshUsesSingleStatusUpdate(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	r := e.newRichStatus("rich", time.Now().Add(-time.Minute), nil, nil, nil, "")
	p := &richStatusProbe{}
	r.refresh(p, nil)
	r.refresh(p, "active")
	r.refresh(p, "active")
	if len(p.updates) != 1 || !strings.Contains(p.updates[0], "Last updated:") {
		t.Fatal(p.updates)
	}
}

func TestRichLiveFooterRetainsCacheBetweenSamples(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	e.SetShowContextIndicator(true)
	start := time.Now()
	s := newControllableSession("test")
	s.contextUsage = &ContextUsage{ObservedAt: start, CachedInputTokens: 20, CacheCreationInputTokens: 5}
	r := e.newRichStatus("rich", start, nil, s, nil, "")
	for i := 0; i < 3; i++ {
		footer := r.render(start.Add(time.Duration(i)*richRefreshInterval), true, "", 0)
		if !strings.Contains(footer, "cw 5 cr 20") || !strings.Contains(footer, "Last updated:") {
			t.Fatalf("frame %d lost status: %s", i, footer)
		}
		s.contextUsage = nil
	}
}

func TestRichTurnSnapshot(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	e.SetShowContextIndicator(true)
	start := time.Now()
	a := &stubModelModeAgent{active: "first", providers: []ProviderConfig{{Name: "first", BaseURL: "https://private.invalid"}, {Name: "second"}}}
	s := &richSettingsSession{newControllableSession("test")}
	s.reasoningEffort = "max"
	s.contextUsage = &ContextUsage{ObservedAt: start.Add(-time.Second), OutputTokens: 99}
	r := e.newRichStatus("rich", start, a, s, nil, "")
	a.active = "second"
	first := r.render(start, true, "", 0)
	for _, want := range []string{"Provider first", "runtime-model", "max → none", "Last updated:"} {
		if !strings.Contains(first, want) {
			t.Errorf("missing %s in %s", want, first)
		}
	}
	for _, bad := range []string{"private.invalid", "second", "out 99", "TPS"} {
		if strings.Contains(first, bad) {
			t.Errorf("unexpected %s in %s", bad, first)
		}
	}
	s.contextUsage = &ContextUsage{ObservedAt: start.Add(time.Second), TurnOutputTokens: 10, UsedTokens: 400, ContextWindow: 1000}
	if got := r.render(start.Add(time.Second), true, "", 0); got != first {
		t.Fatal("not throttled")
	}
	if got := r.render(start.Add(3*time.Second), true, "", 0); !strings.Contains(got, "ctx 40% (400/1.0k)") || strings.Contains(got, "TPS") {
		t.Fatal(got)
	}
	s.contextUsage.ObservedAt = start.Add(5 * time.Second)
	s.contextUsage.TurnOutputTokens = 90
	if got := r.render(start.Add(6*time.Second), true, "", 0); !strings.Contains(got, "20.0 TPS") {
		t.Fatal(got)
	}
	s.contextUsage = nil
	if got := r.render(start.Add(12*time.Second), true, "", 0); strings.Contains(got, "TPS") {
		t.Fatal(got)
	}
	if got := r.render(start.Add(15*time.Second), false, MsgAttentionStopped, 0); !strings.Contains(got, "Turn avg 6.0 TPS") || !strings.Contains(got, "Ended at:") {
		t.Fatal(got)
	}
	chat := e.sessions.GetOrCreateActive("test:one")
	chat.SetActiveProvider("pinned")
	if got := e.newRichStatus("rich", start, &cujPinnedProvider{}, s, chat, "").live(); !strings.Contains(got, "Provider pinned") {
		t.Fatal(got)
	}
	chat.SetActiveProvider("https://private.invalid")
	if got := e.newRichStatus("rich", start, &cujPinnedProvider{}, s, chat, "").live(); strings.Contains(got, "private.invalid") {
		t.Fatal(got)
	}
	if got := e.newRichStatus("legacy", start, a, s, nil, "").live(); got != "" {
		t.Fatal(got)
	}
}

func TestRichFailureFooter(t *testing.T) {
	for _, tc := range []string{"early", "partial", "send", "idle", "deadline", "interrupted"} {
		t.Run(tc, func(t *testing.T) {
			p := &stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, style: "card", supportPayload: true}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetDisplayConfig(DisplayCfg{CardMode: "rich"})
			e.SetReplyFooterEnabled(true)
			e.SetShowContextIndicator(true)
			s := newControllableSession("test")
			s.model = "sample-model"
			state := &interactiveState{agentSession: s, platform: p, replyCtx: "ctx"}
			key := "test:owner"
			e.interactiveStates[key] = state
			send := make(chan error, 1)
			switch tc {
			case "send":
				send <- errors.New("send failed")
			case "idle":
				e.eventIdleTimeout = 15 * time.Millisecond
			case "deadline":
				e.maxTurnTime = 15 * time.Millisecond
				go func() { <-state.stopSignal(); s.events <- Event{Done: true} }()
			case "interrupted":
				s.events <- Event{Type: EventError, Error: context.Canceled}
			default:
				if tc == "partial" {
					s.events <- Event{Type: EventText, Content: "partial answer"}
				}
				s.events <- Event{Type: EventError, Error: errors.New("bad response")}
			}
			e.processInteractiveEvents(state, e.sessions.GetOrCreateActive(key), e.sessions, key, "msg", time.Now(), nil, send, "ctx", 0)
			got := strings.Join(append(p.getSent(), p.getPreviewEdits()...), "\n")
			if strings.Count(got, "Ended at:") != 1 || strings.Contains(got, "Completed at:") || !strings.Contains(got, "sample-model") || tc == "partial" && !strings.Contains(got, "partial answer") {
				t.Fatal(got)
			}
		})
	}
}

// richStatusTicks 收集定时刷新推送的状态栏；事件循环在另一个 goroutine 中写入。
type richStatusTicks struct {
	stubCompactProgressPlatform
	ticks chan string
}

func (p *richStatusTicks) StreamRichStatus(_ context.Context, _ any, text string) error {
	select {
	case p.ticks <- text:
	default:
	}
	return nil
}

func richFooterLine(text, prefix string) string {
	for _, line := range strings.Split(text, "\n") {
		if i := strings.Index(line, prefix); i >= 0 {
			return line[i:]
		}
	}
	return ""
}

// 运行计时每 3 秒刷新状态栏，但“最近更新”必须停在正文最后一次变化的时间。
func TestRichLastUpdatedIgnoresElapsedRefresh(t *testing.T) {
	p := &richStatusTicks{
		stubCompactProgressPlatform: stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, style: "card", supportPayload: true},
		ticks:                       make(chan string, 1),
	}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, t.TempDir()+"/sessions.json", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetDisplayConfig(DisplayCfg{CardMode: "rich"})
	e.SetReplyFooterEnabled(true)
	s := newControllableSession("test")
	state := &interactiveState{agentSession: s, platform: p, replyCtx: "ctx"}
	key := "test:owner"
	e.interactiveStates[key] = state
	s.events <- Event{Type: EventText, Content: "partial answer"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.processInteractiveEvents(state, e.sessions.GetOrCreateActive(key), e.sessions, key, "msg", time.Now(), nil, make(chan error), "ctx", 0)
	}()
	var tick string
	select {
	case tick = <-p.ticks:
	case <-time.After(10 * time.Second):
		t.Fatal("没有收到运行计时刷新")
	}
	s.events <- Event{Type: EventError, Error: errors.New("bad response")}
	<-done

	starts := p.getPreviewStarts()
	if len(starts) == 0 {
		t.Fatal("没有创建富文本卡片")
	}
	if richFooterLine(tick, "Running for") == richFooterLine(starts[0], "Running for") {
		t.Fatalf("计时刷新没有推进运行时间：%q", tick)
	}
	shown := richFooterLine(tick, "Last updated:")
	var content []string
	for _, card := range append(starts, p.getPreviewEdits()...) {
		if line := richFooterLine(card, "Last updated:"); line != "" {
			content = append(content, line)
		}
	}
	for _, line := range content {
		if line == shown {
			return
		}
	}
	t.Fatalf("计时刷新改写了最近更新：%q，正文更新时为 %q", shown, content)
}

func TestRichLastUpdatedTracksContentChanges(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	start := time.Now().Add(-time.Minute)
	r := e.newRichStatus("rich", start, nil, nil, nil, "")
	if got := r.render(start, true, "", 0); !strings.Contains(got, e.updatedTimeFooter(start, start)) {
		t.Fatalf("尚无正文时应显示开始时间：%s", got)
	}
	created := start.Add(time.Second)
	r.markContent(created)
	if got := r.render(created, true, "", 0); !strings.Contains(got, e.updatedTimeFooter(start, created)) {
		t.Fatalf("正文变化应立即体现，不受 3 秒缓存影响：%s", got)
	}
	tickAt := created.Add(2 * richRefreshInterval)
	tick := r.render(tickAt, true, "", 0)
	if !strings.Contains(tick, e.updatedTimeFooter(start, created)) || !strings.Contains(tick, formatElapsed(tickAt.Sub(start), true, e.i18n.CurrentLang())) {
		t.Fatalf("计时刷新只应推进运行时间：%s", tick)
	}
	streamed := tickAt.Add(time.Second)
	r.markContent(streamed)
	if got := r.render(streamed, true, "", 0); !strings.Contains(got, e.updatedTimeFooter(start, streamed)) {
		t.Fatalf("流式正文更新后应显示新的时间：%s", got)
	}
}

func TestRichRefreshPushesStreamedContent(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	r := e.newRichStatus("rich", time.Now().Add(-time.Minute), nil, nil, nil, "")
	p := &richStatusProbe{}
	r.refresh(p, "active")
	r.refresh(p, "active")
	if len(p.updates) != 1 {
		t.Fatalf("3 秒内正文未变时不应重复推送：%q", p.updates)
	}
	r.markContent(time.Now())
	r.refresh(p, "active")
	if len(p.updates) != 2 {
		t.Fatalf("正文流式更新后应立即推送新的最近更新：%q", p.updates)
	}
}
