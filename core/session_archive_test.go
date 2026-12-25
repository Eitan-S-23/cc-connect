package core

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSessionManager_ConcurrentSaveReloadPreservesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	sm := NewSessionManager(path)
	const chats, messages = 8, 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range chats {
		key := fmt.Sprintf("test:chat-%d", i)
		s := sm.GetOrCreateActive(key)
		s.SetAgentSessionID("thread-"+key, "test")
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := range messages {
				s.AddHistory("user", fmt.Sprintf("%s-%d", key, j))
				sm.Save()
			}
		}()
	}
	close(start)
	wg.Wait()
	// A final Save here would mask a stale concurrent writer.
	reloaded := NewSessionManager(path)
	for i := range chats {
		key := fmt.Sprintf("test:chat-%d", i)
		s := reloaded.FindByID(reloaded.ActiveSessionID(key))
		if s == nil || s.GetAgentSessionID() != "thread-"+key || s.HistoryLen() != messages {
			t.Fatalf("missing conversation or messages for %s", key)
		}
		for j, entry := range s.GetHistory(0) {
			if entry.Content != fmt.Sprintf("%s-%d", key, j) {
				t.Fatalf("wrong message %d for %s", j, key)
			}
		}
	}
}

func TestSessionArchive_DirectoryResetSurvivesReload(t *testing.T) {
	for _, id := range []string{"old-thread", ""} {
		t.Run("id="+id, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sessions.json")
			a := &stubWorkDirAgent{workDir: t.TempDir()}
			e := NewEngine("test", a, nil, path, LangEnglish)
			defer e.cancel()
			key := "test:owner"
			s := e.sessions.NewSession(key, "Before reset")
			s.SetAgentSessionID(id, a.Name())
			s.SetActiveProvider("original")
			s.AddHistory("user", "keep this requirement")
			if errMsg, _ := e.dirApply(a, e.sessions, key, key, []string{t.TempDir()}); errMsg != "" {
				t.Fatal(errMsg)
			}
			sm := NewSessionManager(path)
			active := sm.GetOrCreateActive(key)
			if active.GetAgentSessionID() != "" || active.HistoryLen() != 0 || active.hasRecoveryContext() {
				t.Fatal("active session retained old context after directory change")
			}
			list, err := e.listSessionsForChat(a, sm, key)
			if err != nil || len(list) != 1 || list[0].Summary != "Before reset" {
				t.Fatalf("archive missing from /list after reload: %+v, %v", list, err)
			}
			old := findRecordedSession(sm, key, list[0].ID)
			if old == nil || old == active || old.GetAgentSessionID() != id || old.GetActiveProvider() != "original" || old.HistoryLen() != 1 || old.GetHistory(0)[0].Content != "keep this requirement" {
				t.Fatal("archived conversation is incomplete")
			}
			if rows := appendRecordedSessions(nil, sm, "test:other"); len(rows) != 0 {
				t.Fatal("another chat saw archived history")
			}
		})
	}
}

func TestSessionArchive_PendingRecoveryIsNotEmpty(t *testing.T) {
	sm := NewSessionManager("")
	s := sm.NewSession("test:one", "pending")
	s.RecoveryContext = "unconsumed"
	sm.NewSession("test:one", "blank")
	sm.PruneEmptySessions()
	if sm.FindByID(s.ID) == nil {
		t.Fatal("empty-session cleanup discarded pending context")
	}
}

func TestSessionArchive_ListMergesRecordedAndNative(t *testing.T) {
	sm := NewSessionManager("")
	old := sm.NewSession("key", "old local")
	old.AddHistory("user", "old")
	old.UpdatedAt = time.Unix(1, 0)
	s := sm.NewSession("key", "default")
	s.AddHistory("user", "password: do-not-display")
	s.AddHistory("user", "Recent local question")
	native := AgentSessionInfo{ID: "native", Summary: "older", ModifiedAt: time.Unix(1, 0)}
	rows := appendRecordedSessions([]AgentSessionInfo{native, native}, sm, "key")
	if len(rows) != 3 || rows[0].ID != native.ID || rows[1].ID != recordedSessionID(s) || rows[1].Summary != "Recent local question" || rows[2].ID != recordedSessionID(old) {
		t.Fatalf("want one native row then newest local conversations first: %+v", rows)
	}
}

func TestSessionArchive_ListCardBindsOriginalRow(t *testing.T) {
	a := &stubListAgent{sessions: []AgentSessionInfo{{ID: "thread-a"}, {ID: "thread-b"}}}
	e := NewEngine("test", a, nil, "", LangEnglish)
	defer e.cancel()
	const key = "test:owner"
	card, err := e.renderListCard(key, 1)
	if err != nil {
		t.Fatal(err)
	}
	var action string
	for _, el := range card.Elements {
		if item, ok := el.(CardListItem); ok && item.BtnText == "#1" {
			action = item.BtnValue
		}
	}
	if !strings.HasPrefix(action, "act:/switch ") || len(action) > 64 {
		t.Fatalf("invalid switch action %q", action)
	}
	a.sessions[0], a.sessions[1] = a.sessions[1], a.sessions[0]
	e.handleCardNav(action, key)
	if got := e.sessions.GetOrCreateActive(key).GetAgentSessionID(); got != "thread-a" {
		t.Fatalf("reordered list switched to %q", got)
	}
	a.sessions = a.sessions[:1]
	fresh := e.sessions.NewSession(key, "fresh")
	e.handleCardNav(action, key)
	if e.sessions.GetOrCreateActive(key) != fresh {
		t.Fatal("missing row selected an unrelated session")
	}
}
