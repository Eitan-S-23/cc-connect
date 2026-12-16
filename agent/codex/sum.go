package codex

import "github.com/chenhg5/cc-connect/core"

type codexTurnMeter struct {
	previous codexTokenUsage
	usage    *core.TurnUsage
}

func (s *appServerSession) takeMeter() *core.TurnUsage {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	u := s.daily.usage
	s.daily = codexTurnMeter{}
	return u
}

// The first Total can include years of history. Only Last belongs to this
// turn. Later totals also let us detect duplicates and gaps in the stream.
func (m *codexTurnMeter) observe(n appServerThreadTokenUsageNotification) {
	last, total := n.TokenUsage.Last, n.TokenUsage.Total
	if last.InputTokens+last.OutputTokens <= 0 {
		return
	}
	delta := last
	if m.usage == nil {
		m.usage = &core.TurnUsage{Write: -1}
	} else {
		prev := m.previous
		if total.InputTokens+total.OutputTokens <= prev.InputTokens+prev.OutputTokens {
			return
		}
		delta.InputTokens = total.InputTokens - prev.InputTokens
		delta.OutputTokens = total.OutputTokens - prev.OutputTokens
		delta.CachedInputTokens = total.CachedInputTokens - prev.CachedInputTokens
		delta.ReasoningOutputTokens = total.ReasoningOutputTokens - prev.ReasoningOutputTokens
		if delta.InputTokens < 0 || delta.OutputTokens < 0 || delta.CachedInputTokens < 0 || delta.ReasoningOutputTokens < 0 {
			return
		}
		if delta.InputTokens != last.InputTokens || delta.OutputTokens != last.OutputTokens {
			m.usage.Calls = -1
		}
	}
	m.previous = total
	u := m.usage
	u.Input += delta.InputTokens
	u.Output += delta.OutputTokens
	u.Read += delta.CachedInputTokens
	u.Reasoning += delta.ReasoningOutputTokens
	if u.Calls >= 0 {
		u.Calls++
	}
}
func execMeter(raw map[string]any) *core.TurnUsage {
	usage, _ := raw["usage"].(map[string]any)
	if usage == nil {
		return nil
	}
	count := func(key string) int {
		if v, ok := usage[key].(float64); ok {
			return int(v)
		}
		return -1
	}
	return &core.TurnUsage{Input: count("input_tokens"), Output: count("output_tokens"), Read: count("cached_input_tokens"), Write: -1, Reasoning: count("reasoning_output_tokens"), Calls: -1}
}
