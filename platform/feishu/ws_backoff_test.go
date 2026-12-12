package feishu

import (
	"testing"
	"time"
)

func TestJitteredBackoff(t *testing.T) {
	if got := jitteredBackoff(0); got != 0 {
		t.Fatalf("jitteredBackoff(0) = %v, want 0", got)
	}
	base := 4 * time.Second
	minWant := 3 * time.Second
	maxWant := 5 * time.Second
	for range 50 {
		got := jitteredBackoff(base)
		if got < minWant || got > maxWant {
			t.Fatalf("jitteredBackoff(%v) = %v, want in [%v, %v]", base, got, minWant, maxWant)
		}
	}
}
