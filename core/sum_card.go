package core

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/rivo/uniseg"
)

var sumPeriods = []string{"today", "yesterday", "7d", "30d", "month", "all"}
var sumDimensions = []string{"agent", "project", "provider", "model"}

type sumView struct {
	period, dimension, page int
	detail                  bool
	filter                  string
	chart                   string
	view                    string
}

func parseSum(args []string) (sumView, bool) {
	var v sumView
	for _, arg := range args {
		key := strings.ToLower(arg)
		switch {
		case slices.Contains(sumPeriods, key):
			v.period = slices.Index(sumPeriods, key)
		case strings.HasPrefix(key, "by="):
			v.dimension = slices.Index(sumDimensions, key[3:])
			if v.dimension < 0 {
				return v, false
			}
		case strings.HasPrefix(key, "page="):
			n, err := strconv.Atoi(key[5:])
			if err != nil || n < 1 {
				return v, false
			}
			v.page = n - 1
		case key == "detail":
			v.detail = true
		case strings.HasPrefix(key, "chart="):
			v.chart = strings.TrimPrefix(key, "chart=")
			if !slices.Contains(sumChartModes, v.chart) {
				return v, false
			}
		case strings.HasPrefix(key, "view="):
			v.view = strings.TrimPrefix(key, "view=")
			if !slices.Contains(sumChartViews, v.view) {
				return v, false
			}
		case v.filter == "" && len(arg) <= 160:
			v.filter = arg
		default:
			return v, false
		}
	}
	return v, true
}
func (v sumView) action() string {
	a := fmt.Sprintf("act:/sum %s by=%s page=%d", sumPeriods[v.period], sumDimensions[v.dimension], v.page+1)
	if v.detail {
		a += " detail"
	}
	if v.chart != "" {
		a += " chart=" + v.chart
	}
	if v.view != "" {
		a += " view=" + v.view
	}
	if v.filter != "" {
		a += " " + v.filter
	}
	return a
}
func (v sumView) days(today string) (string, string) {
	d, _ := time.Parse(time.DateOnly, today)
	switch sumPeriods[v.period] {
	case "yesterday":
		y := d.AddDate(0, 0, -1).Format(time.DateOnly)
		return y, y
	case "7d":
		return d.AddDate(0, 0, -6).Format(time.DateOnly), today
	case "30d":
		return d.AddDate(0, 0, -29).Format(time.DateOnly), today
	case "month":
		return today[:8] + "01", today
	case "all":
		return "", today
	}
	return today, today
}

func sumButtons(b *CardBuilder, buttons ...CardButton) {
	for len(buttons) > 0 {
		n := 1
		if len(buttons) > 1 && uniseg.StringWidth(buttons[0].Text) <= 10 && uniseg.StringWidth(buttons[1].Text) <= 10 {
			n = 2
		}
		b.ButtonsEqual(buttons[:n]...)
		buttons = buttons[n:]
	}
}

