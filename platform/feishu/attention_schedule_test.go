package feishu

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

type scheduledQuestionSession struct{ *readinessRelaySession }

func (s *scheduledQuestionSession) Send(string, string, []core.ImageAttachment, []core.FileAttachment) error {
	s.events <- core.Event{Type: core.EventToolUse, ToolName: "ask_question", RequestID: "choice"}
	s.events <- core.Event{Type: core.EventResult, Done: true, Content: "Finished."}
	return nil
}

func TestScheduledAttentionCreatesSeparateFeishuMentions(t *testing.T) {
	var mu sync.Mutex
	var notices []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "scheduled-fixture"})
		case "/open-apis/im/v1/messages":
			var req struct {
				Chat    string `json:"receive_id"`
				Type    string `json:"msg_type"`
				Content string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if r.Method != http.MethodPost || req.Chat != "oc_chat" || r.URL.Query().Get("receive_id_type") != "chat_id" {
				t.Error("expected a new message in the scheduled chat")
			}
			if req.Type == "text" {
				var body struct{ Text string }
				if err := json.Unmarshal([]byte(req.Content), &body); err != nil {
					t.Error(err)
				}
				if strings.Contains(body.Text, "<at ") {
					mu.Lock()
					notices = append(notices, body.Text)
					mu.Unlock()
				}
			}
			writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "om_test"}})
		default:
			t.Errorf("unexpected API operation: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p, err := New(map[string]any{
		"app_id": "scheduled-test", "app_secret": "fixture-only", "domain": server.URL,
		"enable_feishu_card": false, "reaction_emoji": "none", "done_emoji": "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &readinessRelaySession{id: "schedule", events: make(chan core.Event, 4)}
	a := &journeyAgent{&readinessRelayAgent{session: s}, &scheduledQuestionSession{s}}
	e := core.NewEngine("scheduled", a, []core.Platform{p}, t.TempDir()+"/sessions.json", core.LangEnglish)
	defer func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	}()
	e.SetReplyFooterEnabled(false)
	e.SetStreamPreviewCfg(core.StreamPreviewCfg{})
	e.SetAttentionNotify(core.AttentionNotifyCfg{Enabled: true, OnQuestion: true, OnTurnComplete: true, MentionUser: true})
	const key = "feishu:oc_chat:ou_owner"
	if err := e.ExecuteTimerJob(&core.TimerJob{ID: "one", SessionKey: key, Prompt: "Continue."}); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteCronJob(&core.CronJob{ID: "two", SessionKey: key, Prompt: "Continue."}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notices) != 4 {
		t.Fatalf("expected two independent mentions per job, got %v", notices)
	}
	i18n := core.NewI18n(core.LangEnglish)
	for i, text := range notices {
		kind := []core.MsgKey{core.MsgAttentionBlockedQuestion, core.MsgAttentionTurnComplete}[i%2]
		if !strings.HasPrefix(text, `<at user_id="ou_owner">`) || !strings.HasSuffix(text, i18n.T(kind)) {
			t.Errorf("mention %d: %q", i, text)
		}
	}
}
