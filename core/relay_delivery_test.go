package core

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type relayDelayedListener struct {
	net.Listener
	delay *atomic.Int64
}

func (l relayDelayedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return relayDelayedConn{Conn: c, delay: l.delay}, nil
}

type relayDelayedConn struct {
	net.Conn
	delay *atomic.Int64
}

func (c relayDelayedConn) Write(p []byte) (int, error) {
	if delay := time.Duration(c.delay.Load()); delay > 0 {
		time.Sleep(delay)
	}
	return c.Conn.Write(p)
}

func TestRelaySlowBulkTransferKeepsResultsAndStopResponsive(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	sender := &relayAttachmentPlatform{liveTestPlatform: left.pb}
	left.b.platforms = []Platform{sender}
	left.b.platformReady[sender] = true
	var delay atomic.Int64
	connectFixtures(t, left, right, &delay)
	t.Cleanup(func() { delay.Store(0) })
	left.rm.SetTimeout(time.Millisecond)
	r, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "large result and artifact"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	path := filepath.Join(t.TempDir(), "large.bin")
	data := bytes.Repeat([]byte("fixed bytes\n"), (6<<20)/12)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = right.rm.ExportArtifact("b", "test:b-chat:admin", r.TaskID, path); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", 2<<20)
	delay.Store(int64(7 * time.Millisecond))
	right.as.events <- Event{Type: EventResult, Content: text, Done: true}
	await := func(limit time.Duration, condition func() bool) {
		t.Helper()
		timer := time.NewTimer(limit)
		defer timer.Stop()
		// Queries deserialize the full multi-megabyte result. Polling at frame
		// frequency would itself contend with the transfer's SQLite accesses.
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for !condition() {
			select {
			case <-tick.C:
			case <-timer.C:
				if task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID); err == nil {
					t.Fatalf("slow transfer stalled: state=%s received=%t text_bytes=%d chat=%s attachments=%s attachment_error=%q", task.State, task.SourceReceived, len(task.Text), task.SourceChat, task.AttachmentChat, task.AttachmentError)
				}
				t.Fatal("slow transfer task unavailable")
			}
		}
	}
	await(45*time.Second, func() bool {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID)
		return err == nil && task.SourceReceived && task.Text == text && task.SourceChat == "delivered"
	})
	await(5*time.Second, func() bool {
		entries, err := os.ReadDir(filepath.Join(filepath.Dir(left.rm.livePath), "relay-files"))
		if err != nil {
			return false
		}
		for _, e := range entries {
			if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".part") && info.Size() > 0 {
				return true
			}
		}
		return false
	})
	second, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "stop while downloading"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	if _, err = left.rm.StopTask("b", "test:b-chat:admin", second.TaskID); err != nil {
		t.Fatal(err)
	}
	// Stop has its own ten-second RPC deadline and must finish while the file
	// is still in flight; it must not wait for the bulk transfer to drain.
	if task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID); err != nil || task.AttachmentChat == "delivered" {
		t.Fatal("stop did not complete during file transfer", err)
	}
	// The slow-link/control-overlap assertion is complete. Let the remaining
	// bytes drain without synthetic latency; race-instrumented CI still checks
	// the entire artifact and exactly-once delivery below.
	delay.Store(0)
	await(45*time.Second, func() bool {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID)
		return err == nil && task.AttachmentChat == "delivered" && !task.ModelRead
	})
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.files) != 2 || string(sender.files[0].Data) != text || sender.files[0].FileName != resultMarkdown(text).FileName || !bytes.Equal(sender.files[1].Data, data) {
		t.Fatal("long result or slow artifact bytes changed or duplicated")
	}
}

type relayAttachmentPlatform struct {
	*liveTestPlatform
	files       []FileAttachment
	failName    string
	holdFailure bool
}

