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

func TestRelayNoticeUpdatesExactCardAndDeduplicatesFallback(t *testing.T) {
	var mu sync.Mutex
	var creates []map[string]any
	var patches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "notice-fixture"})
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPatch {
			patches = append(patches, r.URL.Path)
			code := 0
			if strings.HasSuffix(r.URL.Path, "/deleted") {
				code = 230011
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": code})
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		creates = append(creates, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "notice-card"}})
	}))
	defer server.Close()
	p := &interactivePlatform{Platform: &Platform{platformName: "feishu", client: lark.NewClient("notice-fixture", "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}}
	route := replyContext{chatID: "original", sessionKey: "feishu:original:owner"}
	card := core.NewCard().Title("Approvals", "blue").Build()
	id, err := p.SendOrUpdateCard(context.Background(), route, "", "delivery-1", card)
	if err != nil || id != "notice-card" {
		t.Fatal(id, err)
	}
	if _, err = p.SendOrUpdateCard(context.Background(), route, id, "delivery-2", card); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = p.SendOrUpdateCard(context.Background(), route, "deleted", "delivery-3", card); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	if len(creates) != 3 || len(patches) != 3 || !strings.HasSuffix(patches[0], "/notice-card") || creates[1]["uuid"] != creates[2]["uuid"] || creates[0]["uuid"] == creates[1]["uuid"] {
		t.Error("card identity or deduplication failed", creates, patches)
	}
	for _, body := range creates {
		if body["receive_id"] != "original" {
			t.Error("wrong destination", body)
		}
	}
	mu.Unlock()
	route.chatID = "forwarded"
	if _, err = p.SendOrUpdateCard(context.Background(), route, id, "delivery-4", card); err == nil {
		t.Fatal("mismatched route accepted")
	}
}
