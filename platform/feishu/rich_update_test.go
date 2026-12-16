package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
)

const liveFooter = "Elapsed 3s\nProvider test\nin 30 cw 5 cr 20\nLast updated: 01:02:04"

func TestRichLiveFooterLeftAligned(t *testing.T) {
	for _, status := range []core.CardStatus{core.CardStatusThinking, core.CardStatusWorking} {
		var card struct {
			Body struct{ Elements []map[string]any }
		}
		if err := json.Unmarshal([]byte(buildRichCard(status, "", nil, "body", true, liveFooter)), &card); err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, element := range card.Body.Elements {
			if element["element_id"] == "rich_update_time" {
				found++
				if element["text_align"] != "left" || element["content"] != liveFooter {
					t.Errorf("unexpected live footer: %v", element)
				}
			}
		}
		if found != 1 {
			t.Fatalf("got %d live footers", found)
		}
	}
}

func TestRichStreamTimestampFollowsSuccessfulContentAndStopsAtFinal(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	rateLimited := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "fixture"})
			return
		}
		mu.Lock()
		paths = append(paths, r.URL.Path)
		var request struct {
			Sequence int
			Partial  string `json:"partial_element"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Sequence != len(paths) {
			t.Errorf("unexpected card sequence %d for request %d: %v", request.Sequence, len(paths), err)
		}
		if strings.Contains(r.URL.Path, "rich_update_time") {
			var patch map[string]string
			if r.Method != http.MethodPatch || r.URL.Path != "/open-apis/cardkit/v1/cards/fixture/elements/rich_update_time" || json.Unmarshal([]byte(request.Partial), &patch) != nil {
				t.Errorf("expected a non-streaming footer patch, got %s %s %q", r.Method, r.URL.Path, request.Partial)
			} else if len(paths) == 4 && patch["content"] != liveFooter {
				t.Errorf("incomplete footer: %v", patch)
			}
		} else if len(paths) <= 2 && (r.Method != http.MethodPut || !strings.HasSuffix(r.URL.Path, "/main_text/content")) {
			t.Errorf("body no longer streams: %s %s", r.Method, r.URL.Path)
		}
		code := 0
		if rateLimited {
			code = 99991400
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": "fixture"})
	}))
	defer server.Close()
	p := &Platform{client: lark.NewClient("rich-test", "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
	h := &feishuPreviewHandle{cardID: "fixture"}
	if err := p.StreamRichCardTextWithStatus(context.Background(), h, "body", func(time.Time) string { t.Error("rate-limited content advanced timestamp"); return "unexpected" }); !errors.Is(err, core.ErrPreviewUpdateSkipped) {
		t.Fatalf("rate limit looked like success: %v", err)
	}
	mu.Lock()
	if len(paths) != 1 || strings.Contains(paths[0], "rich_update_time") {
		t.Fatal("timestamp advanced before successful content")
	}
	rateLimited = false
	mu.Unlock()
	if err := p.StreamRichCardTextWithStatus(context.Background(), h, "body", func(time.Time) string { return "Last updated: 01:02:04" }); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(paths) != 3 || !strings.Contains(paths[2], "rich_update_time") {
		t.Fatal("successful content did not update timestamp")
	}
	mu.Unlock()
	if err := p.StreamRichStatus(context.Background(), h, liveFooter); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(paths) != 4 || !strings.Contains(paths[3], "rich_update_time") {
		t.Error("status refresh touched the body")
	}
	mu.Unlock()
	if err := p.updateCardEntity(context.Background(), h, `{"config":{"streaming_mode":false}}`); err != nil {
		t.Fatal(err)
	}
	if err := p.StreamRichCardText(context.Background(), h, "late frame"); !errors.Is(err, core.ErrPreviewUpdateSkipped) {
		t.Fatal("late stream overwrote a completed card")
	}
	if err := p.StreamRichStatus(context.Background(), h, "late"); !errors.Is(err, core.ErrPreviewUpdateSkipped) {
		t.Fatal("late footer overwrote completion")
	}
	if err := p.updateCardEntity(context.Background(), h, `{"config":{"streaming_mode":true}}`); !errors.Is(err, core.ErrPreviewUpdateSkipped) {
		t.Fatal("late full card overwrote completion")
	}
}
