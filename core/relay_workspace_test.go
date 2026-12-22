package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type relayWorkspaceAgent struct {
	*liveTestAgent
	dir    string
	clones chan string
}

func (a *relayWorkspaceAgent) GetWorkDir() string { return a.dir }
func (*relayWorkspaceAgent) RelayExecutionPresets() []string {
	return []string{RelayReadOnly, RelayWorkspace}
}
func (a *relayWorkspaceAgent) NewRelayExecutionAgent(string) (Agent, error) {
	a.clones <- a.dir
	return &relayWorkspaceAgent{liveTestAgent: &liveTestAgent{session: a.session}, dir: a.dir, clones: a.clones}, nil
}

type relayFullOnlyWorkspaceAgent struct{ *relayWorkspaceAgent }

func (*relayFullOnlyWorkspaceAgent) RelayExecutionPresets() []string {
	return []string{RelayFullAccess}
}

func TestRelayTaskWorkspaceRejectsUnsupportedPresetBeforeReconstruction(t *testing.T) {
	f := newLiveFixture(t)
	root := normalizeWorkspacePath(t.TempDir())
	f.b.agent = &relayFullOnlyWorkspaceAgent{&relayWorkspaceAgent{liveTestAgent: f.agent, dir: root}}
	f.b.SetBaseWorkDir(root)
	f.setup()
	r := f.request()
	r.Async, r.Limit, r.Workspace = true, RelayWorkspace, "."
	_, err := f.rm.Send(t.Context(), r)
	if err == nil || !strings.Contains(err.Error(), "execution preset is not supported") {
		t.Fatalf("unsupported preset reached workspace reconstruction: %v", err)
	}
	tasks, listErr := f.rm.tasks.List()
	if listErr != nil || len(tasks) != 1 || tasks[0].State != "failed_before_exec" || tasks[0].Attempts != 0 {
		t.Fatalf("unsupported task executed or remained active: tasks=%v err=%v", tasks, listErr)
	}
	if f.b.workspacePool != nil || f.agent.starts.Load() != 0 {
		t.Fatal("unsupported preset reconstructed a workspace or started a native session")
	}
	if !f.b.relayActivity.reserve() {
		t.Fatal("unsupported workspace retained the target reservation")
	}
	f.b.relayActivity.release()
}

func TestRelayTaskWorkspaceStartsAgentInSelectedDirectory(t *testing.T) {
	for _, rootSource := range []string{"configured", "agent"} {
		t.Run(rootSource, func(t *testing.T) {
			f := newLiveFixture(t)
			root := t.TempDir()
			selected := filepath.Join(root, ".worktrees", "review")
			if err := os.MkdirAll(selected, 0700); err != nil {
				t.Fatal(err)
			}
			selected = normalizeWorkspacePath(selected)
			clones := make(chan string, 1)
			if rootSource == "agent" {
				f.b.agent = &relayWorkspaceAgent{liveTestAgent: f.agent, dir: root, clones: clones}
			} else {
				f.b.SetBaseWorkDir(root)
			}
			f.b.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
			ws := f.b.workspacePool.GetOrCreate(selected)
			ws.agent = &relayWorkspaceAgent{liveTestAgent: f.agent, dir: selected, clones: clones}
			ws.sessions = NewSessionManager("", f.b.relayActivity)
			f.setup()
			r := f.request()
			r.Async, r.Limit, r.Workspace = true, RelayWorkspace, filepath.Join(".worktrees", "review")
			response, err := f.rm.Send(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			liveAwaitPrompt(t, f.as)
			if got := <-clones; got != selected {
				t.Fatalf("receiver started in %q, want %q", got, selected)
			}
			task, err := f.rm.tasks.Get(response.TaskID)
			if err != nil || task.ExecutionWorkDir != selected || task.ExecutionBoundary != RelayWorkspace {
				t.Fatal("execution receipt did not record the selected boundary", task, err)
			}
			if f.agent.starts.Load() != 0 {
				t.Fatal("daily receiver was started instead of an isolated workspace clone")
			}
			f.as.events <- Event{Type: EventResult, Done: true, Content: "selected workspace complete"}
			liveWait(t, func() bool {
				saved, err := f.rm.tasks.Get(response.TaskID)
				return err == nil && saved.State == "completed"
			})
		})
	}
}

func TestRelayTaskWorkspaceRejectionIsTerminalAndReleasesReservation(t *testing.T) {
	for _, unsafe := range []string{"..", "missing", "full"} {
		t.Run(unsafe, func(t *testing.T) {
			f := newLiveFixture(t)
			f.b.SetBaseWorkDir(t.TempDir())
			f.setup()
			r := f.request()
			r.Limit, r.Workspace = RelayWorkspace, unsafe
			if unsafe == "full" {
				r.Limit, r.Workspace = RelayFullAccess, "."
			}
			if _, err := f.rm.Send(t.Context(), r); err == nil {
				t.Fatal("unsafe or unsupported workspace was accepted")
			}
			tasks, err := f.rm.tasks.List()
			if err != nil || len(tasks) != 1 || tasks[0].State != "failed_before_exec" || tasks[0].Attempts != 0 {
				t.Fatal("admission failure left a nonterminal or executed task", tasks, err)
			}
			if f.agent.starts.Load() != 0 || f.b.workspacePool != nil {
				t.Fatal("rejected task initialized a workspace or started a receiver")
			}
			if !f.b.relayActivity.reserve() {
				t.Fatal("rejected task retained the project reservation")
			}
			f.b.relayActivity.release()
		})
	}
}
