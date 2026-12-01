package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRateLimitRetryAcrossProviderFormats(t *testing.T) {
	for _, tc := range []struct {
		text  string
		want  bool
		delay time.Duration
	}{
		{"rate_limit_error: retry-after: 1.5s", true, 1500 * time.Millisecond},
		{"HTTP 429 Too Many Requests; retry_after: 20ms", true, 20 * time.Millisecond},
		{`{"status":429,"message":"temporarily throttled"}`, true, 0},
		{"Too Many Requests", true, 0},
		{"HTTP 429 insufficient_quota", false, 0},
		{"HTTP 429 quota_exhausted", false, 0},
		{"HTTP 429 quota exceeded", false, 0},
		{"rate_limit_error model_not_found", false, 0},
		{"HTTP 429 invalid_encrypted_content", false, 0},
		{"HTTP 429 session not found", false, 0},
		{"HTTP 429 authentication_error", false, 0},
		{"rate limit: billing account disabled", false, 0},
		{"rate limit: invalid API key", false, 0},
		{"status 503 unavailable", false, 0},
		{"tool exited 429", false, 0},
		{"invalid_encrypted_content", false, 0},
		{"rate limit retry-after: 99999999999999999999s", false, 0},
	} {
		t.Run(tc.text, func(t *testing.T) {
			delay, ok := RateLimitRetryDelay(errors.New(tc.text))
			if ok != tc.want || delay != tc.delay {
				t.Fatalf("delay=%s eligible=%v", delay, ok)
			}
		})
	}
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded} {
		if _, ok := RateLimitRetryDelay(err); ok {
			t.Fatal("retrying cancellation/nil")
		}
	}
}

func TestRetrySupportWaitsForSendProducerAndNativeTurn(t *testing.T) {
	var s RetrySupport
	s.BeginRetryWork() // Send still processing an RPC reply.
	s.BeginRetryWork() // Reader has emitted an error, but its child is still alive.
	s.StartRetryTurn()
	wait := func(wantReady bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()
		err := s.PrepareRetry(ctx)
		if wantReady && err != nil || !wantReady && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ready=%v error=%v", wantReady, err)
		}
	}
	wait(false)
	s.EndRetryWork()
	wait(false)
	s.FinishRetryTurn()
	wait(false)
	s.EndRetryWork()
	wait(true)
	s.BeginRetryWork()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(s.PrepareRetry(ctx), context.Canceled) {
		t.Fatal("stop/off did not cancel readiness wait")
	}
	s.EndRetryWork()
	wait(true)
}
