package core

import (
	"path/filepath"
	"testing"
)

func TestSessionOriginNewExistingAndReboundArePersistedWithoutInventingForks(t *testing.T) {
	name := filepath.Join(t.TempDir(), "sessions.json")
	sm := NewSessionManager(name)
	s := sm.NewSession("chat", "new")
	if s.CreationSource != "new" {
		t.Fatal("new origin missing")
	}
	s.SetAgentSessionID("original", "codex")
	s.SetAgentSessionID("replacement", "codex")
	sm.Save()
	reloaded := NewSessionManager(name)
	row := reloaded.FindByID(s.ID)
	if row.CreationSource != "new" || row.NativeReboundFrom != "original" {
		t.Fatal("creation or native rebind diagnostic was lost")
	}
	existing := sm.SwitchToAgentSession("other-chat", "existing-id", "codex", "existing")
	if existing.CreationSource != "existing_native" {
		t.Fatal("an imported native conversation was marked as independently new")
	}
	if sm.NewSideSession("side-chat", "run").CreationSource != "side_run" {
		t.Fatal("side-run origin missing")
	}
}

func TestSessionOriginRecoveryAndHandoffCopiesStayDistinct(t *testing.T) {
	for _, source := range []string{"original-thread", "handoff:source:s1"} {
		t.Run(source, func(t *testing.T) {
			sm := NewSessionManager(filepath.Join(t.TempDir(), "sessions.json"))
			active := sm.NewSession("chat", "active")
			active.SetAgentSessionID("active-thread", "codex")
			fresh := sm.newRecoverySession("chat", active, "active-thread", recoveryTarget{ID: source}, SessionRecoveryContext{Text: "readable snapshot"}, active.GetExplicitActivatedAt())
			if fresh == nil {
				t.Fatal("recovery did not prepare")
			}
			fresh.UnlockWithoutUpdate(fresh.lockGen)
			kind := "recover_copy"
			if source != "original-thread" {
				kind = "handoff_copy"
			}
			if fresh.CreationSource != kind || fresh.RecoveredFrom != source || fresh.NativeReboundFrom != "" {
				t.Fatal("copied recovery was represented as a native parent-file reference")
			}
		})
	}
}
