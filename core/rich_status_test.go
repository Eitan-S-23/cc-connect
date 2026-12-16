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
