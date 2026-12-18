package feishu

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/chenhg5/cc-connect/core"
)

func (*interactivePlatform) SupportsCardCharts() bool { return true }

func renderChart(c core.CardChart) map[string]any {
	pie := c.Kind == core.ChartPie || c.Kind == core.ChartDonut
	var total float64
	if pie {
		for _, pt := range c.Points {
			total += pt.Value
		}
	}
	values := make([]map[string]any, 0, len(c.Points))
	multiple := false
	for _, pt := range c.Points {
		row := map[string]any{"name": pt.Label, "value": pt.Value}
		if pie && total > 0 {
			row["name"] = fmt.Sprintf("%.1f%% · %s", 100*pt.Value/total, pt.Label)
		}
		if pt.Series != "" {
			row["series"] = pt.Series
			multiple = true
		}
		values = append(values, row)
	}
	spec := map[string]any{"title": map[string]any{"text": c.Title}, "data": map[string]any{"values": values}}
	ratio := "4:3"
	if pie || multiple {
		spec["legends"] = map[string]any{"visible": true, "orient": "bottom"}
		ratio = "1:1"
	}
	if pie {
		spec["type"], spec["categoryField"], spec["valueField"] = "pie", "name", "value"
		spec["outerRadius"] = 0.9
		if c.Kind == core.ChartDonut {
			spec["innerRadius"] = 0.55
		}
	} else {
		spec["type"], spec["xField"], spec["yField"] = "bar", "name", "value"
		if multiple {
			spec["seriesField"] = "series"
		}
		switch c.Kind {
		case core.ChartLine, core.ChartArea:
			spec["type"] = string(c.Kind)
		case core.ChartStackedBar:
			spec["stack"] = true
		case core.ChartGroupedBar:
			spec["xField"], spec["stack"] = []string{"name", "series"}, false
		}
		if c.Percent {
			spec["axes"] = []map[string]any{{"orient": "left", "type": "linear", "min": 0, "max": 100}}
		}
	}
	return map[string]any{"tag": "chart", "preview": true, "color_theme": "brand", "aspect_ratio": ratio, "chart_spec": spec}
}

// Only retry a definite card validation rejection. A transport error may follow delivery.
func sendChartCompatible(card *core.Card, key string, send func(string) error) error {
	err := send(renderCard(card, key))
	var api *feishuCardAPIError
	if card == nil || !errors.As(err, &api) || api.Code != 230099 {
		return err
	}
	fallback := *card
	fallback.Elements = nil
	for _, el := range card.Elements {
		if _, chart := el.(core.CardChart); !chart {
			fallback.Elements = append(fallback.Elements, el)
		}
	}
	if len(fallback.Elements) == len(card.Elements) {
		return err
	}
	slog.Warn("feishu: rejected chart card, retrying with text statistics", "sub_code", api.SubCode)
	return send(renderCard(&fallback, key))
}
