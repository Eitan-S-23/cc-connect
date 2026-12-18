package core

import (
	"fmt"
	"math"
	"sort"

	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/rivo/uniseg"
)

var sumChartModes = []string{"tokens", "turns", "calls", "hit", "off"}

// Preserve the distinction between a measured zero and a missing measurement.
func sumChartValue(mode string, s sumstore.Stats) (float64, bool, bool) {
	c := s.Total
	switch mode {
	case "turns":
		return float64(s.Turns), true, false
	case "calls":
		c = s.Calls
	case "hit":
		if s.CacheBase <= 0 || s.Hits.Samples == 0 {
			return 0, false, false
		}
		return math.Round(1000*float64(s.Hits.Value)/float64(s.CacheBase)) / 10, true, s.Hits.Samples < s.Turns+s.Retries
	}
	return float64(c.Value), c.Samples > 0, c.Samples < s.Turns+s.Retries
}

var sumChartViews = []string{"auto", "donut", "pie", "bar", "line", "area", "compare", "stack"}

func supportsSumView(view, metric string) bool {
	switch view {
	case "stack":
		return metric == "tokens"
	case "pie", "donut":
		return metric != "hit"
	}
	return true
}

func (l sumLabels) chartSelectors(b *CardBuilder, v sumView) string {
	labels := []string{"Tokens", l.turns, l.calls, l.hit + " (%)", l.noChart}
	var options []CardSelectOption
	var selected, metric string
	for i, key := range sumChartModes {
		next := v
		next.chart = key
		if key != "off" && !supportsSumView(next.view, key) {
			next.view = "auto"
		}
		opt := CardSelectOption{Text: l.chart + " · " + labels[i], Value: next.action()}
		options = append(options, opt)
		if key == v.chart {
			selected, metric = opt.Value, labels[i]
		}
	}
	b.Select(l.chart, options, selected)
	if v.chart == "off" {
		return ""
	}
	options = nil
	for i, key := range sumChartViews {
		if !supportsSumView(key, v.chart) {
			continue
		}
		next := v
		next.view = key
		opt := CardSelectOption{Text: l.view + " · " + l.views[i], Value: next.action()}
		options = append(options, opt)
		if key == v.view {
			selected = opt.Value
		}
	}
	b.Select(l.view, options, selected)
	return metric
}

func (l sumLabels) addSumCharts(b *CardBuilder, v sumView, total sumstore.Stats, groups, daily map[string]sumstore.Stats, rows map[sumstore.Key]sumstore.Stats) {
	if v.chart == "" {
		v.chart = "tokens"
		if total.Total.Samples == 0 && v.view != "stack" {
			v.chart = "turns"
		}
	}
	if v.view == "" || !supportsSumView(v.view, v.chart) && v.chart != "off" {
		v.view = "auto"
	}
	metric := l.chartSelectors(b, v)
	if v.chart == "off" {
		return
	}
	value, measured, partial := sumChartValue(v.chart, total)
	if !measured {
		b.Note(l.noSamples)
		return
	}
	if partial {
		metric += "*"
	}
	if v.view == "line" || v.view == "area" {
		l.addDailyChart(b, v, metric+" · "+l.perDay, daily, nil, nil)
		return
	}
	chart := CardChart{Kind: ChartBar, Title: metric + " · " + l.dims[v.dimension], Percent: v.chart == "hit"}
	if value > 0 && (v.view == "pie" || v.view == "donut" || v.view == "auto" && v.dimension == 0 && !chart.Percent) {
		chart.Kind = ChartDonut
		if v.view == "pie" {
			chart.Kind = ChartPie
		}
	}
	var ranked []ChartPoint
	for name, s := range groups {
		if n, ok, _ := sumChartValue(v.chart, s); ok {
			ranked = append(ranked, ChartPoint{Label: name, Value: n})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, z := ranked[i], ranked[j]
		if a.Value == z.Value {
			return a.Label < z.Label
		}
		return a.Value > z.Value
	})
	var rest float64
	if len(ranked) > 5 {
		if chart.Kind == ChartPie || chart.Kind == ChartDonut {
			for _, pt := range ranked[5:] {
				rest += pt.Value
			}
		} else {
			chart.Title += " · " + fmt.Sprintf(l.top, 5)
		}
		ranked = ranked[:5]
	}
	if v.view == "compare" {
		l.addDailyChart(b, v, chart.Title, daily, ranked, rows)
		return
	}
	for i, pt := range ranked {
		stats := groups[pt.Label]
		pt.Label = sumGroupLabel(i, pt.Label)
		if _, _, incomplete := sumChartValue(v.chart, stats); incomplete {
			pt.Label += "*"
		}
		if v.view == "stack" {
			chart.Kind = ChartStackedBar
			chart.Points = append(chart.Points, l.tokenStack(pt, stats)...)
		} else {
			chart.Points = append(chart.Points, pt)
		}
	}
	if rest > 0 {
		chart.Points = append(chart.Points, ChartPoint{Label: l.other, Value: rest})
	}
	b.Chart(chart)
	if v.view == "auto" && len(daily) > 1 {
		l.addDailyChart(b, v, metric+" · "+l.perDay, daily, nil, nil)
	}
}

func sumGroupLabel(i int, name string) string {
	// The ordinal keeps similar truncated labels distinct on a band axis.
	return fmt.Sprintf("%d. %s", i+1, shortChartLabel(sumLabel(name)))
}

func shortChartLabel(s string) string {
	if uniseg.StringWidth(s) <= 16 {
		return s
	}
	g := uniseg.NewGraphemes(s)
	width := 0
	for g.Next() {
		width += g.Width()
		if width > 15 {
			start, _ := g.Positions()
			return s[:start] + "…"
		}
	}
	return s
}
