package core

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RetrySupport provides common rate-limit classification and a producer barrier.
// Its zero value is ready. Adapters register Send and asynchronous turn producers
// before launching them, and finish only after emitting their final events and
// reaping per-turn processes. Persistent protocols also mark the native turn's
// lifetime, so a returned Send is never mistaken for a completed model turn.
type RetrySupport struct {
	mu       sync.Mutex
	work     int
	turn     bool
	changed  chan struct{}
	progress func(string)
}

func (s *RetrySupport) signalLocked() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

func (s *RetrySupport) BeginRetryWork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.work++
	s.signalLocked()
}

func (s *RetrySupport) EndRetryWork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.work--
	if s.work < 0 {
		panic("unbalanced retry producer")
	}
	s.signalLocked()
}

func (s *RetrySupport) StartRetryTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn = true
	s.signalLocked()
}

func (s *RetrySupport) RetryTurnActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

func (s *RetrySupport) FinishRetryTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn = false
	s.signalLocked()
}

func (s *RetrySupport) PrepareRetry(ctx context.Context) error {
	return s.WaitForTurnCompletion(ctx)
}

func (s *RetrySupport) WaitForTurnCompletion(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		ready := s.work == 0 && !s.turn
		if s.changed == nil {
			s.changed = make(chan struct{})
		}
		changed := s.changed
		s.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (s *RetrySupport) SetRetryProgressHandler(handler func(string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress = handler
}

func (s *RetrySupport) ReportRetryProgress(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.progress != nil {
		s.progress(text)
	}
}

func (s *RetrySupport) RateLimitRetryDelay(err error) (time.Duration, bool) {
	return RateLimitRetryDelay(err)
}

var http429Pattern = regexp.MustCompile(`(?i)\b(?:http(?: status)?|status(?: code)?|error|code)["\s:=]+429\b`)

var retryAfterPattern = regexp.MustCompile(`(?i)(?:retry[-_ ]?after|try again in)["\s:=]+([0-9]+(?:\.[0-9]+)?)\s*(ms|milliseconds?|s|seconds?|m|minutes?)?`)
var retryAfterDatePattern = regexp.MustCompile(`(?i)retry[-_ ]?after["\s:=]+([a-z]{3},\s*[0-9]{1,2}\s+[a-z]{3}\s+[0-9]{4}\s+[0-9]{2}:[0-9]{2}:[0-9]{2}\s+GMT)`)

func RateLimitRetryDelay(err error) (time.Duration, bool) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, false
	}
	text := strings.ToLower(err.Error())
	for _, permanent := range []string{"insufficient_quota", "quota_exceeded", "quota exhausted", "quota_exhausted", "quota exceeded", "quota depleted", "exceeded your current quota", "billing", "insufficient balance", "insufficient credit", "invalid_api_key", "invalid api key", "unauthorized", "unauthenticated", "model_not_found", "model not found", "unrecognized_model", "invalid_encrypted_content", "payment required", "credit balance", "quota has been exhausted", "resource_exhausted: quota", "authentication failed", "authentication_error", "permission denied", "invalid token", "invalid session", "session not found", "session expired", "context_length_exceeded", "quota limit reached", "out of credits", "balance exhausted"} {
		if strings.Contains(text, permanent) {
			return 0, false
		}
	}
	if !strings.Contains(text, "rate limit") && !strings.Contains(text, "rate_limit_exceeded") && !strings.Contains(text, "rate_limit_error") && !strings.Contains(text, "too many requests") && !http429Pattern.MatchString(text) {
		return 0, false
	}
	var serverDelay interface{ RetryAfter() time.Duration }
	if errors.As(err, &serverDelay) {
		return max(0, serverDelay.RetryAfter()), true
	}
	if match := retryAfterDatePattern.FindStringSubmatch(err.Error()); len(match) > 0 {
		if reset, parseErr := http.ParseTime(match[1]); parseErr == nil {
			return max(0, time.Until(reset)), true
		}
	}
	if match := retryAfterPattern.FindStringSubmatch(text); len(match) > 0 {
		value, _ := strconv.ParseFloat(match[1], 64)
		unit := time.Second
		if strings.HasPrefix(match[2], "ms") || strings.HasPrefix(match[2], "millisecond") {
			unit = time.Millisecond
		} else if strings.HasPrefix(match[2], "m") {
			unit = time.Minute
		}
		if value > float64((1<<63-1)/int64(unit)) {
			return 0, false // Do not retry earlier than an unrepresentable minimum.
		}
		return time.Duration(value * float64(unit)), true
	}
	return 0, true
}

var _ RateLimitRetrySession = (*RetrySupport)(nil)
