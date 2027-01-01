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
	"testing"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/stretchr/testify/require"
)

func TestResultPagesRequireOriginalRoute(t *testing.T) {
	for _, action := range []string{"cmd:/history result id 2", "cmd:/HIST result id 1"} {
		checkOriginalCardRoute(t, action)
	}
}

func checkOriginalCardRoute(t *testing.T, action string) {
	t.Helper()
	for _, tc := range []struct{ actor, key, chat, message string }{
		{"ou_allowed", "feishu:chat:ou_allowed", "chat", "card"},
		{"ou_guest", "feishu:chat:ou_guest", "chat", "card"},
		{"", "feishu:chat:", "chat", "card"},
		{"ou_allowed", "feishu:chat:ou_guest", "chat", "card"},
		{"ou_allowed", "feishu:chat:ou_allowed", "other-chat", "card"},
		{"ou_allowed", "", "chat", "card"},
		{"ou_allowed", "feishu:chat:ou_allowed", "", "card"},
		{"ou_allowed", "feishu:chat:ou_allowed", "chat", ""},
	} {
		p := encryptedCallbackPlatform(t)
		if tc.actor == "" {
			p.allowFrom = "*"
		}
		p.SetAuthenticatedCardNavigationHandler(func(got, key, user string) *core.Card {
			if got != action || key != "feishu:chat:ou_allowed" || user != "ou_allowed" {
				t.Error("invalid card callback reached authenticated handler")
			}
			return core.NewCard().Title("Updated", "blue").Build()
		})
		resp, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: tc.actor},
			Action: &callback.CallBackAction{Value: map[string]any{
				"action": action, "session_key": tc.key, "after_click": map[string]any{"title": "Done"},
			}},
			Context: &callback.Context{OpenChatID: tc.chat, OpenMessageID: tc.message},
		}})
		require.NoError(t, err)
		valid := tc.actor == "ou_allowed" && tc.key == "feishu:chat:ou_allowed" && tc.chat == "chat" && tc.message == "card"
		require.Equal(t, valid, resp != nil && resp.Card != nil, "action %s, case %+v", action, tc)
	}
}

func TestResultGuardUsesEncodedCardAndPreservesMarkdownTableTail(t *testing.T) {
	p := &Platform{}
	body := strings.Repeat("<&>", 1800)
	card := p.BuildRichCard(core.CardStatusDone, "", nil, body, false, "")
	require.Less(t, len(body), maxRichCardJSONBytes)
	require.Greater(t, len(card), maxRichCardJSONBytes)
	require.True(t, p.ResultTooLarge(body, "", card))
	require.True(t, p.ResultTooLarge(strings.Repeat("x", 112534), "", ""))
	require.False(t, p.ResultTooLarge("small result", "", ""))
	var md string
	for i := 1; i <= 7; i++ {
		md += fmt.Sprintf("Section %d\n\n| key | value |\n| --- | --- |\n| k | %d |\n\n", i, i)
		full := md + "Conclusion\n"
		parts := p.SplitMarkdownByTables(full, 5)
		require.Equal(t, full, strings.Join(parts, ""))
		require.Equal(t, i > 5, p.ResultTooLarge(full, "", ""))
		require.Equal(t, i > 5, len(parts) > 1)
	}
}

func TestResultSendUsesStableIDsAndRejectsMissingReceipts(t *testing.T) {
	var mu sync.Mutex
	var ids []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = w.Write([]byte(`{"code":0,"expire":7200,"tenant_access_token":"result-test"}`))
			return
		}
		var body struct {
			UUID string `json:"uuid"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		ids = append(ids, body.UUID)
		if len(ids) == 3 {
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"receipt"}}`))
	}))
	defer server.Close()
	p := &Platform{platformName: "feishu", client: lark.NewClient("result-test", "fixture", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
	rc := replyContext{chatID: "a", sessionKey: "feishu:a:user"}
	for range 2 {
		id, err := p.SendResult(context.Background(), rc, "task/0", "first", "", nil)
		require.NoError(t, err)
		require.Equal(t, "receipt", id)
	}
	_, err := p.SendResult(context.Background(), rc, "task/1", "next", "", nil)
	require.True(t, errors.Is(err, core.ErrDeliveryUnknown))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, ids, 3)
	require.NotEmpty(t, ids[0])
	require.Equal(t, ids[0], ids[1])
	require.NotEqual(t, ids[0], ids[2])
}
