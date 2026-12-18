package core

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"time"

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

func (l sumLabels) addSumCharts(b *CardBuilder, v sumView, total sumstore.Stats, groups, daily map[string]sumstore.Stats) {
	mode := v.chart
	if mode == "" {
		mode = "tokens"
		if total.Total.Samples == 0 {
			mode = "turns"
		}
	}
	labels := []string{"Tokens", l.turns, l.calls, l.hit + " (%)", l.noChart}
	var options []CardSelectOption
	var selected, metric string
	for i, key := range sumChartModes {
		next := v
		next.chart = key
		opt := CardSelectOption{Text: l.chart + " · " + labels[i], Value: next.action()}
		options = append(options, opt)
		if key == mode {
			selected, metric = opt.Value, labels[i]
		}
	}
	b.Select(l.chart, options, selected)
	if mode == "off" {
		return
	}
	_, measured, partial := sumChartValue(mode, total)
	if !measured {
		b.Note(l.noSamples)
		return
	}
	if partial {
		metric += "*"
	}
	chart := CardChart{Title: metric + " · " + l.dims[v.dimension], Percent: mode == "hit"}
	for group, s := range groups {
		if value, ok, _ := sumChartValue(mode, s); ok {
			chart.Points = append(chart.Points, ChartPoint{Label: group, Value: value})
		}
	}
	sort.Slice(chart.Points, func(i, j int) bool {
		a, z := chart.Points[i], chart.Points[j]
		if a.Value == z.Value {
			return a.Label < z.Label
		}
		return a.Value > z.Value
	})
	if len(chart.Points) > 5 {
		chart.Title += " · " + fmt.Sprintf(l.top, 5)
		chart.Points = chart.Points[:5]
	}
	for i := range chart.Points {
		point := &chart.Points[i]
		name := point.Label
		// The ordinal also keeps similar truncated labels distinct on a band axis.
		point.Label = fmt.Sprintf("%d. %s", i+1, shortChartLabel(sumLabel(name)))
		if _, _, incomplete := sumChartValue(mode, groups[name]); incomplete {
			point.Label += "*"
		}
	}
	b.Chart(chart)
	if len(daily) > 1 {
		b.Chart(sumDailyChart(mode, metric+" · "+l.perDay, daily))
	}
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

func sumDailyChart(mode, title string, daily map[string]sumstore.Stats) CardChart {
	chart := CardChart{Title: title, Percent: mode == "hit", Trend: true}
	days := slices.Sorted(maps.Keys(daily))
	// Bound all-time views without changing the totals or silently filling gaps.
	if len(days) > 31 {
		days = days[len(days)-31:]
		chart.Title += " · " + days[0] + " ~ " + days[len(days)-1]
	}
	var previous time.Time
	for _, day := range days {
		value, ok, partial := sumChartValue(mode, daily[day])
		date, err := time.Parse(time.DateOnly, day)
		if !ok || err != nil {
			continue
		}
		if !previous.IsZero() && date.Sub(previous) != 24*time.Hour {
			chart.Discrete = true
		}
		previous = date
		label := day
		if len(days[0]) >= 4 && len(days[len(days)-1]) >= 4 && days[0][:4] == days[len(days)-1][:4] {
			label = date.Format("01-02")
		}
		if partial {
			label += "*"
		}
		chart.Points = append(chart.Points, ChartPoint{Label: label, Value: value})
	}
	if len(chart.Points) < 2 {
		return CardChart{}
	}
	return chart
}