func (e *Engine) sumCard(platform, user string, args []string, interactive bool) *Card {
	l, ok := sumTranslations[e.i18n.CurrentLang()]
	if !ok {
		l = sumTranslations[LangEnglish]
	}
	fail := func(text string) *Card { return e.simpleCard(l.title, "grey", text) }
	if e.relayCommandDisabled("sum", user) {
		return fail(e.i18n.Tf(MsgCommandDisabled, "/sum"))
	}
	if user == "" || !e.isAdmin(user) {
		return fail(e.i18n.Tf(MsgAdminRequired, "/sum"))
	}
	project := e.name
	if e.relayManager != nil && e.relayManager.instanceAuthority(e.peerOwner(&Message{Platform: platform, UserID: user})) {
		project = ""
	}
	if e.sumStore == nil {
		return fail(l.unavailable)
	}
	v, ok := parseSum(args)
	if !ok {
		return fail(sumHelp)
	}
	first, last := v.days(e.sumStore.Date(time.Now()))
	rows, err := e.sumStore.Query(first, last, project)
	if err != nil {
		return fail(l.unavailable)
	}
	groups := map[string]sumstore.Stats{}
	charts, ok := e.platformForName(platform).(CardChartSender)
	showCharts := interactive && ok && charts.SupportsCardCharts()
	var daily map[string]sumstore.Stats
	if showCharts && v.chart != "off" && (first != last || v.view == "line" || v.view == "area" || v.view == "compare") {
		daily = make(map[string]sumstore.Stats)
	}
	var total sumstore.Stats
	for k, s := range rows {
		if !v.matches(k) {
			continue
		}
		name := v.group(k)
		g := groups[name]
		g.Add(s)
		groups[name] = g
		total.Add(s)
		if daily != nil {
			d := daily[k.Day]
			d.Add(s)
			daily[k.Day] = d
		}
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := groups[names[i]], groups[names[j]]
		x, y := a.Input.Value+a.Output.Value, b.Input.Value+b.Output.Value
		if x != y {
			return x > y
		}
		return names[i] < names[j]
	})
	scope := l.instance
	if project != "" {
		scope = l.dims[1] + " · " + project
	}
	if v.filter != "" {
		scope += " · " + v.filter
	}
	dates := last
	if first != "" && first != last {
		dates = first + " ~ " + last
	} else if first == "" {
		dates = "… ~ " + last
	}
	b := NewCard().Title(l.title+" · "+l.periods[v.period], "blue").Markdown(sumLabel(scope) + "\n" + dates)
	if total.Turns == 0 {
		b.Markdown(l.empty)
	} else {
		b.Markdown(l.format(total, true))
		if showCharts {
			l.addSumCharts(b, v, total, groups, daily, rows)
		}
	}
	size := 5
	if v.detail {
		size = 2
	}
	pages := max(1, (len(names)+size-1)/size)
	v.page = min(v.page, pages-1)
	if len(names) > 0 {
		b.Markdown(fmt.Sprintf("**%s** · %d/%d", l.dims[v.dimension], v.page+1, pages))
		for _, name := range names[v.page*size : min(len(names), (v.page+1)*size)] {
			b.Markdown("**" + sumLabel(name) + "**\n" + l.format(groups[name], v.detail))
		}
	}
	b.Note(l.note)
	if !interactive {
		return b.Markdown(sumHelp).Build()
	}
	var nav []CardButton
	if v.page > 0 {
		prev := v
		prev.page--
		nav = append(nav, DefaultBtn(l.prev, prev.action()))
	}
	if v.page+1 < pages {
		next := v
		next.page++
		nav = append(nav, DefaultBtn(l.next, next.action()))
	}
	sumButtons(b, nav...)
	toggle := v
	toggle.detail = !v.detail
	toggle.page = 0
	label := l.detail
	if v.detail {
		label = l.overview
	}
	sumButtons(b, DefaultBtn(label, toggle.action()), DefaultBtn(l.refresh, v.action()))
	for i, labels := range [][]string{l.dims[:], l.periods[:]} {
		var row []CardButton
		for j, text := range labels {
			target := v
			target.page = 0
			active := false
			if i == 0 {
				target.dimension = j
				active = j == v.dimension
			} else {
				target.period = j
				active = j == v.period
			}
			btn := DefaultBtn(text, target.action())
			if active {
				btn.Type = "primary"
			}
			row = append(row, btn)
		}
		sumButtons(b, row...)
	}
	return b.Build()
}

func sumLabel(s string) string {
	if s == "" {
		return "?"
	}
	return strings.NewReplacer("<", "(", ">", ")", "[", "(", "]", ")", "*", "", "`", "", "\n", " ", "\r", " ").Replace(s)
}

func (v sumView) matches(k sumstore.Key) bool {
	return v.filter == "" || strings.EqualFold(v.filter, k.Project) || strings.EqualFold(v.filter, k.Agent)
}

func (v sumView) group(k sumstore.Key) string {
	return [...]string{k.Agent, k.Project, k.Provider, k.Model}[v.dimension]
}

const sumHelp = "/sum [today|yesterday|7d|30d|month|all] [agent/project] [by=agent|project|provider|model] [detail] [page=2] [chart=tokens|calls|hit|turns|off] [view=auto|donut|pie|bar|line|area|compare|stack]"

func (l sumLabels) format(s sumstore.Stats, detail bool) string {
	number := func(c sumstore.Counter) string {
		if c.Samples == 0 {
			return "?"
		}
		n := strconv.FormatInt(c.Value, 10)
		if c.Samples < s.Turns+s.Retries {
			n += "*"
		}
		return n
	}
	ratio := func(n, d int64) string {
		if d <= 0 {
			return "?"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(d))
	}
	hit := ratio(s.Hits.Value, s.CacheBase)
	if s.CacheBase > 0 && s.Hits.Samples < s.Turns+s.Retries {
		hit += "*"
	}
	text := fmt.Sprintf("Tokens %s · %s %d\n%s %s · %s %s", number(s.Total), l.turns, s.Turns, l.calls, number(s.Calls), l.hit, hit)
	if !detail {
		return text
	}
	tps := "?"
	if s.Elapsed > 0 {
		tps = fmt.Sprintf("%.1f", float64(s.TimedOutput)/s.Elapsed.Seconds())
	}
	return text + fmt.Sprintf("\n%s %s · %s %s\n%s %s · %s %s\n%s %s · %s %d\n%s %s · %s %d\n%s %d · %s %s TPS", l.input, number(s.Input), l.output, number(s.Output), l.read, number(s.Read), l.write, number(s.Write), l.thinking, number(s.Reasoning), l.tools, s.Tools, l.success, ratio(s.Turns-s.Failures, s.Turns), l.failed, s.Failures, l.retries, s.Retries, l.avg, tps)
}
