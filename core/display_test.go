package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDisplayIsolationPersistenceAndReset(t *testing.T) {
	a, b := newNotifyTestEngine(t, "a"), newNotifyTestEngine(t, "b")
	card := a.displayCommandCard([]string{"rich"}, "admin", true)
	if a.effectiveCardMode() != "rich" || b.effectiveCardMode() != "legacy" || !strings.Contains(card.RenderText(), "Saved") {
		t.Fatal("mode switch must affect only the current bot")
	}
	a.projectState = NewProjectStateStore(a.projectState.storePath)
	if a.effectiveCardMode() != "rich" {
		t.Fatal("restart lost mode")
	}
	a.displayCommandCard([]string{"reset"}, "admin", true)
	if a.effectiveCardMode() != "legacy" || a.projectState.CardMode() != "" {
		t.Fatal("reset must restore configuration fallback")
	}
}

func TestDisplayCallbackActorAndSaveFailure(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	for _, actor := range []string{"guest", ""} {
		card := e.handleAuthenticatedCardNav("act:/display rich", "test:admin", actor)
		if !strings.Contains(card.RenderText(), "admin") || e.effectiveCardMode() != "legacy" {
			t.Fatal("card owner's identity must not authorize the clicker")
		}
	}
	if e.handleCardNav("act:/display rich", "test:admin") != nil {
		t.Fatal("unauthenticated navigation changed display")
	}
	e.SetDisabledCommands([]string{"display"})
	card := e.handleAuthenticatedCardNav("act:/display rich", "test:admin", "admin")
	if !strings.Contains(card.RenderText(), e.i18n.Tf(MsgCommandDisabled, "/display")) || e.effectiveCardMode() != "legacy" {
		t.Fatal("disabled command bypass")
	}
	e.SetDisabledCommands(nil)
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.projectState.storePath = filepath.Join(parent, "state.json")
	card = e.displayCommandCard([]string{"rich"}, "admin", true)
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgDisplaySaveFailed)) || e.effectiveCardMode() != "legacy" {
		t.Fatal("failed save changed runtime mode")
	}
}

func TestRichCompletionTimeFixedAcrossRefreshAndMidnight(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetReplyFooterEnabled(true)
	end := time.Date(2026, 12, 5, 16, 0, 5, 0, time.UTC)
	start := end.Add(-83 * time.Second)
	first := e.composeCompletedRichStatusFooter(start, end, nil, nil, "")
	if !strings.Contains(first, "Elapsed 1m 23s") || !strings.HasSuffix(first, "Completed at: 2026-12-06 00:00:05 (UTC+08:00)") {
		t.Fatalf("incorrect elapsed/timezone: %q", first)
	}
	if got := e.composeCompletedRichStatusFooter(start, end, nil, nil, ""); got != first {
		t.Fatalf("refresh changed completion: %q", got)
	}
	e.display.CompletionLocation = time.UTC
	if !strings.Contains(e.completionTimeFooter(end), "2026-12-05 16:00:05 (UTC+00:00)") {
		t.Fatal("configured timezone not applied")
	}
	if got := e.composeRichStatusFooterAt(true, start, end, nil, nil, ""); !strings.HasPrefix(got, "Last updated:") || strings.Contains(got, "Completed at:") {
		t.Fatal("streaming timestamp missing or advertised completion")
	}
	e.SetReplyFooterEnabled(false)
	if got := e.composeCompletedRichStatusFooter(start, end, nil, nil, ""); got != "" {
		t.Fatal("footer disabled but timestamp still visible")
	}
}

func TestRichCompletionTimeReachesFinalCardOnly(t *testing.T) {
	for _, mode := range []string{"legacy", "rich"} {
		t.Run(mode, func(t *testing.T) {
			p := &stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, style: "card", supportPayload: true}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetDisplayConfig(DisplayCfg{CardMode: mode, ThinkingMessages: true})
			e.SetReplyFooterEnabled(true)
			e.SetShowContextIndicator(true)
			sk := "test:owner"
			session := e.sessions.GetOrCreateActive(sk)
			as := newControllableSession("display-test")
			state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
			e.interactiveStates[sk] = state
			as.events <- Event{Type: EventThinking, Content: "thinking"}
			as.events <- Event{Type: EventText, Content: "answer"}
			as.events <- Event{Type: EventResult, Content: "answer", Done: true}
			e.processInteractiveEvents(state, session, e.sessions, sk, "m-display", time.Now().Add(-time.Minute), nil, nil, state.replyCtx, 0)
			for _, initial := range p.getPreviewStarts() {
				if strings.Contains(initial, "Completed at:") {
					t.Fatal("timestamp shown before completion")
				}
			}
			rendered := strings.Join(append(p.getSent(), p.getPreviewEdits()...), "\n")
			if strings.Contains(rendered, "Completed at:") != (mode == "rich") {
				t.Fatalf("completion missing or leaked into legacy mode: %q", rendered)
			}
		})
	}
}

func TestRichCompletionPreservesUsageMetrics(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cached, write int
		window        int
	}{
		{name: "cache_read_and_write", cached: 2000, write: 500, window: 200000},
		{name: "cache_read_only", cached: 2000, window: 200000},
		{name: "uncached_turn", window: 200000},
		{name: "unknown_context_window", cached: 2000, write: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, style: "card", supportPayload: true}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.SetDisplayConfig(DisplayCfg{CardMode: "rich"})
			e.SetReplyFooterEnabled(true)
			e.SetShowContextIndicator(true)
			e.SetShowWorkdirIndicator(true)
			sk := "test:owner"
			session := e.sessions.GetOrCreateActive(sk)
			as := newControllableSession("usage-test")
			as.model = "reported-model"
			as.workDir = filepath.Join(t.TempDir(), "workspace")
			as.contextUsage = &ContextUsage{
				InputTokens: 10000, OutputTokens: 168, UsedTokens: 10000,
				CachedInputTokens: tc.cached, CacheCreationInputTokens: tc.write,
				ContextWindow: tc.window,
			}
			state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
			e.interactiveStates[sk] = state
			as.events <- Event{Type: EventText, Content: "answer"}
			as.events <- Event{Type: EventResult, Content: "answer", InputTokens: 28000, Done: true}
			e.processInteractiveEvents(state, session, e.sessions, sk, "m-usage", time.Now().Add(-time.Minute), nil, nil, state.replyCtx, 0)
			cards := append(p.getSent(), p.getPreviewEdits()...)
			var final string
			for _, card := range cards {
				if strings.Contains(card, "rich status=done") {
					final = card
				}
			}
			for _, want := range []string{"reported-model", "out 168", "in 10.0k", "cw " + formatStatusTokenCount(tc.write), "cr " + formatStatusTokenCount(tc.cached), "workspace", "Elapsed", "Completed at:"} {
				if !strings.Contains(final, want) {
					t.Errorf("final card lost %q: %q", want, final)
				}
			}
			if strings.Contains(final, "ctx 5%") != (tc.window > 0) {
				t.Errorf("context percentage missing or fabricated: %q", final)
			}
		})
	}
}
