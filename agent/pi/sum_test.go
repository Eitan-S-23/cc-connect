package pi

import "testing"

func TestSumMessageEnd(t *testing.T) {
	s := &piSession{}
	for range 2 {
		s.handleMessageEnd(map[string]any{"message": map[string]any{"role": "assistant", "usage": map[string]any{"input": 1.0, "output": 3.0, "cacheRead": 4.0}}})
	}
	if u := s.takeTurnUsage(); u == nil || u.Input != 10 || u.Output != 6 || u.Write != -1 || u.Calls != 2 || s.takeTurnUsage() != nil {
		t.Fatal(u)
	}
}
