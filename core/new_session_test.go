package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type archiveJourneyAgent struct {
	mu        sync.Mutex
	listing   string
	localOnly bool
	starts    []string
	ids       []string
}

func (a *archiveJourneyAgent) Name() string { return "archive-journey" }
func (a *archiveJourneyAgent) Stop() error  { return nil }
func (a *archiveJourneyAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, id)
	if !a.localOnly && id == "" {
		id = fmt.Sprintf("archive-thread-%d", len(a.starts))
		a.ids = append(a.ids, id)
	}
	return &recoveryTestSession{cujAgentSession: newCUJAgentSession(), id: id}, nil
}
func (a *archiveJourneyAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.listing == "error" {
		return nil, errors.New("native list temporarily unavailable")
	}
	var result []AgentSessionInfo
	if a.listing == "native" {
		for _, id := range a.ids {
			result = append(result, AgentSessionInfo{ID: id, Summary: "Native " + id, MessageCount: 2, ModifiedAt: time.Now()})
		}
	}
	return result, nil
}

func runNewSessionArchiveJourney(t *testing.T) {
	for _, mode := range []string{"native", "empty", "error", "local-only"} {
		t.Run(mode, func(t *testing.T) {
			a := &archiveJourneyAgent{listing: mode, localOnly: mode == "local-only"}
			store := filepath.Join(t.TempDir(), "sessions.json")
			p := &stubPlatformEngine{n: "test"}
			e := NewEngine("archive", a, []Platform{p}, store, LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			key := "test:owner"
			sequence := 0
			send := func(content string) string {
				t.Helper()
				sequence++
				p.clearSent()
				e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", UserID: "owner", MessageID: fmt.Sprint(sequence), Content: content, ReplyCtx: "ctx"})
				waitAttentionSessionIdle(t, e, key)
				return strings.Join(p.getSent(), "\n")
			}
			send("ORIGINAL_ARCHIVE_REQUIREMENT")
			original := e.sessions.GetOrCreateActive(key)
			id, backendID := original.ID, original.GetAgentSessionID()
			original.SetName("Original archived conversation")
			e.sessions.SetSessionName(recordedSessionID(original), "Original archived conversation")
			for round := 0; round < 2; round++ {
				if text := send("/list"); !strings.Contains(text, "Original archived conversation") {
					t.Fatalf("original conversation missing before /new: %s", text)
				}
				send("/new Fresh conversation")
				fresh := e.sessions.GetOrCreateActive(key)
				if fresh.ID == id || fresh.GetAgentSessionID() != "" || fresh.HistoryLen() != 0 {
					t.Fatal("new conversation inherited the archived context")
				}
				if original.GetAgentSessionID() != backendID || original.HistoryLen() < 2 {
					t.Fatal("REGRESSION: /new discarded the archived conversation")
				}
				if text := send("/list"); !strings.Contains(text, "Original archived conversation") {
					t.Fatalf("/new hid the archived conversation: %s", text)
				}
				send("FRESH_ONLY_MESSAGE")
				a.mu.Lock()
				startID := a.starts[len(a.starts)-1]
				a.mu.Unlock()
				if startID != "" {
					t.Fatalf("new turn resumed an old backend: %s", startID)
				}
				if err := e.Stop(); err != nil {
					t.Fatal(err)
				}
				p = &stubPlatformEngine{n: "test"}
				e = NewEngine("archive", a, []Platform{p}, store, LangEnglish)
				if text := send("/list"); !strings.Contains(text, "Original archived conversation") {
					t.Fatalf("restart hid the archived conversation: %s", text)
				}
				send("/switch Original archived conversation")
				original = e.sessions.GetOrCreateActive(key)
				if original.ID != id || original.GetAgentSessionID() != backendID {
					t.Fatal("switch did not restore the exact recorded conversation")
				}
				if text := send("/history 100"); !strings.Contains(text, "ORIGINAL_ARCHIVE_REQUIREMENT") || strings.Contains(text, "FRESH_ONLY_MESSAGE") {
					t.Fatalf("archived history was lost or polluted: %s", text)
				}
				card, err := e.renderListCard(key, 1)
				if err != nil || !strings.Contains(card.RenderText(), "Original archived conversation") {
					t.Fatalf("card cannot show the archived conversation: %v", err)
				}
			}
		})
	}
}
