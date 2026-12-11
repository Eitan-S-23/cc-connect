package feishu

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func privateChatTestPlatform(t *testing.T, serverURL string) *interactivePlatform {
	t.Helper()
	platform, err := New(map[string]any{
		"app_id": "private-chat-fixture", "app_secret": "fixture", "domain": serverURL,
		"enable_feishu_card": true, "allow_from": "owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	return platform.(*interactivePlatform)
}

func privateChatTestEvent(action string) *callback.CardActionTriggerEvent {
	return &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "owner"},
		Action: &callback.CallBackAction{Value: map[string]any{
			"action": action, "session_key": "feishu:other-chat:forged", "private": true,
		}},
		Context: &callback.Context{OpenChatID: "original-chat", OpenMessageID: "old-card"},
	}}
}

func privateChatTestServer(t *testing.T, chat http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "chat-fixture-token"})
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/open-apis/im/v1/chats/original-chat" {
			t.Errorf("unexpected chat verification request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		chat(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRelayPrivateChatOldCardAfterRestart(t *testing.T) {
	var lookups atomic.Int32
	server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		lookups.Add(1)
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	})
	event := privateChatTestEvent("cmd:/relay manage access")
	for process := range 2 {
		p := privateChatTestPlatform(t, server.URL)
		var handled atomic.Int32
		p.handler = func(received core.Platform, msg *core.Message) {
			if !p.IsPrivateChat(msg.ReplyCtx) || msg.UserID != "owner" || msg.SessionKey != "feishu:original-chat:owner" {
				t.Error("old card lost its verified private chat or actual clicker")
			}
			if rc := msg.ReplyCtx.(replyContext); rc.messageID != "old-card" || rc.chatID != "original-chat" {
				t.Error("old card changed its reply route")
			}
			handled.Add(1)
			_ = received.(core.CardSender).ReplyCard(context.Background(), msg.ReplyCtx, core.NewCard().Title("Access & admins", "blue").Build())
		}
		for range 2 {
			response, err := p.onCardAction(event)
			if err != nil || response == nil || response.Card == nil {
				t.Fatal("old private card was rejected after restart", response, err)
			}
		}
		if lookups.Load() != int32(process+1) || handled.Load() != 2 {
			t.Fatal("chat verification was not cached per process", lookups.Load(), handled.Load())
		}
	}
}

func TestRelayPrivateChatCardRejectsForgedContextAndRecoversLookup(t *testing.T) {
	for _, result := range []struct {
		name, mode string
		code       int
		missing    bool
	}{
		{name: "group", mode: "group"},
		{name: "topic", mode: "topic"},
		{name: "unknown", mode: "future-mode"},
		{name: "missing-data", missing: true},
		{name: "permission-denied", code: 99991672},
	} {
		t.Run(result.name, func(t *testing.T) {
			var attempts, handled atomic.Int32
			server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
				mode := result.mode
				code := result.code
				data := map[string]any{"chat_mode": mode}
				if attempts.Add(1) > 1 {
					code, data = 0, map[string]any{"chat_mode": "p2p"}
				} else if result.missing {
					data = nil
				}
				writeJSON(t, w, map[string]any{"code": code, "data": data})
			})
			p := privateChatTestPlatform(t, server.URL)
			p.handler = func(received core.Platform, msg *core.Message) {
				handled.Add(1)
				if p.IsPrivateChat(msg.ReplyCtx) {
					_ = received.(core.CardSender).ReplyCard(context.Background(), msg.ReplyCtx, core.NewCard().Title("Verified", "blue").Build())
				} else {
					_ = received.Reply(context.Background(), msg.ReplyCtx, "private chat required")
				}
			}
			event := privateChatTestEvent("cmd:/relay manage access")
			response, err := p.onCardAction(event)
			if err != nil || response == nil || response.Card != nil || response.Toast == nil || response.Toast.Type != "error" || p.trustedPrivateChat("original-chat") {
				t.Fatal("unverified/group chat gained private-card access", response, err)
			}
			knownGroup := result.mode == "group" || result.mode == "topic"
			if !knownGroup && handled.Load() != 0 {
				t.Fatal("failed verification submitted the action")
			}
			response, err = p.onCardAction(event)
			if response == nil {
				t.Fatal("same-card retry returned no result", err)
			}
			if knownGroup {
				if err != nil || response.Card != nil || attempts.Load() != 1 {
					t.Fatal("known group classification was bypassed")
				}
			} else if err != nil || response.Card == nil || attempts.Load() != 2 || handled.Load() != 1 {
				t.Fatal("lookup failure was cached instead of allowing same-card retry", response, err)
			}
		})
	}
}

