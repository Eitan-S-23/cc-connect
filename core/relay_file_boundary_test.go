package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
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

func TestRelayRevokedTaskCannotBorrowReplacementBindingForResults(t *testing.T) {
	n := newManagedNetworkTest(t, 2, 0, 0, 1, 0)
	n.advance(t, n.source)
	n.source.syncBindingCommit(context.Background(), batchState(t, n.source).Edges[n.id])
	file := filepath.Join(t.TempDir(), "result.txt")
	if err := os.WriteFile(file, []byte("private artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	artifact, err := n.target.files.Snapshot(relayfiles.Owner{Node: n.source.tasks.Node, Source: "b", Target: "b"}, file)
	if err != nil {
		t.Fatal(err)
	}
	req := relaytask.Request{ID: relaytask.NewID(), SourceNode: n.source.tasks.Node, TargetNode: n.target.tasks.Node, SourceProject: "b", TargetProject: "b", Generation: n.target.tasks.Generation, Sequence: 1, Message: "completed fixture", BindingID: n.id, Preset: RelayReadOnly}
	if _, _, err := n.target.tasks.Admit(req, false, func(task *relaytask.Task) error {
		task.State, task.Text = "completed", "private result"
		task.Artifacts = []relaytask.File{artifact.File}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check := func(allowed bool) {
		t.Helper()
		for _, op := range []string{"query", "stop", "result_ack", "result_text", "file_read"} {
			wire := relayWireRequest{Source: "b", Target: "b", ID: req.ID, BindingID: "replacement"}
			if op == "file_read" {
				wire.ID, wire.Task.ID = artifact.ID, req.ID
			}
			err := n.source.peers.Call(context.Background(), n.target.tasks.Node, op, wire, nil)
			if (err == nil) != allowed {
				t.Fatalf("%s allowed=%v, want %v: %v", op, err == nil, allowed, err)
			}
		}
	}
	check(true)
	if err := n.target.peers.SetGrants(n.source.tasks.Node, []relaypeer.Scope{
		{Source: "b", Target: "b", BindingID: "replacement", Preset: RelayReadOnly, Operations: []string{"submit", "query", "stop", "input", "artifact"}},
	}, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	check(false)
}
