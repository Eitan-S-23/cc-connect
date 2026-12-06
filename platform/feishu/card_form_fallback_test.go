package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
)

func TestRelayOldFormFallbackUsesOriginalPrivateRouteAndStableDeliveryID(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "fallback-fixture"})
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "fixture"}})
	}))
	defer server.Close()
	p := &Platform{platformName: "feishu", client: lark.NewClient("fallback-fixture", "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client())), privateChats: map[string]bool{"original": true}}
	route := replyContext{chatID: "original", sessionKey: "feishu:original:owner", privateChat: true}
	card := core.NewCard().Title("Current request", "blue").Markdown("Awaiting approval").Build()
	for range 2 {
		if err := p.deliverFormFallback(context.Background(), route, "old-card", card); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	if len(bodies) != 2 || bodies[0]["uuid"] == "" || bodies[0]["uuid"] != bodies[1]["uuid"] || bodies[0]["receive_id"] != "original" {
		t.Fatal("delivery identity or original route lost", bodies)
	}
	mu.Unlock()
	route.chatID = "forwarded"
	if err := p.deliverFormFallback(context.Background(), route, "old-card", card); err == nil {
		t.Fatal("forwarded route received private state")
	}
}
