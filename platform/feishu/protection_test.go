package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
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

type protectFormAgent struct{ *providerNativeAgent }

func (*protectFormAgent) SetCredentialProtectionCheck(func() bool) {}
func (*protectFormAgent) CheckCredentialProtection(context.Context, core.ProtectionRequest) error {
	return nil
}
func (*protectFormAgent) StartProtectedSession(context.Context, string, core.ProtectionRequest) (core.AgentSession, error) {
	return nil, errors.New("must not run an agent for a form")
}

func TestProtectFormThroughFeishuUsesBoundSelections(t *testing.T) {
	a := &protectFormAgent{&providerNativeAgent{active: "mock", providers: []core.ProviderConfig{{Name: "mock", BaseURL: "https://example.invalid", APIKey: "test-only-password"}}}}
	f := newNativeFormWorkers(t, map[string]core.Agent{"a": a}, "b")
	f.engine.SetProjectStateStore(core.NewProjectStateStore(t.TempDir() + "/state.json"))
	dir := t.TempDir()
	f.engine.SetProtectionResources([]credentialguard.Directory{{Name: "docs", Path: dir}}, nil, nil)
	card := f.command(t, "/protect on")
	field := func(v any, name string) map[string]any {
		return nativeFormFind(v, func(x map[string]any) bool { return x["name"] == name })
	}
	require.Equal(t, "multi_select_static", field(card, "features")["tag"])
	require.Equal(t, "multi_select_static", field(card, "directories")["tag"])
	require.Equal(t, "session", field(card, "scope")["initial_option"])
	saved := f.click(t, card, "/protect save", map[string]any{"scope": "session", "features": []any{"files", "env"}, "directories": []any{"r1"}})
	require.NotNil(t, saved.Card)
	result := nativeFormJSON(t, saved.Card.Data)
	require.Equal(t, []any{"files", "env"}, field(result, "features")["selected_values"])
	require.Equal(t, []any{"r1"}, field(result, "directories")["selected_values"])
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(raw), dir)
	require.NotContains(t, string(raw), "test-only-password")
	require.Contains(t, string(raw), "Saved.")
	stale := f.click(t, card, "/protect save", map[string]any{"scope": "project", "features": []any{"images"}})
	require.NotNil(t, stale.Card)
	staleRaw, _ := json.Marshal(stale.Card.Data)
	require.Contains(t, string(staleRaw), "expired")
	cleared := f.click(t, result, "/protect save", map[string]any{"scope": "session", "features": nil, "directories": nil})
	require.NotNil(t, cleared.Card)
	updated := nativeFormJSON(t, cleared.Card.Data)
	require.Empty(t, field(updated, "features")["selected_values"])
	require.Empty(t, field(updated, "directories")["selected_values"])
}
