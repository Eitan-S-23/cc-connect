package main

import (
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestOrderEnginesForStartup_PrioritizesRestartProject(t *testing.T) {
	dir := t.TempDir()
	e1 := core.NewEngine("claude1", nil, nil, filepath.Join(dir, "s1.json"), core.LangEnglish)
	e2 := core.NewEngine("codex1", nil, nil, filepath.Join(dir, "s2.json"), core.LangEnglish)
	e3 := core.NewEngine("agy4", nil, nil, filepath.Join(dir, "s3.json"), core.LangEnglish)

	orig := []*core.Engine{e1, e2, e3}
	ordered := orderEnginesForStartup(orig, "agy4")

	if len(ordered) != 3 {
		t.Fatalf("len = %d, want 3", len(ordered))
	}
	want := []string{"agy4", "claude1", "codex1"}
	for i, w := range want {
		if ordered[i].ProjectName() != w {
			t.Fatalf("ordered[%d] = %q, want %q", i, ordered[i].ProjectName(), w)
		}
	}
	// Original slice order must remain untouched.
	if orig[0].ProjectName() != "claude1" || orig[2].ProjectName() != "agy4" {
		t.Fatalf("original slice was mutated")
	}
}

func TestPeekRestartNotifyProject(t *testing.T) {
	dir := t.TempDir()
	if got := core.PeekRestartNotifyProject(dir); got != "" {
		t.Fatalf("empty dir: got %q, want empty", got)
	}
	if err := core.SaveRestartNotify(dir, core.RestartRequest{
		Project:       "agy4",
		Platform:      "feishu",
		SessionKey:    "feishu:c:u",
		TargetVersion: "fork-v1.5.1-beta.38+feishu-startup.1",
	}); err != nil {
		t.Fatalf("SaveRestartNotify: %v", err)
	}
	if got := core.PeekRestartNotifyProject(dir); got != "agy4" {
		t.Fatalf("got %q, want agy4", got)
	}
	// Peek must not consume the file.
	if got := core.PeekRestartNotifyProject(dir); got != "agy4" {
		t.Fatalf("second peek got %q, want agy4", got)
	}
}
