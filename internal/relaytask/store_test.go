package relaytask

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func openTest(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func request(s *Store, seq int64) Request {
	return Request{ID: NewID(), SourceNode: "source", TargetNode: s.Node, SourceProject: "a", TargetProject: "b", Generation: s.Generation, Sequence: seq, Message: "work"}
}

func TestAdmissionGapsDuplicateConflictAndPrunedReplay(t *testing.T) {
	s := openTest(t, t.TempDir())
	r := request(s, 9)
	task, created, err := s.Admit(r, false, nil)
	if err != nil || !created || task.State != "accepted" {
		t.Fatal(task, created, err)
	}
	if _, created, err = s.Admit(r, false, nil); err != nil || created {
		t.Fatal(created, err)
	}
	conflict := r
	conflict.Message = "different"
	if _, _, err = s.Admit(conflict, false, nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err = s.Finish(r.ID, "interrupted", "", "before dispatch", false); err != nil {
		t.Fatal(err)
	}
	if err = s.Prune(time.Now().Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Admit(r, false, nil); !errors.Is(err, ErrReplay) {
		t.Fatal(err)
	}
	if _, _, err = s.Admit(request(s, 8), false, nil); !errors.Is(err, ErrReplay) {
		t.Fatal(err)
	}
	if _, _, err = s.Admit(request(s, 15), false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFenceAndSubmitSerialize(t *testing.T) {
	s := openTest(t, t.TempDir())
	for seq := int64(1); seq < 30; seq++ {
		r := request(s, seq)
		var wg sync.WaitGroup
		var left, right *Task
		var e1, e2 error
		wg.Add(2)
		go func() { defer wg.Done(); left, _, e1 = s.Admit(r, false, nil) }()
		go func() { defer wg.Done(); right, _, e2 = s.Admit(r, true, nil) }()
		wg.Wait()
		if e1 != nil || e2 != nil || left.State != right.State {
			t.Fatal(left, right, e1, e2)
		}
	}
}

func TestRelayWaitingParentSurvivesRestartWithoutReexecution(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	parent := request(s, 1)
	route := Route{Project: "b", Session: "inbox"}
	if _, _, err = s.Admit(parent, false, func(t *Task) error { t.TargetRoute = route; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = s.Dispatch(parent.ID); err != nil {
		t.Fatal(err)
	}
	route.SupervisorID = parent.ID
	child, err := s.Allocate(Request{TargetProject: "c", TargetNode: "remote"}, route, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(parent.ID, "completed", "report", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Allocate(Request{TargetProject: "other"}, route, 0); !errors.Is(err, ErrSealed) {
		t.Fatal("late delegation admitted", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir)
	saved, err := s.Get(parent.ID)
	if err != nil || saved.State != "waiting_children" || saved.Text != "report" || len(saved.Children) != 1 || saved.Children[0] != child.ID {
		t.Fatal("lost parent dependency", err)
	}
	if err = s.Dispatch(parent.ID); !errors.Is(err, ErrSealed) {
		t.Fatal("parent dispatched again", err)
	}
}

func TestStoppedWorkerDoesNotReplayPendingNotification(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		name, delivery, want string
		stop, legacy         bool
	}{
		{"stopped", "pending", "suppressed", true, false},
		{"prior release", "pending", "suppressed", true, true},
		{"confirmed", "delivered", "delivered", true, false},
		{"send failed", "failed", "failed", true, false},
		{"lost receipt", "pending", "failed", false, false},
	}
	var ids []string
	for i, row := range rows {
		r := request(s, int64(i+1))
		ids = append(ids, r.ID)
		if _, _, err := s.Admit(r, false, func(task *Task) error {
			task.TargetRoute.Session = "receiver"
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Dispatch(r.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.Update(r.ID, func(task *Task) error {
			if row.stop {
				task.State = "stop_requested"
			}
			task.TargetChat = row.delivery
			if row.legacy {
				task.State, task.StopRequested = "interrupted", true
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !row.legacy {
			if err := s.Finish(r.ID, "interrupted", "", "test", false); err != nil {
				t.Fatal(err)
			}
			if saved, err := s.Get(r.ID); err != nil || row.stop && saved.TargetChat != row.want {
				t.Errorf("%s before restart: %+v, %v", row.name, saved, err)
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir)
	for i, row := range rows {
		saved, err := s.Get(ids[i])
		if err != nil || saved.State != "interrupted" || saved.TargetChat != row.want || saved.SourceChat != "pending" || saved.Attempts != 1 {
			t.Errorf("%s after restart: %+v, %v", row.name, saved, err)
		}
	}
}

func TestCrashBoundariesNewGenerationAndDurableDelivery(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, after, complete := request(s, 1), request(s, 2), request(s, 3)
	for _, r := range []Request{before, after, complete} {
		if _, _, err = s.Admit(r, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []Request{after, complete} {
		if err = s.Dispatch(r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Finish(complete.ID, "completed", "retained", "", false); err != nil {
		t.Fatal(err)
	}
	gen, node := s.Generation, s.Node
	_ = s.Close()
	s = openTest(t, dir)
	if s.Generation == gen || s.Node != node {
		t.Fatal("identity/generation recovery")
	}
	for _, tc := range []struct {
		r           Request
		state, text string
	}{{before, "failed_before_exec", ""}, {after, "unknown", ""}, {complete, "completed", "retained"}} {
		got, err := s.Get(tc.r.ID)
		if err != nil || got.State != tc.state || got.Text != tc.text {
			t.Fatal(got, err)
		}
	}
	old := request(s, 10)
	old.Generation = gen
	if _, _, err = s.Admit(old, false, nil); !errors.Is(err, ErrGeneration) {
		t.Fatal(err)
	}
}

func TestAllocatorSharedAcrossSourceProjectsAndRemoteWatermark(t *testing.T) {
	s := openTest(t, t.TempDir())
	req := Request{TargetNode: "other", TargetProject: "b", Generation: "g", SourceProject: "one"}
	a, err := s.Allocate(req, Route{}, 7)
	if err != nil {
		t.Fatal(err)
	}
	req.SourceProject = "two"
	b, err := s.Allocate(req, Route{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if a.Sequence != 8 || b.Sequence != 9 || a.Digest == b.Digest {
		t.Fatal(a, b)
	}
}

func TestFailedPersistenceNeverRepeatsExecution(t *testing.T) {
	s := openTest(t, t.TempDir())
	r := request(s, 1)
	if _, _, err := s.Admit(r, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(r.ID); err != nil {
		t.Fatal(err)
	}
	_ = s.db.Close()
	if err := s.Finish(r.ID, "completed", "side effect happened", "", false); err == nil {
		t.Fatal("false durable success")
	}
	if _, _, err := s.Admit(request(s, 2), false, nil); err == nil {
		t.Fatal("admitted while journal failed")
	}
}

func TestUnsentAllocationFailsBeforeExecutionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.Allocate(Request{TargetNode: "remote", TargetProject: "b", SourceProject: "a", Generation: "remote-generation"}, Route{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.Get(task.ID)
	if err != nil || got.State != "failed_before_exec" || got.DispatchStarted {
		t.Fatal(got, err)
	}
}
func TestExpiredRecordDoesNotBreakRestartOrAllowReplay(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.Allocate(Request{TargetNode: s.Node, TargetProject: "b", SourceProject: "a", Generation: s.Generation}, Route{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Admit(task.Request, false, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(task.ID, "completed", "result", "", false); err != nil {
		t.Fatal(err)
	}
	if err = s.Update(task.ID, func(t *Task) error { t.Expires = time.Now().Add(-time.Minute); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(task.ID); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, _, err = s.Admit(task.Request, false, nil); !errors.Is(err, ErrReplay) {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err = s.Prune(time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestDurableResultReadsAreIndependentAndRespectUpdatesExpiryAndPruning(t *testing.T) {
	// Journal fsync must not consume the fixture's readable lifetime. Virtual
	// time still exercises the real store and the cached result's expiry check.
	synctest.Test(t, testDurableResultReads)
}

func testDurableResultReads(t *testing.T) {
	s := openTest(t, t.TempDir())
	r := request(s, 1)
	r.Inputs = []File{{ID: "input"}}
	if _, _, err := s.Admit(r, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(r.ID, func(task *Task) error {
		task.Artifacts = []File{{ID: "artifact"}}
		task.DeliveredArtifacts = map[string]bool{"artifact": true}
		task.ToolConsent = &ToolConsent{ID: "origin", Scope: "exact-scope", Actor: "source-mode", Project: "a", Conversation: "s1", Mode: "yolo"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(r.ID, "completed", "fixed result", "", false); err != nil {
		t.Fatal(err)
	}
	first, err := s.Get(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	first.Text = "caller modification"
	first.Inputs[0].ID = "wrong input"
	first.Artifacts[0].ID = "wrong artifact"
	first.DeliveredArtifacts["artifact"] = false
	first.ToolConsent.Scope = "caller-modified"
	next, err := s.Get(r.ID)
	if err != nil || next.Text != "fixed result" || next.Inputs[0].ID != "input" || next.Artifacts[0].ID != "artifact" || !next.DeliveredArtifacts["artifact"] || next.ToolConsent == nil || next.ToolConsent.Scope != "exact-scope" {
		t.Fatal("caller changed the durable result", next, err)
	}
	if err = s.Update(r.ID, func(task *Task) error { task.SourceChat = "delivered"; return nil }); err != nil {
		t.Fatal(err)
	}
	next, err = s.Get(r.ID)
	if err != nil || next.SourceChat != "delivered" {
		t.Fatal("stale receipt", next, err)
	}
	if err = s.Update(r.ID, func(task *Task) error { task.Expires = time.Now().Add(20 * time.Millisecond); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(r.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, err = s.Get(r.ID); !errors.Is(err, ErrMissing) {
		t.Fatal("expired result remained readable", err)
	}
	second := request(s, 2)
	if _, _, err = s.Admit(second, false, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(second.ID, "completed", "pruned result", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(second.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Prune(time.Now().Add(8 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(second.ID); !errors.Is(err, ErrMissing) {
		t.Fatal("pruned result remained readable", err)
	}
}
