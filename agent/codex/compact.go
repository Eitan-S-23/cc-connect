package codex

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.NativeContextCompressor = (*appServerSession)(nil)

// thread/compact/start returns {}. Its notifications can arrive even before
// the response, so reserve the operation first. All fields use stateMu.
type manualCompact struct {
	turn      string
	compacted bool
	failed    bool
	finished  bool
	done      chan error
}

func (op *manualCompact) finish(err error) {
	if !op.finished {
		op.finished = true
		op.done <- err
	}
}

func (s *appServerSession) CompactContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.retrySendMu.TryLock() {
		return errors.New("send in progress")
	}
	thread := s.CurrentSessionID()
	s.stateMu.Lock()
	if thread == "" || !s.Alive() || s.currentTurn != "" || s.retryAwaitTurn != "" || s.compact != nil {
		s.stateMu.Unlock()
		s.retrySendMu.Unlock()
		return errors.New("no idle thread to compact")
	}
	op := &manualCompact{done: make(chan error, 1)}
	s.compact = op
	s.stateMu.Unlock()
	s.retrySendMu.Unlock()
	defer func() {
		s.stateMu.Lock()
		s.compact = nil
		s.stateMu.Unlock()
	}()

	timeout := appServerRequestTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	err := s.requestContext(ctx, "thread/compact/start", map[string]string{"threadId": thread}, nil, timeout)
	if err != nil {
		s.stateMu.Lock()
		unsettled := op.turn != "" && !op.finished
		s.stateMu.Unlock()
		if unsettled || ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			s.abortTransport()
		}
		return err
	}
	select {
	case err := <-op.done:
		return err
	case <-ctx.Done():
		// The server may still be compacting. Never steer queued user input
		// into that turn or mistake its late completion for a normal reply.
		s.abortTransport()
		return ctx.Err()
	case <-s.contextDone():
		return s.contextErr()
	}
}

func (s *appServerSession) handleCompactNotification(method string, raw json.RawMessage) bool {
	switch method {
	case "turn/started", "turn/completed", "item/started", "item/completed", "thread/compacted", "error":
	default:
		return false
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	op := s.compact
	if op == nil {
		return false
	}
	var n struct {
		ThreadID  string                `json:"threadId"`
		TurnID    string                `json:"turnId"`
		WillRetry bool                  `json:"willRetry"`
		Item      struct{ Type string } `json:"item"`
		Turn      struct {
			ID     string
			Status string
			Error  *rpcError
			Items  []struct{ Type string }
		} `json:"turn"`
	}
	if op.finished || json.Unmarshal(raw, &n) != nil || n.ThreadID != s.CurrentSessionID() {
		return true
	}
	id := n.TurnID
	if method == "turn/started" || method == "turn/completed" {
		id = n.Turn.ID
	}
	if id == "" || id == s.lastFinishedTurn || (op.turn != "" && id != op.turn) {
		return true
	}
	switch method {
	case "turn/started":
		op.turn = id
	case "thread/compacted", "item/completed":
		if method == "thread/compacted" || n.Item.Type == "contextCompaction" {
			op.turn, op.compacted = id, true
		}
	case "error":
		if !n.WillRetry && id == op.turn {
			op.failed = true
		}
	case "turn/completed":
		if id != op.turn {
			return true
		}
		s.lastFinishedTurn = id
		for _, item := range n.Turn.Items {
			if item.Type == "contextCompaction" {
				op.compacted = true
			}
		}
		if n.Turn.Status != "completed" || n.Turn.Error != nil || !op.compacted || op.failed {
			op.finish(errors.New("compaction did not complete"))
		} else {
			op.finish(nil)
		}
	}
	return true
}
