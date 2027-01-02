package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/stretchr/testify/require"
)

func TestProtectSlowInstallUpdatesOnlyOriginalCard(t *testing.T) {
	patched := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "fixture"})
			return
		}
		if r.Method != http.MethodPatch {
			t.Error("unexpected message creation")
		}
		patched <- r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	}))
	defer server.Close()
	p := privateChatTestPlatform(t, server.URL)
	release := make(chan struct{})
	p.SetAuthenticatedCardNavigationHandler(func(action, session, user string) *core.Card {
		if action == "act:/protect install once" {
			select {
			case <-release:
			case <-time.After(12 * time.Second):
				return nil
			}
		}
		return core.NewCard().Title("Updated", "green").Build()
	})
	event := privateChatTestEvent("act:/protect install once")
	event.Event.Action.Value["session_key"] = "feishu:original-chat:owner"
	response, err := p.onCardAction(event)
	require.NoError(t, err)
	require.NotNil(t, response)
	require.NotNil(t, response.Toast)
	require.Nil(t, response.Card)
	next := privateChatTestEvent("nav:/protect")
	next.Event.Action.Value["session_key"] = "feishu:original-chat:owner"
	next.Event.Context.OpenMessageID = "unrelated"
	response, err = p.onCardAction(next)
	require.NoError(t, err)
	require.NotNil(t, response)
	require.NotNil(t, response.Card)
	close(release)
	select {
	case path := <-patched:
		require.True(t, strings.HasSuffix(path, "/old-card"), path)
	case <-time.After(5 * time.Second):
		t.Fatal("installation result did not update the card that approved it")
	}
}
