package feishu

import (
	"errors"
	"log/slog"

	"github.com/chenhg5/cc-connect/core"
)

func (*interactivePlatform) SupportsCardCharts() bool { return true }

func renderChart(c core.CardChart) map[string]any {
	values := make([]map[string]any, 0, len(c.Points))
	for _, pt := range c.Points {
		values = append(values, map[string]any{"name": pt.Label, "value": pt.Value})
	}
	spec := map[string]any{"type": "bar", "title": map[string]any{"text": c.Title}, "data": map[string]any{"values": values}, "xField": "name", "yField": "value"}
	axis, ratio := "left", "4:3"
	if !c.Trend {
		axis = "bottom"
		spec["direction"], spec["xField"], spec["yField"] = "horizontal", "value", "name"
		if len(values) < 4 {
			ratio = "2:1"
		}
	} else if !c.Discrete {
		spec["type"] = "line"
	}
	if c.Percent {
		spec["axes"] = []map[string]any{{"orient": axis, "type": "linear", "min": 0, "max": 100}}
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
