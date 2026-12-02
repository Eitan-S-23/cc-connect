package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
)

type transferFeishuAgent struct {
	providers []core.ProviderConfig
	started   bool
}

func (*transferFeishuAgent) Name() string { return "fixture" }
func (a *transferFeishuAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	a.started = true
	return nil, nil
}
func (*transferFeishuAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (*transferFeishuAgent) Stop() error                             { return nil }
func (a *transferFeishuAgent) SetProviders(p []core.ProviderConfig)  { a.providers = p }
func (*transferFeishuAgent) SetActiveProvider(string) bool           { return true }
func (*transferFeishuAgent) GetActiveProvider() *core.ProviderConfig { return nil }
func (a *transferFeishuAgent) ListProviders() []core.ProviderConfig  { return a.providers }

func TestProviderTransferFeishuDirectAndNestedForwardReachImport(t *testing.T) {
	bundle := []byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":"shared","api_key":"fixture-key"}]}`)
	for _, kind := range []string{"file", "merge_forward"} {
		t.Run(kind, func(t *testing.T) {
			responses := make(chan string, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "tenant_access_token"):
					writeJSON(t, w, map[string]any{"code": 0, "tenant_access_token": "fixture-token", "expire": 7200})
				case strings.Contains(r.URL.Path, "/resources/"):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(bundle)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages/root"):
					items := []map[string]any{
						{"message_id": "root", "msg_type": "merge_forward"},
						{"message_id": "nested", "upper_message_id": "root", "msg_type": "merge_forward"},
						{"message_id": "child", "upper_message_id": "nested", "msg_type": "file", "body": map[string]any{"content": `{"file_key":"file_fixture","file_name":"cc-connect-providers.json"}`}},
					}
					writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"items": items}})
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reply"):
					var body struct {
						Content string `json:"content"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					responses <- body.Content
					writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "reply"}})
				default:
					t.Errorf("unexpected Feishu request: %s %s", r.Method, r.URL.Path)
					writeJSON(t, w, map[string]any{"code": 0})
				}
			}))
			defer server.Close()
			p := &Platform{platformName: "feishu", domain: server.URL, appID: "transfer-" + kind, appSecret: "fixture-secret", resourceDownloadHTTP: server.Client(), client: lark.NewClient("transfer-"+kind, "fixture-secret", lark.WithOpenBaseUrl(server.URL), lark.WithHttpClient(server.Client()))}
			p.userNameCache.Store("owner", "Owner")
			a := &transferFeishuAgent{}
			e := core.NewEngine("target", a, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
			e.SetAdminFrom("owner")
			t.Cleanup(func() { _ = e.Stop() })
			calls := 0
			e.SetProviderTransferFuncs(nil, func(data [][]byte) (*core.ProviderImportResult, error) {
				calls++
				if len(data) != 1 || !bytes.Equal(data[0], bundle) {
					t.Fatal("forward corrupted exported data")
				}
				return &core.ProviderImportResult{Added: []string{"shared"}, Providers: []core.ProviderConfig{{Name: "shared", APIKey: "fixture-key"}}}, nil
			})
			p.handler = e.ReceiveMessage
			p.dispatchMessage(context.Background(), kind, `{"file_key":"file_fixture","file_name":"cc-connect-providers.json"}`, nil, "root", "feishu:chat:owner", "owner", "", replyContext{messageID: "root", sessionKey: "feishu:chat:owner"}, "", 0)
			if calls != 1 || a.started || len(a.providers) != 1 {
				t.Fatalf("Feishu transfer: import calls=%d, agent started=%v, providers=%d", calls, a.started, len(a.providers))
			}
			select {
			case text := <-responses:
				if !strings.Contains(text, "1 added, 0 skipped") || strings.Contains(text, "fixture-key") {
					t.Fatal("missing or unsafe import feedback")
				}
			default:
				t.Fatal("no Feishu import response")
			}
		})
	}
}
