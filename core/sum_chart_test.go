package core

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/rivo/uniseg"
)

type sumChartPlatform struct{ stubCardPlatform }

func (*sumChartPlatform) SupportsCardCharts() bool { return true }
func sumCharts(c *Card) []CardChart {
	var out []CardChart
	for _, el := range c.Elements {
		if chart, ok := el.(CardChart); ok {
			out = append(out, chart)
		}
	}
	return out
}
func TestSumChartScopeAndSelectors(t *testing.T) {
	e, _, _ := newRefreshTestEngine(t)
	p := &sumChartPlatform{}
	p.n = "charts"
	e.platforms = []Platform{p}
	s := setupSum(t, e)
	now := time.Now().UTC()
	k := sumstore.Key{Agent: "helper", Project: e.name, Provider: "vendor", Model: "model-A"}
	sample := func(n, hits int64) sumstore.Stats {
		return sumstore.Stats{Turns: 1, CacheBase: n, Hits: sumstore.Counter{Value: hits, Samples: 1}, Total: sumstore.Counter{Value: n, Samples: 1}}
	}
	s.Record(now, k, sample(90, 45))
	s.Record(now.AddDate(0, 0, -1), k, sample(10, 10))
	s.Record(now, sumstore.Key{Project: "private", Agent: "secret"}, sample(1000, 1000))
	card := func(args string) *Card {
		return e.renderCardForPlatform(p, e.sumCard(p.Name(), "owner", strings.Fields(args), true))
	}
	for i, label := range []string{k.Agent, k.Project, k.Provider, k.Model} {
		c := card("7d by=" + sumDimensions[i] + " chart=hit detail")
		charts := sumCharts(c)
		if len(charts) != 2 || len(charts[0].Points) != 1 || charts[0].Points[0] != (ChartPoint{Label: "1. " + label, Value: 55}) || !charts[0].Percent || charts[1].Discrete || !charts[1].Trend || charts[1].Points[0].Value != 100 || charts[1].Points[1].Value != 50 {
			t.Fatalf("%+v", charts)
		}
		for _, el := range c.Elements {
			switch v := el.(type) {
			case CardActions:
				for _, btn := range v.Buttons {
					if !strings.Contains(btn.Value, "chart=hit") {
						t.Fatal(btn)
					}
				}
			case CardSelect:
				if len(v.Options) != 5 || !strings.Contains(v.InitValue, "chart=hit") {
					t.Fatal(v)
				}
			}
		}
	}
	if len(sumCharts(card("chart=off"))) != 0 || len(sumCharts(e.sumCard("charts", "guest", nil, true))) != 0 || len(sumCharts(e.sumCard("plain", "owner", nil, true))) != 0 || len(sumCharts(e.sumCard("charts", "owner", nil, false))) != 0 {
		t.Fatal("unexpected chart")
	}
	if _, ok := parseSum([]string{"chart=other"}); ok {
		t.Fatal("unknown metric")
	}
	if c := card("chart=calls"); len(sumCharts(c)) != 0 || !strings.Contains(c.RenderText(), "No measurements") {
		t.Fatal(c.RenderText())
	}
	rm := NewRelayManager("")
	rm.RegisterEngine(e.name, e)
	e.SetRelayManager(rm)
	defer func() {
		if err := rm.Close(); err != nil {
			t.Error(err)
		}
	}()
	rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: e.name, Platform: p.Name(), User: "owner"}})
	if got := sumCharts(card("all"))[0].Points; len(got) != 2 || got[0].Value != 1000 {
		t.Fatal(got)
	}
	if got := sumCharts(card("all helper"))[0].Points; len(got) != 1 || got[0].Value != 100 {
		t.Fatal(got)
	}
	rm.SetInstanceAdmins(nil)
	if len(sumCharts(card("all private"))) != 0 {
		t.Fatal("revocation ignored")
	}
}
func TestSumChartMissingDaysAndRanking(t *testing.T) {
	var total sumstore.Stats
	groups := map[string]sumstore.Stats{}
	for i := 0; i < 8; i++ {
		s := sumstore.Stats{Turns: int64(i + 1)}
		groups[fmt.Sprintf("多语言很长的项目名测试%d", i)] = s
		total.Add(s)
	}
	b := NewCard()
	sumTranslations[LangEnglish].addSumCharts(b, sumView{}, total, groups, nil)
	ranked := sumCharts(b.Build())[0]
	if len(ranked.Points) != 5 || ranked.Points[0].Value != 8 || uniseg.StringWidth(ranked.Points[0].Label) > 19 || !strings.Contains(ranked.Title, "Turns") {
		t.Fatal(ranked)
	}
	s := sumstore.Stats{Turns: 2, Calls: sumstore.Counter{Samples: 1}}
	d := sumDailyChart("calls", "test", map[string]sumstore.Stats{"2026-01-01": s, "2026-01-02": {}, "2026-01-03": s})
	if !d.Discrete || len(d.Points) != 2 || d.Points[0] != (ChartPoint{Label: "01-01*", Value: 0}) {
		t.Fatal(d)
	}
	daily := map[string]sumstore.Stats{}
	for i := range 35 {
		daily[time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)] = s
	}
	if d := sumDailyChart("turns", "test", daily); len(d.Points) != 31 || !strings.Contains(d.Title, "2026-01-05") {
		t.Fatal(d)
	}
}
