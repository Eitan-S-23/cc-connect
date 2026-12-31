package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type upgradeReceiptObserver struct {
	*restartNotifyStub
	dir          string
	savedProject string
}

func (p *upgradeReceiptObserver) Reply(ctx context.Context, rc any, text string) error {
	p.savedProject = PeekRestartNotifyProject(p.dir)
	return p.restartNotifyStub.Reply(ctx, rc, text)
}

func TestRestartNotifyUpgradeSurvivesInterruptedShutdown(t *testing.T) {
	dir := t.TempDir()
	p := &upgradeReceiptObserver{restartNotifyStub: &restartNotifyStub{name: "fixture"}, dir: dir}
	e := NewEngine("sender", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	e.SetDataDir(dir)
	if err := SaveRestartNotify(dir, RestartRequest{Project: "prior", NotifyDelivered: true}); err != nil {
		t.Fatal(err)
	}
	e.finishUpgrade(p, &Message{SessionKey: "fixture:chat:owner", ReplyCtx: "ctx"}, "fork-v1.2.3")
	select {
	case req := <-RestartCh:
		if p.savedProject != "sender" {
			t.Fatal("installed-on-disk reply preceded durable notification")
		}
		// Do not run the normal shutdown save: the container stops here.
		saved := ConsumeRestartNotify(dir)
		if saved == nil || saved.Project != req.Project || saved.Platform != req.Platform || saved.SessionKey != req.SessionKey || saved.TargetVersion != "fork-v1.2.3" || saved.NotifyDelivered || saved.DeliveryID == "" || saved.DeliveryID != req.DeliveryID {
			t.Fatal("interrupted upgrade lost its exact activation receipt")
		}
	default:
		t.Fatal("restart not scheduled")
	}
}

func readRestartReceiptForTest(dataDir string) ([]byte, error) {
	// Send completes before the receipt rewrite; share the journal's write lock.
	restartDeliveryMu.Lock()
	defer restartDeliveryMu.Unlock()
	return os.ReadFile(filepath.Join(dataDir, "run", "restart_notify"))
}

func TestRestartNotifyReceiptObservationWaitsForJournalWriter(t *testing.T) {
	dir := t.TempDir()
	if err := SaveRestartNotify(dir, RestartRequest{Project: "writer", NotifyDelivered: true}); err != nil {
		t.Fatal(err)
	}
	restartDeliveryMu.Lock()
	locked := true
	defer func() {
		if locked {
			restartDeliveryMu.Unlock()
		}
	}()
	type result struct {
		raw []byte
		err error
	}
	started, done := make(chan struct{}), make(chan result, 1)
	go func() {
		close(started)
		raw, err := readRestartReceiptForTest(dir)
		done <- result{raw, err}
	}()
	<-started
	early := false
	select {
	case <-done:
		early = true
	case <-time.After(50 * time.Millisecond):
	}
	restartDeliveryMu.Unlock()
	locked = false
	if early {
		t.Fatal("receipt observer read while the journal writer was active")
	}
	select {
	case got := <-done:
		var receipt RestartRequest
		if got.err != nil || json.Unmarshal(got.raw, &receipt) != nil || receipt.Project != "writer" || !receipt.NotifyDelivered {
			t.Fatal("receipt observer did not read the committed state", got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("receipt observer did not resume after the writer unlocked")
	}
}

func TestRestartNotifyDurableOnlyInitiatingProject(t *testing.T) {
	dir := t.TempDir()
	a, b := &restartNotifyStub{name: "fixture"}, &restartNotifyStub{name: "fixture"}
	first := NewEngine("first", &stubAgent{}, []Platform{a}, "", LangEnglish)
	second := NewEngine("second", &stubAgent{}, []Platform{b}, "", LangEnglish)
	t.Cleanup(func() { _ = first.Stop(); _ = second.Stop() })
	a.markReady(t, first)
	req := RestartRequest{Project: "second", Platform: "fixture", SessionKey: "verified-original-chat"}
	if err := SaveRestartNotify(dir, req); err != nil {
		t.Fatal(err)
	}
	if err := QueueRestartNotification(dir, []*Engine{first, second}, nil); err != nil {
		t.Fatal(err)
	}
	if len(a.sentTexts()) != 0 || len(b.sentTexts()) != 0 {
		t.Fatal("notification used another bot before the initiating connection was ready")
	}
	b.markReady(t, second)
	if got := b.waitForSent(t, 1, time.Second); len(got) != 1 {
		t.Fatal("notification missing after exact platform became ready", got)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		raw, err := readRestartReceiptForTest(dir)
		if err != nil {
			t.Fatal(err)
		}
		var receipt RestartRequest
		if json.Unmarshal(raw, &receipt) == nil && receipt.NotifyDelivered {
			if receipt.Project != "second" || receipt.DeliveryID == "" || receipt.NotifyAttempts != 1 {
				t.Fatal("durable receipt lost identity", receipt)
			}
			if err := QueueRestartNotification(dir, []*Engine{first, second}, nil); err != nil {
				t.Fatal(err)
			}
			if len(a.sentTexts()) != 0 || len(b.sentTexts()) != 1 {
				t.Fatal("completed notification replayed or broadcast")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("successful notification was not saved durably")
}

func TestRestartNotifyDurableRejectsAmbiguousLegacyRoute(t *testing.T) {
	dir := t.TempDir()
	p := &restartNotifyStub{name: "fixture"}
	e := NewEngine("configured", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	p.markReady(t, e)
	if err := SaveRestartNotify(dir, RestartRequest{Platform: "fixture", SessionKey: "unknown"}); err != nil {
		t.Fatal(err)
	}
	if err := QueueRestartNotification(dir, []*Engine{e}, nil); err == nil {
		t.Fatal("legacy metadata guessed the only configured project")
	}
	if len(p.sentTexts()) != 0 {
		t.Fatal("ambiguous route received a notification")
	}
	if _, err := os.Stat(filepath.Join(dir, "run", "restart_notify")); err != nil {
		t.Fatal("unroutable metadata was discarded")
	}
}

func TestRestartNotifyGatewayKeepsOnlyExactSavedNativeRoute(t *testing.T) {
	f := newLiveFixture(t)
	a, _ := workflowOwners(f)
	gateway := &restartNotifyStub{name: "gateway"}
	msg := &Message{SessionKey: a.Session, UserID: a.User}
	req := f.a.restartRequest(gateway, msg, "fork-v1.5.1-beta.36")
	if req.Project != "a" || req.Platform != "test" || req.SessionKey != a.Session {
		t.Fatal("native request lost the actual saved initiating chat", req.Platform)
	}
	msg.SessionKey = "test:unknown:admin"
	if req = f.a.restartRequest(gateway, msg, ""); req.Platform != "gateway" {
		t.Fatal("unknown gateway session guessed another native chat")
	}
	msg.SessionKey = a.Session
	msg.UserID = "guest"
	if req = f.a.restartRequest(gateway, msg, ""); req.Platform != "gateway" {
		t.Fatal("unverified gateway actor selected a native notification route")
	}
}

func TestRestartNotifyDurableMigratesLegacyGatewayFromExactSavedRoute(t *testing.T) {
	f := newLiveFixture(t)
	a, _ := workflowOwners(f)
	platform := &restartNotifyStub{name: "test"}
	f.a.platforms[0] = platform
	f.a.platformLifecycleMu.Lock()
	f.a.platformReady = map[Platform]bool{}
	f.a.platformLifecycleMu.Unlock()
	platform.markReady(t, f.a)
	dir := t.TempDir()
	if err := SaveRestartNotify(dir, RestartRequest{Platform: "temporary-gateway", SessionKey: a.Session}); err != nil {
		t.Fatal(err)
	}
	if err := QueueRestartNotification(dir, []*Engine{f.a, f.b}, nil); err != nil {
		t.Fatal(err)
	}
	if len(platform.waitForSent(t, 1, time.Second)) != 1 {
		t.Fatal("legacy update notification did not reach its exact saved native chat")
	}
}