func TestRelayPrivateChatCardVerifiesOnlyAllowedCallbackContext(t *testing.T) {
	var lookups atomic.Int32
	server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		lookups.Add(1)
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	})
	for _, kind := range []string{"guest", "missing-operator", "disallowed-chat", "missing-context", "missing-chat"} {
		t.Run(kind, func(t *testing.T) {
			p := privateChatTestPlatform(t, server.URL)
			p.handler = func(core.Platform, *core.Message) { t.Error("invalid callback reached the handler") }
			event := privateChatTestEvent("cmd:/relay manage access")
			switch kind {
			case "guest":
				event.Event.Operator.OpenID = "guest"
			case "missing-operator":
				event.Event.Operator = nil
			case "disallowed-chat":
				p.allowChat = "other-chat"
			case "missing-context":
				event.Event.Context = nil
			case "missing-chat":
				event.Event.Context.OpenChatID = ""
			}
			_, err := p.onCardAction(event)
			if err != nil || lookups.Load() != 0 {
				t.Fatal("invalid callback queried chat metadata", err)
			}
		})
	}
}

func TestRelayPrivateChatVerificationCoalescesConcurrentRequests(t *testing.T) {
	var lookups atomic.Int32
	server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		lookups.Add(1)
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	})
	p := privateChatTestPlatform(t, server.URL)
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			private, err := p.resolvePrivateChat(context.Background(), "original-chat")
			if err != nil || !private {
				t.Error("concurrent verification failed", err)
			}
		}()
	}
	workers.Wait()
	if lookups.Load() != 1 {
		t.Fatal("duplicate metadata lookups", lookups.Load())
	}
}

func TestRelayPrivateChatWaitingLookupHonorsCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := privateChatTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(started) })
		<-release
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	})
	t.Cleanup(unblock)
	p := privateChatTestPlatform(t, server.URL)
	finished := make(chan error, 1)
	go func() {
		_, err := p.resolvePrivateChat(context.Background(), "original-chat")
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("chat lookup did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.resolvePrivateChat(ctx, "original-chat"); !errors.Is(err, context.Canceled) {
		t.Fatal("pending chat lookup ignored caller cancellation", err)
	}
	// A concurrent authenticated inbound classification must win over an older
	// lookup, and canceling a waiting callback must not cancel that lookup.
	p.privateChatMu.Lock()
	p.privateChats = map[string]bool{"original-chat": false}
	p.privateChatMu.Unlock()
	unblock()
	select {
	case err := <-finished:
		if err != nil || p.trustedPrivateChat("original-chat") {
			t.Fatal("lookup replaced a newer authenticated classification", err)
		}
	case <-time.After(time.Second):
		t.Fatal("initial chat lookup did not finish")
	}
}

func TestRelayPrivateChatOldCardKeepsEngineAdministratorChecks(t *testing.T) {
	f := newNativeFormFixture(t)
	card := f.command(t, "/relay manage local")
	var lookups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "engine-chat-fixture"})
			return
		}
		if r.URL.Path != "/open-apis/im/v1/chats/chat-a" {
			t.Error("unexpected chat lookup", r.URL.Path)
		}
		lookups.Add(1)
		writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"chat_mode": "p2p"}})
	}))
	t.Cleanup(server.Close)
	platform, err := New(map[string]any{
		"app_id": "restart-engine-fixture", "app_secret": "fixture", "domain": server.URL,
		"enable_feishu_card": true, "allow_from": "admin-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.p = platform.(*interactivePlatform)
	f.p.handler = f.engine.ReceiveMessage
	response := f.click(t, card, "/relay manage access", nil)
	if response.Card == nil {
		t.Fatal("old access card failed after platform recreation", response.Toast)
	}
	page := nativeFormJSON(t, response.Card.Data)
	if nativeFormFind(page, func(item map[string]any) bool { return item["content"] == "Access & admins" }) == nil {
		t.Fatal("did not reach real Access & admins page", page)
	}
	f.engine.SetAdminFrom("different-admin")
	response = f.click(t, card, "/relay manage access", nil)
	if response.Card != nil || response.Toast == nil || response.Toast.Type != "error" {
		t.Fatal("private chat verification bypassed the engine administrator gate")
	}
	if lookups.Load() != 1 || f.agent.session.turns.Load() != 0 {
		t.Fatal("old menu card repeated metadata lookup or entered the model")
	}
}
