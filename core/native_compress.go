package core

import (
	"context"
	"errors"
	"time"
)

func (e *Engine) runNativeCompress(native NativeContextCompressor, state *interactiveState, session *Session, sessions *SessionManager, key string, p Platform, replyCtx any, unlocked *bool, lockGen uint64) {
	timeout := e.eventIdleTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(e.ctx, timeout)
	defer cancel()
	stop := state.stopSignal()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	err := native.CompactContext(ctx)
	state.mu.Lock()
	state.compacting = false
	as, stopped := state.agentSession, state.stopped
	state.mu.Unlock()
	if stopped || as == nil || e.ctx.Err() != nil {
		return
	}
	result := MsgCompressDone
	if errors.Is(err, context.DeadlineExceeded) {
		result = MsgCompressTimeout
	} else if err != nil {
		result = MsgCompressFailed
	}
	e.reply(p, replyCtx, e.i18n.T(result))
	if !as.Alive() {
		e.cleanupInteractiveState(key, state)
		return
	}
	e.drainQueuedMessagesAfterCompress(state, session, sessions, key, unlocked, lockGen)
}
