package antigravity

import (
	"encoding/json"
	"testing"
)

func TestSumCacheInclusion(t *testing.T) {
	for _, body := range []string{`{"usage":{"input_tokens":8,"cache_read_tokens":2,"output_tokens":5,"total_tokens":15}}`, `{"usage":{"input_tokens":10,"cache_read_tokens":2,"output_tokens":5,"total_tokens":15}}`} {
		s := agyTurnStream{session: &antigravitySession{}}
		if err := json.Unmarshal([]byte(body), &s.result); err != nil {
			t.Fatal(err)
		}
		u := s.terminal().TurnUsage
		if u == nil || u.Input != 10 || u.Read != 2 || u.Output != 5 {
			t.Fatal(u)
		}
	}
}
