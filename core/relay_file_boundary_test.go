package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayIsolatedTaskExportsOnlyItsOwnWorkspaceAndTaskSession(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.SetLiveEnabled(true); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	f.b.SetBaseWorkDir(workspace)
	f.b.agent = &relayPresetTestAgent{liveTestAgent: f.agent, clones: make(chan *liveTestAgent, 1)}
	a := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	b := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(a.Session)
	f.b.sessions.GetOrCreateActive(b.Session)
	batch, err := f.rm.createBindingBatch(a, []relayProjectRef{{Node: f.rm.tasks.Node, Project: "b"}}, "forward", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.rm.confirmBindingBatch(batch.ID, a, false); err != nil {
		t.Fatal(err)
	}
	if err = f.rm.approveBindingEdge(batch.Edges[0], b, true); err != nil {
		t.Fatal(err)
	}
	f.rm.pollBindingEdges()
	done := make(chan error, 1)
	go func() {
		_, err := f.rm.Send(context.Background(), RelayRequest{From: "a", To: "b", SessionKey: a.Session, Message: "export test"})
		done <- err
	}()
	liveAwaitPrompt(t, f.as)
	tasks, err := f.rm.tasks.List()
	if err != nil || len(tasks) != 1 {
		t.Fatal("expected one task", err)
	}
	id := tasks[0].ID
	session := "relay-execution:" + id
	inside := filepath.Join(workspace, "report.txt")
	outside := filepath.Join(t.TempDir(), "private.txt")
	for _, path := range []string{inside, outside} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.rm.ExportArtifact("b", b.Session, id, inside); err == nil {
		t.Fatal("daily chat inherited isolated task export authority")
	}
	if _, err := f.rm.ExportArtifact("b", session, id, outside); err == nil {
		t.Fatal("task exported a path outside its workspace")
	}
	if _, err := f.rm.ExportArtifact("b", session, id, inside); err != nil {
		t.Fatal(err)
	}
	f.as.events <- Event{Type: EventResult, Content: "exported", Done: true}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
