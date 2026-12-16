package codex

import "testing"

func TestSumThreadResumeDuplicatesAndGap(t *testing.T) {
	var n appServerThreadTokenUsageNotification
	n.TokenUsage.Total = codexTokenUsage{InputTokens: 1000, OutputTokens: 200, CachedInputTokens: 500}
	n.TokenUsage.Last = codexTokenUsage{InputTokens: 20, OutputTokens: 10, CachedInputTokens: 5}
	s := &appServerSession{}
	s.storeContextUsage(&n)
	s.storeContextUsage(&n)
	old := n
	n.TokenUsage.Total.InputTokens += 20
	n.TokenUsage.Total.OutputTokens += 10
	n.TokenUsage.Total.CachedInputTokens += 5
	s.storeContextUsage(&n)
	s.storeContextUsage(&old)
	if u := s.takeMeter(); u == nil || u.Input != 40 || u.Output != 20 || u.Read != 10 || u.Calls != 2 || u.Write != -1 {
		t.Fatalf("%+v", u)
	}
	if s.takeMeter() != nil {
		t.Fatal("counted twice")
	}
	s.storeContextUsage(&n)
	n.TokenUsage.Total.InputTokens += 100
	s.storeContextUsage(&n)
	if u := s.takeMeter(); u.Calls != -1 || u.Input != 120 {
		t.Fatalf("gap: %+v", u)
	}
	s.storeContextUsage(&n)
	s.storeContextUsage(nil)
	if s.takeMeter() != nil {
		t.Fatal("leaked previous turn")
	}
}
func TestSumExec(t *testing.T) {
	u := execMeter(map[string]any{"usage": map[string]any{"input_tokens": 100.0, "cached_input_tokens": 80.0, "output_tokens": 8.0}})
	if u.Input != 100 || u.Output != 8 || u.Read != 80 || u.Calls != -1 || u.Reasoning != -1 {
		t.Fatal(u)
	}
}
