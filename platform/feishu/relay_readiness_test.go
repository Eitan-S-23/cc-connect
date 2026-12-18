package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type readinessRelayAgent struct {
	session *readinessRelaySession
}

func (*readinessRelayAgent) RelayDelegationCeiling() string { return core.RelayFullAccess }

func (a *readinessRelayAgent) Name() string { return "readiness-fixture" }
func (a *readinessRelayAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.session, nil
}
func (a *readinessRelayAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (a *readinessRelayAgent) Stop() error { return a.session.Close() }

type readinessRelaySession struct {
	events chan core.Event
	turns  atomic.Int32
	closed atomic.Bool
	id     string
}

func (s *readinessRelaySession) Send(text, _ string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	s.turns.Add(1)
	s.events <- core.Event{Type: core.EventResult, Content: "ACK:" + text, Done: true, SessionID: s.id}
	return nil
}
func (s *readinessRelaySession) Events() <-chan core.Event { return s.events }
func (s *readinessRelaySession) CurrentSessionID() string  { return s.id }
func (s *readinessRelaySession) Alive() bool               { return !s.closed.Load() }
func (s *readinessRelaySession) Close() error              { s.closed.Store(true); return nil }
func (s *readinessRelaySession) RespondPermission(string, core.PermissionResult) error {
	return errors.New("unexpected permission request")
}

func TestRelayLive_FeishuCardReadinessAndMutualBindings(t *testing.T) {
	var mu sync.Mutex
	type delivery struct {
		Chat    string `json:"receive_id"`
		Content string `json:"content"`
	}
	var deliveries []delivery
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "readiness-fixture-token"})
		case "/open-apis/im/v1/messages":
			var message delivery
			if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
				t.Error(err)
			}
			mu.Lock()
			deliveries = append(deliveries, message)
			mu.Unlock()
			writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "fixture-message"}})
		default:
			t.Errorf("unexpected Feishu API call: %s", r.URL.Path)
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	rm := core.NewRelayManager(t.TempDir())
	t.Cleanup(func() {
		if err := rm.Close(); err != nil {
			t.Error(err)
		}
	})
	type peer struct {
		name, key string
		p         core.Platform
		base      *Platform
		engine    *core.Engine
		agent     *readinessRelayAgent
	}
	var peers []peer
	for _, name := range []string{"a", "b", "c"} {
		p, err := New(map[string]any{
			"app_id": "readiness-fixture-" + name, "app_secret": "fixture-only", "domain": server.URL,
			"enable_feishu_card": true, "allow_from": "admin-" + name, "reaction_emoji": "none", "done_emoji": "none",
		})
		if err != nil {
			t.Fatal(err)
		}
		base := lifecyclePlatformBase(p)
		agent := &readinessRelayAgent{session: &readinessRelaySession{
			id: "conversation-" + name, events: make(chan core.Event, 10),
		}}
		e := core.NewEngine(name, agent, []core.Platform{p}, "", core.LangEnglish)
		e.SetAdminFrom("admin-" + name)
		e.SetRelayManager(rm)
		e.SetStreamPreviewCfg(core.StreamPreviewCfg{})
		e.SetReplyFooterEnabled(false)
		e.SetAttentionNotify(core.AttentionNotifyCfg{})
		rm.RegisterEngine(name, e)
		base.SetLifecycleHandler(e)
		t.Cleanup(func() { _ = e.Stop() })
		peers = append(peers, peer{name, "feishu:chat-" + name + ":admin-" + name, p, base, e, agent})
	}
	// Exercise the real platform wrapper and shared-connection lifecycle callbacks.
	group := &sharedWSGroup{platforms: []*Platform{peers[0].base}}
	group.setLifecycle(true, nil)
	group.platforms = append(group.platforms, peers[1].base, peers[2].base)
	group.syncLifecycle(peers[1].base)
	group.syncLifecycle(peers[2].base)
	command := func(p peer, text string) {
		p.engine.ReceiveMessage(p.p, &core.Message{
			SessionKey: p.key, Platform: "feishu", UserID: "admin-" + p.name, Content: text,
			ReplyCtx: replyContext{chatID: "chat-" + p.name, sessionKey: p.key, privateChat: true},
		})
	}
	for _, p := range peers {
		command(p, "/bind here")
	}
	command(peers[0], "/relay on")
	if !rm.LiveEnabled() {
		t.Fatal("live relay was not enabled through the command")
	}
	for _, from := range peers {
		for _, to := range peers {
			if from.name != to.name {
				command(from, "/bind "+to.name)
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	send := func(from, to peer, token string) {
		t.Helper()
		response, err := rm.Send(ctx, core.RelayRequest{From: from.name, To: to.name, SessionKey: from.key, Message: token})
		if err != nil {
			t.Fatalf("%s -> %s: %v", from.name, to.name, err)
		}
		if !strings.HasPrefix(response.Response, "ACK:") || !strings.Contains(response.Response, token) || response.TaskID == "" {
			t.Fatalf("unexpected relay response: %q", response.Response)
		}
		found := false
		// Task completion and platform delivery have independent receipts.
		// Wait for this exact response before asserting its destination.
		for !found && ctx.Err() == nil {
			mu.Lock()
			for _, message := range deliveries {
				if message.Chat == "chat-"+to.name && strings.Contains(message.Content, "ACK:") && strings.Contains(message.Content, token) {
					found = true
				}
			}
			mu.Unlock()
			if !found {
				time.Sleep(time.Millisecond)
			}
		}
		if !found {
			t.Fatalf("missing final reply in %s's own inbox", to.name)
		}
		for to.engine.GetSessions().GetOrCreateActive(to.key).Busy() {
			if ctx.Err() != nil {
				t.Fatal("target did not release its completed turn")
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, from := range peers {
		for _, to := range peers {
			if from.name != to.name {
				send(from, to, fmt.Sprintf("probe-%s-%s", from.name, to.name))
			}
		}
	}
	group.setLifecycle(false, errors.New("fixture disconnect"))
	for _, to := range peers[1:] {
		before := to.agent.session.turns.Load()
		_, err := rm.Send(ctx, core.RelayRequest{From: peers[0].name, To: to.name, SessionKey: peers[0].key, Message: "offline-probe"})
		if err == nil || !strings.Contains(err.Error(), "Relay is not available") || to.agent.session.turns.Load() != before {
			t.Fatalf("disconnected target executed or returned the wrong rejection: %v", err)
		}
	}
	group.setLifecycle(true, nil)
	send(peers[0], peers[1], "reconnected-secondary")
	send(peers[1], peers[0], "reconnected-primary")
}
