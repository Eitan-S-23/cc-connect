package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// The helper runs the actual Engine, journal, peer listener and file store in
// another OS process. Only the external model and messaging API are stubs.
func TestRelayDaemonProcessHelper(t *testing.T) {
	if os.Getenv("RELAY_ISOLATED_TEST_HELPER") != "1" {
		t.Skip("subprocess helper")
	}
	f := newLiveFixture(t)
	f.setup()
	f.b.SetBaseWorkDir(t.TempDir())
	f.rm.SetTimeout(time.Millisecond)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(f.rm.peers)
	defer server.Close()
	if err := f.rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "127.0.0.1:0", URL: server.URL, TrustedProxy: true}); err != nil {
		t.Fatal(err)
	}
	invite, err := f.rm.peers.Invite(relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"invitation": invite, "certificate": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]string
		if err = json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		var value any
		var problem error
		switch req["op"] {
		case "approve":
			problem = f.rm.peers.Approve(req["id"], "parent", true, func(relaypeer.Owner, []relaypeer.Scope) error { return nil })
		case "complete":
			prompt := liveAwaitPrompt(t, f.as)
			if !strings.Contains(prompt, "Input ") {
				problem = fmt.Errorf("input not staged: %s", prompt)
				break
			}
			file := filepath.Join(f.b.baseWorkDir, "output.txt")
			problem = os.WriteFile(file, []byte("child output snapshot"), 0600)
			if problem == nil {
				value, problem = f.rm.ExportArtifact("b", "test:b-chat:admin", req["task"], file)
			}
			if problem == nil {
				f.as.events <- Event{Type: EventResult, Content: "child completion", Done: true}
			}
		case "bind":
			problem = f.rm.bindRemote(context.Background(), "b", relayInbox{"test", "test:b-chat:admin", "admin"}, "b@parent")
		case "send":
			value, problem = f.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@parent", SessionKey: "test:b-chat:admin", Message: "child reverse task"})
		case "query":
			value, problem = f.rm.QueryTask("b", "test:b-chat:admin", req["task"])
		default:
			problem = fmt.Errorf("unknown test command")
		}
		response := map[string]any{"value": value}
		if problem != nil {
			response["error"] = problem.Error()
		}
		_ = encoder.Encode(response)
	}
}
func TestRelayTwoDaemonProcessesBidirectionalTasksAndFiles(t *testing.T) {
	parent := newLiveFixture(t)
	parent.setup()
	parent.b.SetBaseWorkDir(t.TempDir())
	if err := parent.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	parent.rm.SetTimeout(time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRelayDaemonProcessHelper$", "-test.timeout=25s")
	cmd.Env = append(os.Environ(), "RELAY_ISOLATED_TEST_HELPER=1")
	var logs bytes.Buffer
	cmd.Stderr = &logs
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("isolated daemon: %v\n%s", err, logs.String())
		}
	})
	decode := json.NewDecoder(stdout)
	encode := json.NewEncoder(stdin)
	var hello struct {
		Invitation  string
		Certificate []byte
	}
	if err = decode.Decode(&hello); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(hello.Certificate) {
		t.Fatal("test CA missing")
	}
	parent.rm.peers.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	i, err := parent.rm.peers.Probe(ctx, hello.Invitation)
	if err != nil {
		t.Fatal(err)
	}
	grants := []relaypeer.Scope{{Source: "b", Target: "b", Operations: []string{"submit", "query", "stop", "input", "artifact"}}}
	if _, err = parent.rm.peers.Claim(ctx, i, grants); err != nil {
		t.Fatal(err)
	}
	call := func(req map[string]string, out any) {
		t.Helper()
		if err := encode.Encode(req); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Value json.RawMessage
			Error string
		}
		if err := decode.Decode(&response); err != nil {
			t.Fatal(err)
		}
		if response.Error != "" {
			t.Fatal(response.Error)
		}
		if out != nil {
			if err := json.Unmarshal(response.Value, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call(map[string]string{"op": "approve", "id": i.ID}, nil)
	if _, err = parent.rm.peers.CompletePair(ctx, i, "child"); err != nil {
		t.Fatal(err)
	}
	liveWait(t, func() bool { return parent.rm.peers.Online(i.Node) })
	if err = parent.rm.bindRemote(ctx, "b", relayInbox{"test", "test:b-chat:admin", "admin"}, "b@child"); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(input, []byte("process input"), 0600); err != nil {
		t.Fatal(err)
	}
	response, err := parent.rm.Send(ctx, RelayRequest{From: "b", To: "b@child", SessionKey: "test:b-chat:admin", Message: "process task", InputPaths: []string{input}})
	if err != nil {
		t.Fatal(err)
	}
	call(map[string]string{"op": "complete", "task": response.TaskID}, nil)
	liveWait(t, func() bool {
		task, err := parent.rm.QueryTask("b", "test:b-chat:admin", response.TaskID)
		return err == nil && task.SourceReceived
	})
	var paths map[string]string
	deadline := time.Now().Add(5 * time.Second)
	for {
		paths, err = parent.rm.ArtifactPaths(ctx, "b", "test:b-chat:admin", response.TaskID)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil || string(b) != "child output snapshot" {
			t.Fatal(string(b), err)
		}
	}
	if len(paths) != 1 {
		t.Fatal("artifact missing")
	}
	if err = parent.rm.peers.SetGrants(i.Node, grants, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	call(map[string]string{"op": "bind"}, nil)
	var reverse RelayResponse
	call(map[string]string{"op": "send"}, &reverse)
	if prompt := liveAwaitPrompt(t, parent.as); !strings.Contains(prompt, "child reverse task") {
		t.Fatal(prompt)
	}
	parent.as.events <- Event{Type: EventResult, Content: "parent reverse result", Done: true}
	deadline = time.Now().Add(5 * time.Second)
	for {
		var result struct{ State, Text string }
		call(map[string]string{"op": "query", "task": reverse.TaskID}, &result)
		if result.State == "completed" {
			if result.Text != "parent reverse result" {
				t.Fatal(result)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reverse result not delivered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
