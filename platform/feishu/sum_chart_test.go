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
	now := time.Now().UTC()
	for i := range 3 {
		for j, agent := range []string{"helper", "worker"} {
			n := int64((i + 1) * (j + 1))
			counter := func(value int64) sumstore.Counter { return sumstore.Counter{Value: n * value, Samples: 1} }
			store.Record(now.AddDate(0, 0, -i), sumstore.Key{Project: "sum", Agent: agent, Provider: "vendor-" + agent}, sumstore.Stats{
				Turns: 1, Total: counter(23), Input: counter(20), Output: counter(3), Read: counter(8), Write: counter(2),
				CacheBase: 20 * n, Hits: counter(8), Calls: counter(4),
			})
		}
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
	current := nativeFormJSON(t, renderCardMap(card, key))
	assertCard := func(count int, want ...string) {
		t.Helper()
		data, err := json.Marshal(current)
		if err != nil || strings.Count(string(data), "chart_spec") != count || strings.Contains(string(data), `"direction":"horizontal"`) {
			t.Fatalf("unexpected chart count or direction: %s", data)
		}
		for _, part := range want {
			if !strings.Contains(string(data), part) {
				t.Fatalf("missing %q: %s", part, data)
			}
		}
	}
	// Use the current rendered control and its session context, even after a callback has replaced the card.
	click := func(text string) {
		t.Helper()
		action := &callback.CallBackAction{}
		control := nativeFormFind(current, func(item map[string]any) bool {
			switch item["tag"] {
			case "select_static":
				for _, o := range item["options"].([]any) {
					option := o.(map[string]any)
					if option["text"].(map[string]any)["content"] == text {
						if item["width"] != "fill" {
							t.Fatal("narrow chart dropdown")
						}
						action.Option = option["value"].(string)
						return true
					}
				}
			case "button":
				return item["text"].(map[string]any)["content"] == text
			}
			return false
		})
		if control == nil {
			t.Fatalf("missing control %q", text)
		}
		action.Tag = control["tag"].(string)
		action.Value = control["value"].(map[string]any)
		r, err := p.onCardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "owner"}, Action: action, Context: &callback.Context{OpenChatID: "chat", OpenMessageID: "original"}}})
		if err != nil || r == nil || r.Card == nil {
			t.Fatalf("callback %q failed: %v", text, err)
		}
		current = nativeFormJSON(t, r.Card.Data)
	}
	assertCard(2, "Tokens 414", `"innerRadius":0.55`, `"type":"line"`, "66.7% · 1. worker", "33.3% · 2. helper")
	click("图表 · 饼图")
	assertCard(1, `"type":"pie"`, `"value":276`)
	if spec := nativeFormFind(current, func(m map[string]any) bool { return m["type"] == "pie" }); spec["innerRadius"] != nil {
		t.Fatal("pie retained donut hole")
	}
	click("图表 · 柱状图")
	assertCard(1, `"type":"bar"`, `"xField":"name"`)
	click("图表 · 每日面积图")
	assertCard(1, `"type":"area"`, `"value":207`)
	click("近 30 天")
	click("刷新")
	assertCard(1, `"type":"area"`, "Tokens 414", "近 30 天")
	click("图表 · 每日折线图")
	assertCard(1, `"type":"line"`)
	click("图表 · 多组趋势对比")
	assertCard(1, `"seriesField":"series"`, `"series":"1. worker"`, `"series":"2. helper"`)
	click("今天")
	assertCard(1, `"type":"bar"`, `"xField":["name","series"]`, `"stack":false`, "不足两天")
	click("近 7 天")
	assertCard(1, `"type":"line"`, `"seriesField":"series"`)
	click("指标 · 模型调用")
	assertCard(1, `"type":"line"`, `"value":24`)
	click("指标 · Tokens")
	click("图表 · Token 堆叠柱图")
	assertCard(1, `"stack":true`, `"series":"其余输入"`, `"series":"缓存读"`, `"series":"缓存写"`, `"series":"输出"`)
	click("供应商")
	click("指标 · 命中率 (%)")
	assertCard(2, `"type":"bar"`, `"max":100`, `"value":40`, "vendor-helper")
	click("指标 · 隐藏图表")
	assertCard(0, "Tokens 414")
	click("指标 · Tokens")
	click("Agent")
	click("图表 · 环形图")
	assertCard(1, `"innerRadius":0.55`)
	e.SetAdminFrom("other")
	click("图表 · 每日折线图")
	assertCard(0)
	if encoded, _ := json.Marshal(current); strings.Contains(string(encoded), "Tokens 414") {
		t.Fatal("old card bypassed admin check")
	}
}

func TestSumChartNativeAndFallback(t *testing.T) {
	c := core.CardChart{Title: "Cache (%)", Percent: true, Points: []core.ChartPoint{{Label: "one", Value: 70.5}, {Label: "two", Value: 0}}}
	card := core.NewCard().Markdown("summary").Chart(c).Build()
	raw := renderCard(card, "key")
	for _, part := range []string{`"tag":"chart"`, `"type":"bar"`, `"xField":"name"`, `"max":100`, `"value":70.5`, `"preview":true`} {
		if !strings.Contains(raw, part) {
			t.Fatal(raw)
		}
	}
	c.Kind = core.ChartLine
	spec := renderChart(c)["chart_spec"].(map[string]any)
	if spec["type"] != "line" || spec["xField"] != "name" {
		t.Fatal(spec)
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