func (p *relayAttachmentPlatform) SendFile(_ context.Context, _ any, f FileAttachment) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.FileName == p.failName {
		if !p.holdFailure {
			p.failName = ""
		}
		return errors.New("temporary attachment failure")
	}
	p.files = append(p.files, f)
	return nil
}

func TestRelayAttachmentRetryPreservesSnapshotsAndPerFileReceipts(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	sender := &relayAttachmentPlatform{liveTestPlatform: left.pb, failName: "second.txt", holdFailure: true}
	left.b.platforms = []Platform{sender}
	left.b.platformReady[sender] = true
	connectFixtures(t, left, right)
	left.rm.SetTimeout(time.Millisecond)
	r, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: "test:b-chat:admin", Message: "export two files"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	for _, name := range []string{"first.txt", "second.txt"} {
		path := filepath.Join(t.TempDir(), name)
		if err = os.WriteFile(path, []byte("fixed "+name), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = right.rm.ExportArtifact("b", "test:b-chat:admin", r.TaskID, path); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte("mutated after export"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	right.as.events <- Event{Type: EventResult, Content: "files ready", Done: true}
	// Chat delivery and file delivery have independent one-second polling loops.
	// Hold the fixture failure until its durable receipt has actually been seen.
	require.Eventually(t, func() bool {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID)
		return err == nil && task.SourceChat == "delivered" && task.AttachmentChat == "failed" && len(task.DeliveredArtifacts) == 1
	}, 15*time.Second, 25*time.Millisecond)
	sender.mu.Lock()
	sender.failName = ""
	sender.mu.Unlock()
	// The real worker retries the failed file while the first file's receipt
	// remains durable. No model acknowledgement is synthesized by delivery.
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		task, err := left.rm.QueryTask("b", "test:b-chat:admin", r.TaskID)
		if err == nil && task.AttachmentChat == "delivered" {
			if len(task.DeliveredArtifacts) != 2 || task.ModelRead {
				t.Fatal("incorrect file receipts or invented model read", task)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("attachment retry did not complete")
		case <-tick.C:
		}
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.files) != 2 {
		t.Fatal("successful attachment was sent again", len(sender.files))
	}
	for _, f := range sender.files {
		if string(f.Data) != "fixed "+f.FileName {
			t.Fatal("attachment did not use exported bytes", f.FileName)
		}
	}
}

func renameRelayTarget(f *liveFixture, name string) {
	f.rm.mu.Lock()
	defer f.rm.mu.Unlock()
	delete(f.rm.engines, f.b.name)
	f.b.name = name
	f.rm.engines[name] = f.b
}

func TestRelaySpecialProjectNamesKeepPrivateRoutesAndArtifacts(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	renameRelayTarget(left, "来源 项目")
	renameRelayTarget(right, "目标 项目")
	for i, f := range []*liveFixture{left, right} {
		if err := f.rm.ensurePeers(); err != nil {
			t.Fatal(err)
		}
		if err := f.rm.setProjectAlias([]string{"source", "target"}[i], f.b.name); err != nil {
			t.Fatal(err)
		}
	}
	connectFixtures(t, left, right)
	left.rm.SetTimeout(time.Millisecond)
	r, err := left.rm.Send(context.Background(), RelayRequest{From: left.b.name, To: "target@right", SessionKey: "test:b-chat:admin", Message: "special project task"})
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, right.as)
	path := filepath.Join(t.TempDir(), "result.txt")
	if err = os.WriteFile(path, []byte("special project result"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = right.rm.ExportArtifact(right.b.name, "test:b-chat:admin", r.TaskID, path); err != nil {
		t.Fatal(err)
	}
	right.as.events <- Event{Type: EventResult, Content: "special project result", Done: true}
	liveWait(t, func() bool {
		task, err := left.rm.QueryTask(left.b.name, "test:b-chat:admin", r.TaskID)
		return err == nil && task.SourceChat == "delivered" && task.SourceProject == "source" && task.TargetProject == "target" && task.SourceRoute.Project == left.b.name
	})
	if _, err = left.rm.QueryTask("source", "test:b-chat:admin", r.TaskID); err == nil {
		t.Fatal("external alias treated as an actual local project")
	}
	if got := strings.Join(left.pb.getSent(), "\n"); !strings.Contains(got, "special project result") {
		t.Fatal("source's original chat did not receive the result")
	}
}

func TestRelayLocalSpecialProjectExportNeedsNoNetworkAlias(t *testing.T) {
	f := newLiveFixture(t)
	renameRelayTarget(f, "研发")
	f.command(f.b, f.pb, "b-chat", "/bind here")
	f.command(f.a, f.pa, "a-chat", "/relay on")
	f.command(f.a, f.pa, "a-chat", "/bind 研发")
	f.rm.SetTimeout(time.Millisecond)
	req := f.request()
	req.To = "研发"
	r, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	path := filepath.Join(t.TempDir(), "local.txt")
	if err = os.WriteFile(path, []byte("local output"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.rm.ExportArtifact("研发", "test:b-chat:admin", r.TaskID, path); err != nil {
		t.Fatal(err)
	}
	f.as.events <- Event{Type: EventResult, Content: "done", Done: true}
}

func TestRelayExistingLocalNameWithAtKeepsLocalRouting(t *testing.T) {
	f := newLiveFixture(t)
	renameRelayTarget(f, "legacy@project")
	f.command(f.b, f.pb, "b-chat", "/bind here")
	f.command(f.a, f.pa, "a-chat", "/relay on")
	f.command(f.a, f.pa, "a-chat", "/bind legacy@project")
	f.rm.SetTimeout(time.Millisecond)
	req := f.request()
	req.To = "legacy@project"
	r, err := f.rm.Send(context.Background(), req)
	if err != nil {
		t.Fatal("existing local name treated as remote", err)
	}
	liveAwaitPrompt(t, f.as)
	f.as.events <- Event{Type: EventResult, Content: "local name retained", Done: true}
	liveWait(t, func() bool {
		task, err := f.rm.QueryTask("a", "test:a-chat:admin", r.TaskID)
		return err == nil && task.Terminal() && task.TargetNode == task.SourceNode
	})
}

func TestRelayExplicitSourceAliasUsedForASCIIProject(t *testing.T) {
	f := newLiveFixture(t)
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	if err := f.rm.setProjectAlias("public-b", "b"); err != nil {
		t.Fatal(err)
	}
	if alias, err := f.rm.externalProject("b"); err != nil || alias != "public-b" {
		t.Fatal(alias, err)
	}
}

func TestRelayLocalInputRejectedBeforeDispatch(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	f.rm.SetTimeout(time.Millisecond)
	req := f.request()
	req.InputPaths = []string{filepath.Join(t.TempDir(), "input.txt")}
	if _, err := f.rm.Send(context.Background(), req); err == nil {
		t.Fatal("local input was silently ignored")
	}
	select {
	case <-f.as.prompts:
		t.Fatal("dispatched without requested input")
	default:
	}
}

func TestRelayInvitationAttachmentsNeverReachModel(t *testing.T) {
	for _, f := range []FileAttachment{
		{FileName: "cc-connect-invitation.txt"},
		{FileName: "renamed.txt", Data: []byte("ccx1.secret-content")},
		{FileName: "quoted.txt", Data: []byte("ccx1.secret-content"), FromQuote: true},
	} {
		t.Run(f.FileName, func(t *testing.T) {
			fixture := newLiveFixture(t)
			fixture.b.ReceiveMessage(fixture.pb, &Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}, Content: "connect this instance", Files: []FileAttachment{f}})
			if !strings.Contains(strings.Join(fixture.pb.getSent(), "\n"), "invitation") {
				t.Fatal("invitation attachment was not intercepted")
			}
			select {
			case <-fixture.as.prompts:
				t.Fatal("invitation reached model")
			default:
			}
		})
	}
}
