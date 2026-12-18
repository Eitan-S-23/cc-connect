package core

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func TestRelayRecoveryDoesNotFenceAnActiveSubmit(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	req := relayWireRequest{Source: "b", Target: "b"}
	var desc remoteDescription
	if err := left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "describe", req, &desc); err != nil {
		t.Fatal(err)
	}
	// Pause a source sender at the durable SendStarted boundary, before its
	// submit reaches the wire. A concurrent recovery sweep must leave it alone.
	lock := &sync.Mutex{}
	lock.Lock()
	defer lock.Unlock()
	left.rm.peersMu.Lock()
	left.rm.submitLocks[right.rm.peers.Node()+"\nb"] = lock
	left.rm.peersMu.Unlock()
	task, err := left.rm.tasks.Allocate(relaytask.Request{Ceiling: RelayFullAccess, SourceProject: "b", TargetProject: "b", TargetNode: right.rm.peers.Node(), Generation: desc.Generation, InboxGeneration: desc.Inbox, Message: "active submit"}, relaytask.Route{}, desc.HighWater)
	if err != nil {
		t.Fatal(err)
	}
	if err = left.rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.SendStarted = true; t.State = "submitting"; return nil }); err != nil {
		t.Fatal(err)
	}
	// Let the real periodic recovery worker make two sweeps while this sender
	// still owns the submit boundary; do not call that worker concurrently.
	time.Sleep(2100 * time.Millisecond)
	if _, err = right.rm.tasks.Get(task.ID); err == nil {
		t.Fatal("recovery fenced an in-flight source submission")
	}
	req.Task = task.Request
	var result relayWireResult
	if err = left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "submit", req, &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "accepted" && result.State != "running" {
		t.Fatal("live submission was rejected", result.State)
	}
	liveAwaitPrompt(t, right.as)
	right.as.events <- Event{Type: EventResult, Content: "active submission completed", Done: true}
}

