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
	if got := e.composeRichStatusFooter(true, start, nil, nil, ""); got != "" {
		t.Fatal("streaming card advertised completion")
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
