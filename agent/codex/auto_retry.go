package codex

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Progress is reported independently of rendering: assistant messages may be
// buffered until turn completion, and intermediate ones are rendered as thinking.
type retryProgress struct {
	retrySendMu sync.Mutex
	retryMu     sync.Mutex
	onProgress  func(string)
}

func (p *retryProgress) SetRetryProgressHandler(handler func(string)) {
	p.retryMu.Lock()
	defer p.retryMu.Unlock()
	p.onProgress = handler
}

func (p *retryProgress) reportRetryProgress(text string) {
	p.retryMu.Lock()
	defer p.retryMu.Unlock()
	if p.onProgress != nil {
		p.onProgress(text)
	}
}

func codexRateLimitRetryDelay(err error) (time.Duration, bool) {
	return core.RateLimitRetryDelay(err)
}

func (cs *codexSession) RateLimitRetryDelay(err error) (time.Duration, bool) {
	return codexRateLimitRetryDelay(err)
}

func (s *appServerSession) RateLimitRetryDelay(err error) (time.Duration, bool) {
	return codexRateLimitRetryDelay(err)
}

func waitRetryReady(ctx context.Context, ready func() bool) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ready() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (p *retryProgress) waitSend(ctx context.Context) error {
	return waitRetryReady(ctx, func() bool {
		if !p.retrySendMu.TryLock() {
			return false
		}
		p.retrySendMu.Unlock()
		return true
	})
}

func (cs *codexSession) PrepareRetry(ctx context.Context) error {
	if err := cs.waitSend(ctx); err != nil {
		return err
	}
	return waitRetryReady(ctx, func() bool {
		cs.cmdMu.Lock()
		defer cs.cmdMu.Unlock()
		// runTurn removes the process before draining output and releasing the turn.
		return len(cs.cmds) == 0 && !cs.turnInFlight.Load()
	})
}

func (s *appServerSession) PrepareRetry(ctx context.Context) error {
	if err := s.waitSend(ctx); err != nil {
		return err
	}
	s.stateMu.Lock()
	active := s.currentTurn != ""
	s.stateMu.Unlock()
	if active {
		return fmt.Errorf("previous turn is still active")
	}
	return waitRetryReady(ctx, func() bool {
		s.stateMu.Lock()
		defer s.stateMu.Unlock()
		return s.retryAwaitTurn == ""
	})
}

// The read loop can finish a fast failed turn before Send processes the RPC
// reply. That delayed reply must not resurrect the already finished turn.
func (s *appServerSession) recordStartedTurn(id string) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if id == "" || id == s.lastFinishedTurn || id == s.currentTurn {
		return
	}
	s.currentTurn = id
	s.pendingMsgs = s.pendingMsgs[:0]
}

var _ core.RateLimitRetrySession = (*codexSession)(nil)
var _ core.RateLimitRetrySession = (*appServerSession)(nil)

func (cs *codexSession) WaitForTurnCompletion(ctx context.Context) error { return cs.PrepareRetry(ctx) }
func (s *appServerSession) WaitForTurnCompletion(ctx context.Context) error {
	return s.PrepareRetry(ctx)
}