func connectFixtures(t *testing.T, left, right *liveFixture, delay ...*atomic.Int64) {
	t.Helper()
	for _, f := range []*liveFixture{left, right} {
		f.command(f.b, f.pb, "b-chat", "/bind here")
		f.command(f.a, f.pa, "a-chat", "/relay on")
		f.b.SetBaseWorkDir(t.TempDir())
		if err := f.rm.ensurePeers(); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewUnstartedServer(right.rm.peers)
	if len(delay) != 0 {
		server.Listener = relayDelayedListener{Listener: server.Listener, delay: delay[0]}
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	left.rm.peers.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	if err := right.rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "127.0.0.1:0", URL: server.URL, TrustedProxy: true}); err != nil {
		t.Fatal(err)
	}
	sourceAlias, err := left.rm.externalProject(left.b.name)
	if err != nil {
		t.Fatal(err)
	}
	targetAlias, err := right.rm.externalProject(right.b.name)
	if err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: right.b.name, Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	encoded, err := right.rm.peers.Invite(owner)
	if err != nil {
		t.Fatal(err)
	}
	i, err := left.rm.peers.Probe(context.Background(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	grants := []relaypeer.Scope{{Source: sourceAlias, Target: targetAlias, Operations: []string{"submit", "query", "stop", "input", "artifact", "read"}}}
	if _, err = left.rm.peers.Claim(context.Background(), i, grants); err != nil {
		t.Fatal(err)
	}
	if err = right.rm.peers.Approve(i.ID, "left", true, func(relaypeer.Owner, []relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = left.rm.peers.CompletePair(context.Background(), i, "right"); err != nil {
		t.Fatal(err)
	}
	liveWait(t, func() bool {
		return left.rm.peers.Online(right.rm.peers.Node()) && right.rm.peers.Online(left.rm.peers.Node())
	})
	grants[0].Source, grants[0].Target = targetAlias, sourceAlias
	if err = left.rm.peers.SetGrants(right.rm.peers.Node(), grants, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err = left.rm.bindRemote(context.Background(), left.b.name, relayInbox{"test", "test:b-chat:admin", "admin"}, targetAlias+"@right"); err != nil {
		t.Fatal(err)
	}
	if err = right.rm.bindRemote(context.Background(), right.b.name, relayInbox{"test", "test:b-chat:admin", "admin"}, sourceAlias+"@left"); err != nil {
		t.Fatal(err)
	}
}

func TestRelayRemoteTwoInstancesLateResultFilesAndReverseTask(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	left.rm.SetTimeout(10 * time.Millisecond)
	input := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(input, []byte("review input"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan *RelayResponse, 1)
	errs := make(chan error, 1)
	go func() {
		r, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "remote work", InputPaths: []string{input}})
		done <- r
		errs <- err
	}()
	prompt := liveAwaitPrompt(t, right.as)
	if !strings.Contains(prompt, "Input input.txt:") {
		t.Fatal(prompt)
	}
	response := <-done
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if response.TaskID == "" {
		t.Fatal("no stable task ID")
	}
	output := filepath.Join(t.TempDir(), "result.txt")
	if err := os.WriteFile(output, []byte("fixed output"), 0600); err != nil {
		t.Fatal(err)
	}
	artifact, err := right.rm.ExportArtifact("b", "test:b-chat:admin", response.TaskID, output)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("changed after export"), 0600); err != nil {
		t.Fatal(err)
	}
	right.as.events <- Event{Type: EventResult, Content: "remote completion", Done: true}
	liveWait(t, func() bool {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", response.TaskID)
		return err == nil && task.State == "completed" && task.SourceReceived
	})
	// Completion text must reach the source even when its platform cannot
	// deliver the exported attachment. Delivery is not model acknowledgement.
	liveWait(t, func() bool {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", response.TaskID)
		return err == nil && task.SourceChat == "delivered" && !task.ModelRead
	})
	paths, err := left.rm.ArtifactPaths(context.Background(), "b", "test:b-chat:admin", response.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(paths[artifact.ID])
	if err != nil || string(data) != "fixed output" {
		t.Fatal(string(data), err)
	}
	if _, err = right.rm.ExportArtifact("b", "test:b-chat:admin", response.TaskID, output); err == nil {
		t.Fatal("appended after terminal seal")
	}
	liveWait(t, func() bool { return !right.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy() })
	right.rm.SetTimeout(10 * time.Millisecond)
	reverse, err := right.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@left", SessionKey: "test:b-chat:admin", Message: "reverse work"})
	if err != nil {
		t.Fatal(err)
	}
	if prompt := liveAwaitPrompt(t, left.as); !strings.Contains(prompt, "reverse work") {
		t.Fatal(prompt)
	}
	left.as.events <- Event{Type: EventResult, Content: "reverse result", Done: true}
	liveWait(t, func() bool {
		task, err := right.rm.QueryTask("b", "test:b-chat:admin", reverse.TaskID)
		return err == nil && task.State == "completed"
	})
}

func TestRelayRemoteInstanceGrantTaskMatrix(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	sessions := map[*Engine]*liveTestSession{left.b: left.as, right.b: right.as}
	for _, f := range []*liveFixture{left, right} {
		s := &liveTestSession{events: make(chan Event, 20), prompts: make(chan string, 10), permissions: make(chan PermissionResult, 4)}
		f.a.agent = &liveTestAgent{session: s}
		sessions[f.a] = s
		f.a.SetBaseWorkDir(t.TempDir())
		f.rm.SetTimeout(20 * time.Millisecond)
		f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: "b", Platform: "test", User: "admin"}})
		f.command(f.a, f.pa, "a-chat", "/bind here")
		t.Cleanup(func() {
			f.a.cancel()
			liveWait(t, func() bool {
				f.a.relayActivity.mu.Lock()
				defer f.a.relayActivity.mu.Unlock()
				return f.a.relayActivity.active == 0 && !f.a.relayActivity.reserved
			})
		})
	}
	connectFixtures(t, left, right)
	scope := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Bidirectional: true,
		Sources: []string{"a", "b"}, Targets: []string{"a", "b"}, Operations: []string{"submit", "query"}}
	for _, pair := range [][2]*liveFixture{{left, right}, {right, left}} {
		_, err := pair[0].rm.ManagePeer(context.Background(), PeerManagementRequest{Operation: "grant", Node: pair[1].rm.peers.Node(),
			Owner: relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: "test:b-chat:admin"}, Scopes: []relaypeer.Scope{scope}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for direction, pair := range [][2]*liveFixture{{left, right}, {right, left}} {
		source, target := pair[0], pair[1]
		peer := "right"
		if direction == 1 {
			peer = "left"
		}
		for _, src := range []*Engine{source.a, source.b} {
			for _, dst := range []*Engine{target.a, target.b} {
				key := "test:" + src.name + "-chat:admin"
				address := dst.name + "@" + peer
				platform := src.platforms[0].(*liveTestPlatform)
				source.command(src, platform, src.name+"-chat", "/bind "+address)
				marker := src.name + "-to-" + address
				result, err := source.rm.Send(context.Background(), RelayRequest{From: src.name, To: address, SessionKey: key, Message: marker})
				if err != nil || result == nil {
					t.Fatal(marker, err)
				}
				if prompt := liveAwaitPrompt(t, sessions[dst]); !strings.Contains(prompt, marker) {
					t.Fatal("task reached the wrong project", marker)
				}
				sessions[dst].events <- Event{Type: EventResult, Content: "result:" + marker, Done: true}
				liveWait(t, func() bool {
					task, err := source.rm.QueryTask(src.name, key, result.TaskID)
					return err == nil && task.State == "completed" && task.SourceReceived && task.Text == "result:"+marker
				})
				liveWait(t, func() bool { return !dst.sessions.GetOrCreateActive("test:" + dst.name + "-chat:admin").Busy() })
			}
		}
	}
	if len(left.rm.peers.Peers()) != 1 || len(right.rm.peers.Peers()) != 1 {
		t.Fatal("multi-project execution created duplicate peers")
	}
}

func TestRelayRemoteInboxChangeAndLiveOffRejectExecution(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	req := RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "must not execute"}
	right.command(right.b, right.pb, "changed-chat", "/bind here")
	if _, err := left.rm.Send(context.Background(), req); err == nil || !strings.Contains(err.Error(), "inbox changed") {
		t.Fatal(err)
	}
	if err := left.rm.bindRemote(context.Background(), "b", relayInbox{"test", "test:b-chat:admin", "admin"}, "b@right"); err != nil {
		t.Fatal(err)
	}
	if err := right.rm.SetLiveEnabled(false); err != nil {
		t.Fatal(err)
	}
	left.rm.SetTimeout(10 * time.Millisecond)
	result, err := left.rm.Send(context.Background(), req)
	if err == nil && (result == nil || result.State == "completed") {
		t.Fatal(result, err)
	}
	select {
	case <-right.as.prompts:
		t.Fatal("network fell back to legacy execution")
	default:
	}
}

func TestRelayRemoteResultSurvivesSourceRestartAndLargeText(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	left.rm.SetTimeout(time.Millisecond)
	result, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "long result"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	trust := left.rm.peers.TLSConfig
	dir := filepath.Dir(left.rm.livePath)
	if err = left.rm.Close(); err != nil {
		t.Fatal(err)
	}
	full := strings.TrimSpace(strings.Repeat("中文结果\n", 40000))
	right.as.events <- Event{Type: EventResult, Content: full, Done: true}
	liveWait(t, func() bool { v, err := right.rm.tasks.Get(result.TaskID); return err == nil && v.Terminal() })
	restored := NewRelayManager(dir)
	t.Cleanup(func() { _ = restored.Close() })
	for _, e := range []*Engine{left.a, left.b} {
		e.SetRelayManager(restored)
		restored.RegisterEngine(e.name, e)
	}
	if err = restored.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	restored.peers.TLSConfig = trust
	if err = restored.StartRemote(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		task, err := restored.QueryTask("b", "test:b-chat:admin", result.TaskID)
		if err == nil && task.SourceReceived {
			if task.Text != full || task.ModelRead {
				t.Fatal("result changed or falsely read")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("result not recovered", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func TestRelayRemoteUploadDoesNotReserveAndMissingInputsReject(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	// A live upload remains entirely outside the model's reservation.
	data := []byte("incomplete upload")
	sum := sha256.Sum256(data)
	var fileID string
	req := relayWireRequest{Source: "b", Target: "b", File: relaytask.File{Name: "input", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}}
	if err := left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "file_begin", req, &fileID); err != nil {
		t.Fatal(err)
	}
	right.b.ReceiveMessage(right.pb, &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}, Content: "human during upload"})
	if p := liveAwaitPrompt(t, right.as); !strings.Contains(p, "human during upload") {
		t.Fatal(p)
	}
	right.as.events <- Event{Type: EventResult, Content: "human complete", Done: true}
	liveWait(t, func() bool { return !right.b.sessions.GetOrCreateActive("test:b-chat:admin").Busy() })
	var desc remoteDescription
	if err := left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "describe", req, &desc); err != nil {
		t.Fatal(err)
	}
	task, err := left.rm.tasks.Allocate(relaytask.Request{Ceiling: RelayFullAccess, SourceProject: "b", TargetProject: "b", TargetNode: right.rm.peers.Node(), Generation: desc.Generation, InboxGeneration: desc.Inbox, Message: "must not execute", Inputs: []relaytask.File{{ID: fileID, Name: "input", Size: int64(len(data)), SHA256: req.File.SHA256}}}, relaytask.Route{}, desc.HighWater)
	if err != nil {
		t.Fatal(err)
	}
	req.Task = task.Request
	if err = left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "submit", req, nil); err == nil {
		t.Fatal("unsealed input accepted")
	}
	select {
	case <-right.as.prompts:
		t.Fatal("missing input started model")
	default:
	}
}
func TestRelayRemoteShareSnapshotDoesNotExposeArtifactIDs(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	dir := t.TempDir()
	path := filepath.Join(dir, "readme.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := right.rm.addShare(relaySharedRoot{Node: left.rm.peers.Node(), Source: "b", Project: "b", Name: "docs", Path: dir}); err != nil {
		t.Fatal(err)
	}
	wire := relayWireRequest{Source: "b", Target: "b", Share: "docs", Path: "readme.txt"}
	var file relaytask.File
	if err := left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "share_open", wire, &file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	wire.ID = file.ID
	var b []byte
	if err := left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "share_read", wire, &b); err != nil || string(b) != "original" {
		t.Fatal(string(b), err)
	}
	private, err := right.rm.files.Snapshot(relayfiles.Owner{Node: left.rm.peers.Node(), Source: "b", Target: "b"}, path)
	if err != nil {
		t.Fatal(err)
	}
	wire.ID = private.ID
	if err = left.rm.peers.Call(context.Background(), right.rm.peers.Node(), "share_read", wire, &b); err == nil {
		t.Fatal("read permission bypassed artifact scope")
	}
}
