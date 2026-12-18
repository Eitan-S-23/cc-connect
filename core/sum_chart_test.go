package core

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/rivo/uniseg"
)

type sumChartPlatform struct {
	stubCardPlatform
	navigate AuthenticatedCardNavigationHandler
}

func (p *sumChartPlatform) SetAuthenticatedCardNavigationHandler(h AuthenticatedCardNavigationHandler) {
	p.navigate = h
}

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
		if len(charts) != 2 || len(charts[0].Points) != 1 || charts[0].Points[0] != (ChartPoint{Label: "1. " + label, Value: 55}) || !charts[0].Percent || charts[0].Kind != ChartBar || charts[1].Kind != ChartLine || charts[1].Points[0].Value != 100 || charts[1].Points[1].Value != 50 {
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
				if len(v.Options) != 5 || !strings.Contains(v.InitValue, "chart=hit") || !strings.Contains(v.InitValue, "view=auto") {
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
	if _, ok := parseSum([]string{"view=unknown"}); ok {
		t.Fatal("unknown chart view")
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
	sumTranslations[LangEnglish].addSumCharts(b, sumView{}, total, groups, nil, nil)
	ranked := sumCharts(b.Build())[0]
	if ranked.Kind != ChartDonut || len(ranked.Points) != 6 || ranked.Points[5] != (ChartPoint{Label: "Other", Value: 6}) || ranked.Points[0].Value != 8 || uniseg.StringWidth(ranked.Points[0].Label) > 19 || !strings.Contains(ranked.Title, "Turns") {
		t.Fatal(ranked)
	}
	s := sumstore.Stats{Turns: 2, Calls: sumstore.Counter{Samples: 1}}
	dailyChart := func(mode string, daily map[string]sumstore.Stats) CardChart {
		b := NewCard()
		sumTranslations[LangEnglish].addDailyChart(b, sumView{chart: mode, view: "line"}, "test", daily, nil, nil)
		return sumCharts(b.Build())[0]
	}
	d := dailyChart("calls", map[string]sumstore.Stats{"2026-01-01": s, "2026-01-02": {}, "2026-01-03": s})
	if d.Kind != ChartBar || len(d.Points) != 2 || d.Points[0] != (ChartPoint{Label: "01-01*", Value: 0}) {
		t.Fatal(d)
	}
	daily := map[string]sumstore.Stats{}
	for i := range 35 {
		daily[time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)] = s
	}
	if d := dailyChart("turns", daily); len(d.Points) != 31 || !strings.Contains(d.Title, "2026-01-05") {
		t.Fatal(d)
	}
}

func TestSumChartTokenStackCountsEachTokenOnce(t *testing.T) {
	counter := func(n int64) sumstore.Counter { return sumstore.Counter{Value: n, Samples: 2} }
	s := sumstore.Stats{Turns: 1, Retries: 1, Total: counter(125), Input: counter(105), Output: counter(20), Read: counter(70), Write: counter(10), Reasoning: counter(8)}
	check := func(want map[string]float64, partial bool) {
		t.Helper()
		points := sumTranslations[LangEnglish].tokenStack(ChartPoint{Label: "agent", Value: 125}, s)
		var total float64
		for _, pt := range points {
			n, ok := want[pt.Series]
			if !ok || n != pt.Value || pt.Value < 0 || partial != (strings.HasSuffix(pt.Label, "*") || strings.HasSuffix(pt.Series, "*")) {
				t.Fatal(points)
			}
			total += pt.Value
		}
		if len(points) != len(want) || total != 125 {
			t.Fatal(points)
		}
	}
	check(map[string]float64{"Other input": 25, "Cache read": 70, "Write": 10, "Out": 20}, false)
	s.Write = sumstore.Counter{}
	check(map[string]float64{"Other input": 35, "Cache read": 70, "Out": 20}, true)
	s.Read = counter(106)
	check(map[string]float64{"Other input": 105, "Out": 20}, true)
	s.Input.Samples++
	check(map[string]float64{"Tokens*": 125}, true)
}

func TestSumChartCompareUsesFilteredGroupsAndRecordedDays(t *testing.T) {
	e, _, _ := newRefreshTestEngine(t)
	p := &sumChartPlatform{}
	p.n = "charts"
	e.platforms = []Platform{p}
	s := setupSum(t, e)
	now := time.Now().UTC()
	for day := range 2 {
		for _, agent := range []string{"included", "excluded"} {
			for i := range 6 {
				if i == 3 && day == 1 {
					continue
				}
				k := sumstore.Key{Agent: agent, Project: e.name, Provider: fmt.Sprint(i)}
				s.Record(now.AddDate(0, 0, -day), k, sumstore.Stats{Turns: int64(i + 1)})
			}
		}
	}
	card := e.sumCard(p.n, "owner", strings.Fields("7d included by=provider chart=turns view=compare detail page=2"), true)
	charts := sumCharts(card)
	if len(charts) != 1 || charts[0].Kind != ChartGroupedBar || len(charts[0].Points) != 9 || !strings.Contains(charts[0].Title, "Top 5") {
		t.Fatal(charts)
	}
	for _, pt := range charts[0].Points {
		if pt.Value < 2 || pt.Value > 6 || pt.Series == "" {
			t.Fatal(pt)
		}
	}
	for _, el := range card.Elements {
		if row, ok := el.(CardActions); ok {
			for _, btn := range row.Buttons {
				if !strings.Contains(btn.Value, "chart=turns view=compare included") {
					t.Fatal(btn)
				}
			}
		}
	}
}
