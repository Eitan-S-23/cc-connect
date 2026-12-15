package codex

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestCodexSpeedExecResumesWithLatestTier(t *testing.T) {
	a := &Agent{workDir: t.TempDir(), activeIdx: -1}
	s, err := a.StartSession(context.Background(), "original-thread")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, step := range []struct{ mode, tier string }{
		{"", ""}, {"fast", "priority"}, {"ultrafast", "ultrafast"}, {"standard", "default"},
	} {
		a.SetSpeedMode(step.mode)
		args := s.(*codexSession).buildExecArgs("continue", nil)
		if !containsSequence(args, []string{"exec", "resume"}) || !containsSequence(args, []string{"original-thread", "--json", "-"}) {
			t.Fatalf("lost thread: %v", args)
		}
		if step.tier != "" && !containsSequence(args, []string{"-c", fmt.Sprintf("service_tier=%q", step.tier)}) {
			t.Fatalf("wrong speed arguments: %v", args)
		}
		if step.tier == "" && strings.Contains(strings.Join(args, " "), "service_tier=") {
			t.Fatal("unset speed overwrote CLI configuration")
		}
	}
}

func TestCodexSpeedAppServerSteerKeepsActiveTier(t *testing.T) {
	a := &Agent{speedMode: "fast"}
	s, stdin := newSendTestSession(t, "")
	s.nextSpeedMode = a.GetSpeedMode
	request, err := sendAndRespond(t, s, stdin, "first", map[string]any{"turn": map[string]any{"id": "first"}})
	if err != nil || request.Params["serviceTier"] != "priority" {
		t.Fatalf("first turn: %+v, %v", request, err)
	}
	a.SetSpeedMode("ultrafast")
	stdin.mu.Lock()
	stdin.buf.Reset()
	stdin.mu.Unlock()
	request, err = sendAndRespond(t, s, stdin, "steer", map[string]any{"turnId": "first"})
	if err != nil || request.Method != "turn/steer" || request.Params["serviceTier"] != nil {
		t.Fatalf("speed changed current turn: %+v, %v", request, err)
	}
	s.handleNotification("turn/completed", notificationProbe(t, map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": "first", "status": "completed"}}))
	for i, mode := range []string{"ultrafast", "standard"} {
		a.SetSpeedMode(mode)
		stdin.mu.Lock()
		stdin.buf.Reset()
		stdin.mu.Unlock()
		id := fmt.Sprint(i)
		request, err = sendAndRespond(t, s, stdin, "next", map[string]any{"turn": map[string]any{"id": id}})
		if err != nil || request.Method != "turn/start" || request.Params["serviceTier"] != speedServiceTier(mode) || request.Params["threadId"] != "thread-1" {
			t.Fatalf("next turn: %+v, %v", request, err)
		}
		s.handleNotification("turn/completed", notificationProbe(t, map[string]any{"threadId": "thread-1", "turn": map[string]any{"id": id, "status": "completed"}}))
	}
}

func TestCodexSpeedStartSessionAndWorkspaceOptions(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{cmd: bin, cliExtraArgs: []string{"-test.run=^TestCodexReasoningCLIHelper$", "--"},
		workDir: t.TempDir(), backend: "app_server", appServerURL: "stdio://", speedMode: "fast", activeIdx: -1,
		configEnv: []string{"CC_CONNECT_REASONING_HELPER=app_server", "GORACE=atexit_sleep_ms=0"}}
	s, err := a.StartSession(context.Background(), "original-thread")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if !containsSequence(s.(*appServerSession).cliExtraArgs, []string{"-c", `service_tier="priority"`}) {
		t.Fatal("startup did not inherit selected speed")
	}
	for _, mode := range []string{"ultrafast", "standard"} {
		a.SetSpeedMode(mode)
		if err := s.Send("continue", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		finished := false
		var output string
		deadline := time.After(3 * time.Second)
		for !finished {
			select {
			case event := <-s.Events():
				if event.Type == core.EventError {
					t.Fatalf("turn failed: %v", event.Error)
				}
				output += event.Content
				finished = event.Type == core.EventResult
			case <-deadline:
				t.Fatal("speed turn did not complete")
			}
		}
		if !strings.Contains(output, "TIER="+speedServiceTier(mode)) || s.CurrentSessionID() != "original-thread" {
			t.Fatalf("tier/thread did not reach app-server: %s", output)
		}
	}
	if a.WorkspaceAgentOptions()["speed"] != "standard" {
		t.Fatal("workspace derivation lost speed")
	}
	if _, err := New(map[string]any{"speed": "turbo"}); err == nil {
		t.Fatal("invalid speed accepted")
	}
}
