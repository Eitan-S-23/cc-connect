package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"
)

func TestWorkCardLinkUsesCreateReplyReceiptAndPreservesRealMention(t *testing.T) {
	for _, reply := range []bool{false, true} {
		for _, metadata := range []bool{false, true} {
			t.Run(fmt.Sprintf("reply=%v/metadata=%v", reply, metadata), func(t *testing.T) {
				var gets atomic.Int32
				texts := make(chan string, 1)
				link := "https://applink.feishu.cn/client/message/link?token=work-card"
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch {
					case strings.Contains(r.URL.Path, "tenant_access_token"):
						writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "work-card-test"})
					case r.Method == http.MethodGet:
						gets.Add(1)
						writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"message_id": "om_card", "chat_id": "oc_chat", "message_app_link": link}}}})
					default:
						var body struct {
							MsgType string `json:"msg_type"`
							Content string `json:"content"`
						}
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if body.MsgType == "text" {
							texts <- body.Content
						}
						data := map[string]any{"message_id": "om_card"}
						if !metadata {
							data["message_app_link"] = link
						}
						writeJSON(t, w, map[string]any{"code": 0, "data": data})
					}
				}))
				defer server.Close()
				p := &Platform{platformName: "feishu", useInteractiveCard: true, client: lark.NewClient(fmt.Sprintf("link-%v-%v", reply, metadata), "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
				rc := replyContext{chatID: "oc_chat"}
				if reply {
					rc.messageID = "om_trigger"
				}
				handle, err := p.SendPreviewStart(context.Background(), rc, "work card")
				if err != nil {
					t.Fatal(err)
				}
				text, err := p.WorkCardLink(context.Background(), handle, "查看本次工作卡片")
				if err != nil || text != "[查看本次工作卡片]("+link+")" {
					t.Fatalf("link=%q %v", text, err)
				}
				if _, err = p.WorkCardLink(context.Background(), handle, "View card"); err != nil {
					t.Fatal(err)
				}
				wantGets := int32(0)
				if metadata {
					wantGets = 1
				}
				if gets.Load() != wantGets {
					t.Fatalf("metadata calls=%d want %d", gets.Load(), wantGets)
				}
				if err = p.NotifyAttention(context.Background(), rc, "ou_owner", "Owner", "Complete\n"+text); err != nil {
					t.Fatal(err)
				}
				select {
				case raw := <-texts:
					var body struct {
						Text string `json:"text"`
					}
					if err := json.Unmarshal([]byte(raw), &body); err != nil {
						t.Fatal(err)
					}
					if !strings.Contains(body.Text, `<at user_id="ou_owner">Owner</at>`) || !strings.Contains(body.Text, text) {
						t.Fatal(body.Text)
					}
				default:
					t.Fatal("attention must create an independent text message")
				}
			})
		}
	}
}

func TestWorkCardLinkRejectsInvalidSendReceipt(t *testing.T) {
	for _, tc := range []struct {
		chat, trigger string
		deleted       bool
	}{{"oc_other", "", false}, {"oc_chat", "om_trigger", true}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "tenant_access_token") {
				writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "work-card-test"})
				return
			}
			writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{
				"message_id": "om_card", "chat_id": tc.chat, "deleted": tc.deleted,
				"message_app_link": "https://applink.feishu.cn/client/message/link?token=work-card",
			}})
		}))
		p := &Platform{platformName: "feishu", useInteractiveCard: true, client: lark.NewClient("invalid-receipt", "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
		handle, err := p.SendPreviewStart(t.Context(), replyContext{chatID: "oc_chat", messageID: tc.trigger}, "work card")
		server.Close()
		if err == nil || handle != nil {
			t.Fatal("accepted deleted or unrelated receipt")
		}
	}
}

func TestWorkCardLink_PositionFallback(t *testing.T) {
	chat, thread, pos, reply := "oc_chat", "omt_123", "77", "0"
	p := &Platform{}
	h := &feishuPreviewHandle{messageID: "om_card", chatID: chat, positionLink: p.positionLink(&chat, nil, &pos, nil)}
	got, err := p.WorkCardLink(context.Background(), h, "View")
	if err != nil || got != "[View](https://applink.feishu.cn/client/chat/open?openChatId=oc_chat&position=77)" {
		t.Fatal(got, err)
	}
	p.platformName = "lark"
	got = p.positionLink(&chat, &thread, &pos, &reply)
	if got != "https://applink.larksuite.com/client/thread/open?open_chat_id=oc_chat&open_thread_id=omt_123&openchatid=oc_chat&openthreadid=omt_123&thread_position=0" {
		t.Fatal(got)
	}
	if p.positionLink(&chat, nil, &thread, nil) != "" {
		t.Fatal("invalid position")
	}
	p.markMessageRecalled(h.messageID)
	if link, err := p.WorkCardLink(context.Background(), h, "View"); err == nil || link != "" {
		t.Fatal("cached link to recalled work card")
	}
}

func TestWorkCardLinkLookupPositionAndReceiptMismatch(t *testing.T) {
	for _, tc := range []struct {
		name, id, chat string
		deleted        bool
		want           string
	}{
		{"position", "om_card", "oc_here", false, "[View](https://applink.feishu.cn/client/chat/open?openChatId=oc_here&position=0)"},
		{"other chat", "om_card", "oc_other", false, ""},
		{"wrong receipt", "om_other", "oc_here", false, ""},
		{"deleted", "om_card", "oc_here", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(r.URL.Path, "tenant_access_token") {
					writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "fixture"})
					return
				}
				if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/messages/om_card") {
					t.Error("unexpected work card lookup")
				}
				item := map[string]any{"message_id": tc.id, "chat_id": tc.chat, "deleted": tc.deleted, "message_position": "0"}
				writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"items": []any{item}}})
			}))
			defer server.Close()
			p := &Platform{client: lark.NewClient("lookup-"+tc.name, "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
			h := &feishuPreviewHandle{messageID: "om_card", chatID: "oc_here", positionLink: "https://applink.feishu.cn/client/chat/open?openChatId=oc_here&position=9"}
			got, err := p.WorkCardLink(context.Background(), h, "View")
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("unexpected link for %s: %q, %v", tc.name, got, err)
			}
		})
	}
}

func TestWorkCardLinkRejectsUnsafeURLAndEscapesMarkdown(t *testing.T) {
	for _, bad := range []string{"", "javascript:alert(1)", "https://evil.example/card", "https://applink.feishu.cn@evil.example/card", "https://applink.feishu.cn/card\n@all"} {
		if _, err := formatWorkCardLink(bad, "View"); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	got, err := formatWorkCardLink("https://applink.larksuite.com/card?token=(x)", "[view]<at>")
	if err != nil || got != `[\[view\]&lt;at&gt;](https://applink.larksuite.com/card?token=%28x%29)` {
		t.Fatalf("escaped link=%q %v", got, err)
	}
}
