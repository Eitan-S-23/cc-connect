package feishu

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestSumChartCommandToNativeCallbacks(t *testing.T) {
	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agent, err := codex.New(map[string]any{"cmd": bin, "work_dir": dir, "backend": "app_server"})
	if err != nil {
		t.Fatal(err)
	}
	platform, err := New(map[string]any{"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true, "allow_from": "owner"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	e := core.NewEngine("sum", agent, []core.Platform{p}, filepath.Join(dir, "sessions.json"), core.LangChinese)
	store, err := sumstore.Open(dir, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	defer func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	}()
	e.SetSumStore(store)
	e.SetAdminFrom("owner")
	p.handler = e.ReceiveMessage
	e.OnPlatformReady(p)
	for i := range 3 {
		store.Record(time.Now().UTC().AddDate(0, 0, -i), sumstore.Key{Project: "sum", Agent: "helper"}, sumstore.Stats{Turns: 1, Total: sumstore.Counter{Value: 23, Samples: 1}, Calls: sumstore.Counter{Value: 4, Samples: 1}})
	}
	const key = "feishu:chat:owner"
	ch := make(chan cardFormResult, 1)
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), UserID: "owner", SessionKey: key, ReplyCtx: replyContext{chatID: "chat", sessionKey: key, formResult: ch}, Content: "/sum 7d"})
	var card *core.Card
	select {
	case r := <-ch:
		card = r.card
	case <-time.After(2 * time.Second):
		t.Fatal("no chart card")
	}
	if card == nil {
		t.Fatal("missing initial card")
	}
	if raw := renderCard(card, key); strings.Count(raw, "chart_spec") != 2 || !strings.Contains(raw, "Tokens 69") {
		t.Fatal(raw)
	}
	click := func(mode string) string {
		t.Helper()
		var value string
		for _, el := range card.Elements {
			if s, ok := el.(core.CardSelect); ok {
				for _, o := range s.Options {
					if strings.Contains(o.Value, "chart="+mode) {
						value = o.Value
					}
				}
			}
		}
		if value == "" {
			t.Fatal(mode)
		}
		r, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "owner"}, Action: &callback.CallBackAction{Tag: "select_static", Option: value, Value: map[string]any{"session_key": key}}, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original"}}})
		if err != nil || r == nil || r.Card == nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(r.Card.Data)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	if raw := click("calls"); strings.Count(raw, "chart_spec") != 2 || !strings.Contains(raw, `"value":12`) {
		t.Fatal(raw)
	}
	if raw := click("off"); strings.Contains(raw, "chart_spec") || !strings.Contains(raw, "Tokens 69") {
		t.Fatal(raw)
	}
	e.SetAdminFrom("other")
	if raw := click("tokens"); strings.Contains(raw, "chart_spec") || strings.Contains(raw, "Tokens 69") {
		t.Fatal("old card bypassed admin check")
	}
}

func TestSumChartNativeAndFallback(t *testing.T) {
	c := core.CardChart{Title: "Cache (%)", Percent: true, Points: []core.ChartPoint{{Label: "one", Value: 70.5}, {Label: "two", Value: 0}}}
	card := core.NewCard().Markdown("summary").Chart(c).Build()
	raw := renderCard(card, "key")
	for _, part := range []string{`"tag":"chart"`, `"type":"bar"`, `"direction":"horizontal"`, `"max":100`, `"value":70.5`, `"preview":true`} {
		if !strings.Contains(raw, part) {
			t.Fatal(raw)
		}
	}
	c.Trend = true
	spec := renderChart(c)["chart_spec"].(map[string]any)
	if spec["type"] != "line" || spec["xField"] != "name" {
		t.Fatal(spec)
	}
	c.Discrete = true
	if renderChart(c)["chart_spec"].(map[string]any)["type"] != "bar" {
		t.Fatal("gap connected")
	}
	for _, failure := range []error{classifyFeishuCardAPIError("reply", 230099, "invalid chart"), context.DeadlineExceeded} {
		calls := 0
		err := sendChartCompatible(card, "key", func(text string) error {
			calls++
			if calls == 1 {
				return failure
			}
			if !strings.Contains(text, "summary") || strings.Contains(text, "chart_spec") {
				t.Fatal(text)
			}
			return nil
		})
		if failure == context.DeadlineExceeded && (err != failure || calls != 1) || failure != context.DeadlineExceeded && (err != nil || calls != 2) || renderCard(card, "key") != raw {
			t.Fatal(calls, err)
		}
	}
}
func TestSumChartSelectorChecksActor(t *testing.T) {
	p, err := New(map[string]any{"app_id": "cli_test", "app_secret": "test", "enable_feishu_card": true, "allow_from": "ou_allowed"})
	if err != nil {
		t.Fatal(err)
	}
	ip := p.(*interactivePlatform)
	const option = "act:/sum 7d by=agent page=1 chart=hit"
	ip.SetAuthenticatedCardNavigationHandler(func(action, key, user string) *core.Card {
		if user != "ou_allowed" || action != option {
			t.Error(action, user)
		}
		return core.NewCard().Chart(core.CardChart{Title: "Hit", Points: []core.ChartPoint{{Label: "item", Value: 42}}}).Build()
	})
	for _, actor := range []string{"", "other", "ou_allowed"} {
		resp, err := ip.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: actor}, Action: &callback.CallBackAction{Tag: "select_static", Option: option, Value: map[string]any{"session_key": "feishu:chat:owner"}}, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original"}}})
		if err != nil {
			t.Fatal(err)
		}
		if actor != "ou_allowed" {
			if resp != nil {
				t.Fatal(resp)
			}
			continue
		}
		raw, err := json.Marshal(resp)
		if err != nil || !strings.Contains(string(raw), "chart_spec") {
			t.Fatal(string(raw), err)
		}
	}
}
