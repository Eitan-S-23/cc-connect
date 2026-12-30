package codex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestContextCleanupInterruptedProjectionCannotResume(t *testing.T) {
	home, name, _, db := contextCleanupFixture(t, "\n")
	before, _ := contextFixtureProjection(t, db, encryptedCleanupTestID)
	plan, err := analyzeCodexContext(context.Background(), home, encryptedCleanupTestID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := cleanCodexContext(context.Background(), home, encryptedCleanupTestID, plan.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(result.BackupPath + ".settled"); err != nil {
		t.Fatal(err)
	}
	for _, row := range before {
		if _, err := db.Exec("UPDATE thread_items SET item_json=? WHERE thread_id=? AND turn_id=? AND item_id=?", row["item_json"], encryptedCleanupTestID, row["turn_id"], row["item_id"]); err != nil {
			t.Fatal(err)
		}
	}
	updated, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{codexHome: home, workDir: home, cmd: "must-not-launch"}
	if _, err := a.AnalyzeSessionContext(context.Background(), encryptedCleanupTestID); !errors.Is(err, core.ErrSessionResumeUnsafe) || !strings.Contains(err.Error(), "interrupted") {
		t.Fatal("analysis ignored an interrupted mixed projection", err)
	}
	if _, err := a.StartContextMaintenance(context.Background(), encryptedCleanupTestID, ""); !errors.Is(err, core.ErrSessionResumeUnsafe) || !strings.Contains(err.Error(), result.BackupPath) {
		t.Fatal("mixed native history reached maintenance startup", err)
	}
	after, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(after, updated) {
		t.Fatal("read-only crash detection modified native history")
	}
}

func TestContextCleanupCoherentUnmarkedRepairIsReadOnlyUntilExplicitMaintenance(t *testing.T) {
	home, _, _, _ := contextCleanupFixture(t, "\n")
	plan, err := analyzeCodexContext(context.Background(), home, encryptedCleanupTestID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := cleanCodexContext(context.Background(), home, encryptedCleanupTestID, plan.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(result.BackupPath + ".settled"); err != nil {
		t.Fatal(err)
	}
	if err := reconcileContextRepair(context.Background(), home, encryptedCleanupTestID, false); err != nil {
		t.Fatal("consistent stores were rejected", err)
	}
	if _, err := os.Stat(result.BackupPath + ".settled"); !os.IsNotExist(err) {
		t.Fatal("read-only analysis wrote a repair receipt")
	}
	if err := reconcileContextRepair(context.Background(), home, encryptedCleanupTestID, true); err != nil {
		t.Fatal("explicit maintenance could not reconcile its receipt", err)
	}
	if data, err := os.ReadFile(result.BackupPath + ".settled"); err != nil || !bytes.HasSuffix(data, []byte("verified\n")) {
		t.Fatal("missing durable repair receipt", err)
	}
}

func TestContextCleanupRejectsForeignWorkspaceAndLinkedNativeHistory(t *testing.T) {
	home, name, original, _ := contextCleanupFixture(t, "\n")
	a := &Agent{codexHome: home, workDir: t.TempDir()}
	if _, err := a.AnalyzeSessionContext(context.Background(), encryptedCleanupTestID); !errors.Is(err, core.ErrSessionResumeUnsafe) {
		t.Fatal("another project could analyze the thread", err)
	}
	if _, err := a.CleanSessionContext(context.Background(), encryptedCleanupTestID, "revision"); !errors.Is(err, core.ErrSessionResumeUnsafe) {
		t.Fatal("another project could clean the thread", err)
	}
	after, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatal("foreign-workspace cleanup wrote the history")
	}
	link := filepath.Join(t.TempDir(), "linked-home")
	if err := os.Symlink(home, link); err != nil {
		t.Logf("symlink creation unavailable: %v", err)
		return
	}
	// The explicitly configured home may itself be canonicalized, but linked
	// descendants may never redirect selected history or repair outputs.
	target := filepath.Join(home, "repair-backups")
	if err := os.Symlink(t.TempDir(), target); err != nil {
		t.Logf("backup symlink creation unavailable: %v", err)
		return
	}
	if _, err := analyzeCodexContext(context.Background(), home, encryptedCleanupTestID); err == nil {
		t.Fatal("linked cleanup output was accepted")
	}
}
