package core

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/sumstore"
)

// A total covers only attempts with both input and output. If the component
// counters cover different attempts, only the total is safe to plot.
func (l sumLabels) tokenStack(pt ChartPoint, s sumstore.Stats) []ChartPoint {
	if s.Input.Samples != s.Total.Samples || s.Output.Samples != s.Total.Samples || s.Input.Value+s.Output.Value != s.Total.Value {
		pt.Series = "Tokens*"
		return []ChartPoint{pt}
	}
	read, write := s.Read, s.Write
	if read.Samples > s.Input.Samples || write.Samples > s.Input.Samples || read.Value+write.Value > s.Input.Value {
		read, write = sumstore.Counter{}, sumstore.Counter{}
	}
	if (read.Samples < s.Input.Samples || write.Samples < s.Input.Samples) && !strings.HasSuffix(pt.Label, "*") {
		pt.Label += "*"
	}
	// Cache reads and writes are already included in input. The remainder
	// can include unreported cache activity, so do not call it a cache miss.
	points := []ChartPoint{{Label: pt.Label, Series: l.remainingInput, Value: float64(s.Input.Value - read.Value - write.Value)}}
	if read.Samples > 0 {
		points = append(points, ChartPoint{Label: pt.Label, Series: l.read, Value: float64(read.Value)})
	}
	if write.Samples > 0 {
		points = append(points, ChartPoint{Label: pt.Label, Series: l.write, Value: float64(write.Value)})
	}
	return append(points, ChartPoint{Label: pt.Label, Series: l.output, Value: float64(s.Output.Value)})
}

// Only the selected groups and display window need a second aggregation.
func (v sumView) comparison(days []string, ranked []ChartPoint, rows map[sumstore.Key]sumstore.Stats) map[string]map[string]sumstore.Stats {
	byGroup := make(map[string]map[string]sumstore.Stats, len(ranked))
	for _, pt := range ranked {
		byGroup[pt.Label] = make(map[string]sumstore.Stats)
	}
	for k, s := range rows {
		series := byGroup[v.group(k)]
		if series == nil || k.Day < days[0] || !v.matches(k) {
			continue
		}
		d := series[k.Day]
		d.Add(s)
		series[k.Day] = d
	}
	return byGroup
}

func (l sumLabels) addDailyChart(b *CardBuilder, v sumView, title string, daily map[string]sumstore.Stats, ranked []ChartPoint, rows map[sumstore.Key]sumstore.Stats) {
	chart := CardChart{Title: title, Kind: ChartLine, Percent: v.chart == "hit"}
	if v.view == "area" {
		chart.Kind = ChartArea
	}
	days := slices.Sorted(maps.Keys(daily))
	if len(days) == 0 {
		return
	}
	if len(days) > 31 {
		days = days[len(days)-31:]
		chart.Title += " · " + days[0] + " ~ " + days[len(days)-1]
	}
	var series map[string]map[string]sumstore.Stats
	if v.view == "compare" {
		series = v.comparison(days, ranked, rows)
	}
	var previous time.Time
	sparse := len(days) < 2
	for _, day := range days {
		date, err := time.Parse(time.DateOnly, day)
		if err != nil {
			continue
		}
		if !previous.IsZero() && date.Sub(previous) != 24*time.Hour {
			sparse = true
		}
		previous = date
		label := day
		if len(days[0]) >= 4 && len(days[len(days)-1]) >= 4 && days[0][:4] == days[len(days)-1][:4] {
			label = date.Format("01-02")
		}
		start := len(chart.Points)
		partial := false
		appendPoint := func(name string, stats sumstore.Stats) {
			value, ok, incomplete := sumChartValue(v.chart, stats)
			if !ok || stats.Turns == 0 {
				sparse = true
				return
			}
			partial = partial || incomplete
			chart.Points = append(chart.Points, ChartPoint{Label: label, Series: name, Value: value})
		}
		if series == nil {
			appendPoint("", daily[day])
		} else {
			for i, pt := range ranked {
				appendPoint(sumGroupLabel(i, pt.Label), series[pt.Label][day])
			}
		}
		// A single axis label per date keeps all series aligned.
		if partial {
			for i := start; i < len(chart.Points); i++ {
				chart.Points[i].Label += "*"
			}
		}
	}
	if len(chart.Points) == 0 {
		b.Note(l.noSamples)
		return
	}
	if sparse {
		if v.view == "auto" && len(chart.Points) == 1 {
			return
		}
		chart.Kind = ChartBar
		if series != nil {
			chart.Kind = ChartGroupedBar
		}
		b.Note(l.sparse)
	}
	b.Chart(chart)
}
