package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
		raw, err := os.ReadFile(filepath.Join(dir, "run", "restart_notify"))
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
