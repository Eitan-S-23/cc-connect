package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// RateLimitRetrySession opts an adapter into same-session continuation. A delay
// is a server-specified minimum. PrepareRetry must quiesce the failed producer
// before the engine drains its events and sends another prompt. The check is
// idempotent: the engine repeats it after the cooldown to validate readiness.
type RateLimitRetrySession interface {
	RateLimitRetryDelay(error) (time.Duration, bool)
	PrepareRetry(context.Context) error
	SetRetryProgressHandler(func(string))
}

type autoRetryRun struct {
	mu                       sync.Mutex
	ctx                      context.Context
	cancel                   context.CancelFunc
	userKey                  string
	interactiveKey           string
	sourceKey                string
	threadID                 string
	selection                time.Time
	attempts                 int
	next                     time.Time
	delays                   [3]time.Duration
	completed                []Event // late native completion, replayed without sending another prompt
	encryptedRepairAttempted bool
	encryptedBarrierPrepared bool
}

func (e *Engine) resetAutoRetryForQueued(r *autoRetryRun) {
	if r == nil {
		return
	}
	e.autoRetryMu.Lock()
	defer e.autoRetryMu.Unlock()
	r.cancel()
	r.ctx, r.cancel = context.WithCancel(e.ctx)
	r.mu.Lock()
	r.attempts, r.next = 0, time.Time{}
	r.encryptedRepairAttempted = false
	r.encryptedBarrierPrepared = false
	r.mu.Unlock()
}

func (e *Engine) autoRetryEnabled() bool {
	return e.projectState != nil && e.projectState.AutoRetryEnabled()
}

func (e *Engine) cancelAutoRetry(userKey string) {
	e.autoRetryMu.Lock()
	defer e.autoRetryMu.Unlock()
	for _, r := range e.autoRetryRuns {
		if userKey == "" || r.userKey == userKey || r.sourceKey == userKey {
			r.cancel()
		}
	}
}

func (e *Engine) beginAutoRetry(key string, session *Session, sessions *SessionManager, sourceKeys ...string) *autoRetryRun {
	ctx, cancel := context.WithCancel(e.ctx)
	r := &autoRetryRun{ctx: ctx, cancel: cancel, interactiveKey: key, threadID: session.GetAgentSessionID(), delays: [3]time.Duration{0, 15 * time.Second, 60 * time.Second}}
	r.selection = session.GetExplicitActivatedAt()
	if len(sourceKeys) > 0 {
		r.sourceKey = sourceKeys[0]
	}
	sessions.mu.RLock()
	for userKey, id := range sessions.activeSession {
		if id == session.ID {
			r.userKey = userKey
			break
		}
	}
	sessions.mu.RUnlock()
	e.autoRetryMu.Lock()
	defer e.autoRetryMu.Unlock()
	if e.autoRetryRuns == nil {
		e.autoRetryRuns = make(map[string]*autoRetryRun)
	}
	if old := e.autoRetryRuns[key]; old != nil {
		old.cancel()
	}
	e.autoRetryRuns[key] = r
	return r
}

func isRetryProgressText(text string) bool {
	return strings.TrimSpace(text) != "" && !isSilentReply(text) && strings.TrimSpace(text) != heartbeatCompletionMarker
}

func (r *autoRetryRun) progressText(text string) {
	if !isRetryProgressText(text) {
		return
	}
	r.mu.Lock()
	r.attempts = 0
	r.mu.Unlock()
}

func (r *autoRetryRun) claimEncryptedRepair() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.encryptedRepairAttempted {
		return false
	}
	r.encryptedRepairAttempted = true
	return true
}

func (r *autoRetryRun) observe(event Event) {
	if r == nil || event.Error != nil || event.Synthetic {
		return
	}
	switch event.Type {
	case EventText:
		r.progressText(event.Content)
	case EventToolResult:
		if retryToolSucceeded(event) {
			r.progressText("tool completed")
		}
	}
}

func retryToolSucceeded(event Event) bool {
	if event.Type != EventToolResult || event.Error != nil || event.Synthetic {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(event.ToolStatus))
	switch status {
	case "canceled", "cancelled", "aborted", "interrupted", "timeout", "timed_out", "failed", "error":
		return false
	}
	if (event.ToolSuccess != nil && !*event.ToolSuccess) || (event.ToolExitCode != nil && *event.ToolExitCode != 0) {
		return false
	}
	return (event.ToolSuccess != nil && *event.ToolSuccess) || (event.ToolExitCode != nil && *event.ToolExitCode == 0) || status == "completed" || status == "success" || status == "succeeded"
}

func (e *Engine) retryStillCurrent(r *autoRetryRun, state *interactiveState, session *Session, sessions *SessionManager, as AgentSession) bool {
	if r.ctx.Err() != nil || !e.autoRetryEnabled() || r.userKey == "" || !as.Alive() || session.historyBlocked() {
		return false
	}
	state.mu.Lock()
	ok := !state.stopped && !state.protectionRestart && !state.attentionStopRequested && state.agentSession == as && len(state.pendingMessages) == 0
	state.mu.Unlock()
	if !ok || sessions.ActiveSessionID(r.userKey) != session.ID || e.queue.hasReady(r.userKey, session.ID) {
		return false
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession || as.CurrentSessionID() != id {
		return false
	}
	if r.threadID == "" {
		r.threadID = id
	}
	return r.threadID == id
}

func (e *Engine) waitAutoRetry(r *autoRetryRun, state *interactiveState, session *Session, sessions *SessionManager, as AgentSession, policy RateLimitRetrySession, err error) bool {
	if errors.Is(err, errRecoveryUnconfirmed) {
		return false
	}
	delay, eligible := policy.RateLimitRetryDelay(err)
	if !eligible {
		return false
	}
	if !e.retryStillCurrent(r, state, session, sessions, as) {
		if r.ctx.Err() == nil && e.autoRetryEnabled() {
			state.mu.Lock()
			p, replyCtx := state.platform, state.replyCtx
			state.mu.Unlock()
			e.send(p, replyCtx, e.i18n.T(MsgAutoRetryUnavailable))
		}
		return false
	}
	r.mu.Lock()
	if r.attempts >= len(r.delays) {
		r.mu.Unlock()
		state.mu.Lock()
		p, replyCtx := state.platform, state.replyCtx
		state.mu.Unlock()
		e.send(p, replyCtx, e.i18n.T(MsgAutoRetryExhausted))
		return false
	}
	if delay < r.delays[r.attempts] {
		delay = r.delays[r.attempts]
	}
	r.next = time.Now().Add(delay)
	attempt := r.attempts + 1
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.next = time.Time{}; r.mu.Unlock() }()
	state.mu.Lock()
	p, replyCtx := state.platform, state.replyCtx
	stop := state.stopCh
	state.mu.Unlock()
	e.send(p, replyCtx, e.i18n.Tf(MsgAutoRetryScheduled, attempt, delay.Round(time.Second).String()))
	// Keep consuming the old producer while waiting. It may still emit enough
	// events to fill its channel, or finish its own native retry successfully.
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	prepared := make(chan error, 1)
	prepareDeadline := ctx.Done()
	go func(ctx context.Context, result chan<- error) { result <- policy.PrepareRetry(ctx) }(ctx, prepared)
	var late []Event
	lateBytes := 0
	completed, rejected, lateProgress := false, false, false
	observe := func(event Event) {
		r.observe(event)
		if event.Error != nil {
			if e.holdContextQueueFailure(state, session, sessions, r.interactiveKey, event.Error, r) {
				e.sendWithCard(p, replyCtx, e.contextPauseCard(r.interactiveKey, session, ""))
				rejected = true
				return
			}
			completed, lateProgress = false, false
			if minimum, ok := policy.RateLimitRetryDelay(event.Error); !ok {
				rejected = true
			} else if minimum > 0 {
				r.mu.Lock()
				r.next = maxTime(r.next, time.Now().Add(minimum))
				r.mu.Unlock()
			}
			return
		}
		if event.Synthetic {
			return
		}
		if (event.Type == EventText && isRetryProgressText(event.Content)) || retryToolSucceeded(event) {
			lateProgress = true
		}
		if event.Type == EventResult && event.Done && (lateProgress || isRetryProgressText(event.Content)) {
			completed = true
		}
		lateBytes += len(event.Content) + len(event.ToolResult)
		if len(late) >= 256 || lateBytes > recoveryHistoryLimit {
			rejected = true
			return
		}
		late = append(late, event)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	selectionCheck := time.NewTicker(250 * time.Millisecond)
	defer selectionCheck.Stop()
	ready, elapsed, rechecked := false, false, false
	events := as.Events()
	for {
		if ready && completed && !rejected {
			if !e.retryStillCurrent(r, state, session, sessions, as) {
				return false
			}
			r.completed = late
			return true
		}
		if ready && elapsed {
			if rechecked {
				break
			}
			// A terminal pane or persistent connection can change during the
			// cooldown. Revalidate immediately before claiming the next Send.
			cancel()
			ctx, cancel = context.WithTimeout(r.ctx, 30*time.Second)
			defer cancel()
			prepared = make(chan error, 1)
			prepareDeadline = ctx.Done()
			go func(ctx context.Context, result chan<- error) { result <- policy.PrepareRetry(ctx) }(ctx, prepared)
			ready, rechecked = false, true
		}
		select {
		case <-timer.C:
			r.mu.Lock()
			remaining := time.Until(r.next)
			r.mu.Unlock()
			if remaining > 0 {
				timer.Reset(remaining)
			} else {
				elapsed = true
			}
		case event, open := <-events:
			if !open {
				events = nil
				rejected = true
			} else {
				observe(event)
			}
		case err := <-prepared:
			prepared = nil
			prepareDeadline = nil
			if err != nil {
				if r.ctx.Err() == nil {
					e.send(p, replyCtx, e.i18n.T(MsgAutoRetryNotReady))
				}
				return false
			}
			ready = true
			// PrepareRetry guarantees no more events from this producer. Drain
			// its buffered tail before considering either completion or retry.
		drain:
			for events != nil {
				select {
				case event, open := <-events:
					if !open {
						events = nil
						rejected = true
					} else {
						observe(event)
					}
				default:
					break drain
				}
			}
			r.mu.Lock()
			remaining := time.Until(r.next)
			r.mu.Unlock()
			if remaining > 0 {
				timer.Reset(remaining)
				elapsed = false
			}
		case <-prepareDeadline:
			if r.ctx.Err() == nil {
				e.send(p, replyCtx, e.i18n.T(MsgAutoRetryNotReady))
			}
			return false
		case <-r.ctx.Done():
			return false
		case <-stop:
			return false
		case <-selectionCheck.C:
			if !e.retryStillCurrent(r, state, session, sessions, as) {
				return false
			}
		}
		if rejected {
			e.send(p, replyCtx, e.i18n.T(MsgAutoRetryNotReady))
			return false
		}
	}
	if !e.retryStillCurrent(r, state, session, sessions, as) {
		return false
	}
	return true
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Serialize the dispatch decision with new-input/off cancellation. Once claimed,
// this is running work; turning the switch off only suppresses later attempts.
func (e *Engine) dispatchAutoRetry(r *autoRetryRun, state *interactiveState, session *Session, sessions *SessionManager, as AgentSession, turns ...*relayTurn) <-chan error {
	e.autoRetryMu.Lock()
	defer e.autoRetryMu.Unlock()
	if !e.retryStillCurrent(r, state, session, sessions, as) {
		return nil
	}
	r.mu.Lock()
	r.attempts++
	r.mu.Unlock()
	prompt := e.i18n.T(MsgAutoRetryPrompt)
	localHistory := e.addRetryHistoryInput(session, prompt)
	sessions.Save()
	if len(turns) > 0 {
		if err := turns[0].dispatch(); err != nil {
			return nil
		}
	}
	next := make(chan error, 1)
	go func() {
		prepared, err := e.recoveryPrompt(state.agent, session, sessions, prompt, as)
		if err == nil {
			e.captureRetryHistory(state, as, prepared, false, localHistory)
			err = as.Send(prepared, "", nil, nil)
		}
		next <- err
	}()
	return next
}

// Keep the same session lock and sender/heartbeat identity across attempts.
// The caller, not a detached timer, remains responsible for queue draining.
func (e *Engine) processInteractiveEvents(state *interactiveState, session *Session, sessions *SessionManager, sessionKey string, msgID string, turnStart time.Time, stopTyping func(), sendDone <-chan error, replyCtx any, lockGen uint64, turns ...*relayTurn) {
	var turn *relayTurn
	if len(turns) > 0 {
		turn = turns[0]
	}
	state.mu.Lock()
	as := state.agentSession
	setup := state.activeSetup
	agent := state.agent
	sourceKey := state.ccSessionKey
	state.mu.Unlock()
	defer e.confirmRecoveryDelivery(agent, session, sessions, as)
	policy, supported := as.(RateLimitRetrySession)
	var accounting sumTurn
	accounting.begin(e, agent, as, session, turnStart)
	defer accounting.finish()
	var r *autoRetryRun
	_, canClean := agent.(SessionEncryptedContentCleaner)
	if (supported || canClean) && setup == nil {
		r = e.beginAutoRetry(sessionKey, session, sessions, sourceKey)
		if policy != nil {
			policy.SetRetryProgressHandler(r.progressText)
		}
		defer func() {
			if policy != nil {
				policy.SetRetryProgressHandler(nil)
			}
			r.cancel()
			e.autoRetryMu.Lock()
			if e.autoRetryRuns[sessionKey] == r {
				delete(e.autoRetryRuns, sessionKey)
			}
			e.autoRetryMu.Unlock()
		}()
	}
	for {
		var buffered []Event
		if r != nil {
			buffered, r.completed = r.completed, nil
		}
		err := e.processInteractiveAttempt(state, session, sessions, sessionKey, msgID, turnStart, stopTyping, sendDone, replyCtx, r, lockGen, buffered, &accounting, turn)
		state.mu.Lock()
		replyCtx = state.replyCtx
		currentRuntime := state.agentSession
		state.mu.Unlock()
		if currentRuntime != nil && currentRuntime != as {
			if policy != nil {
				policy.SetRetryProgressHandler(nil)
			}
			as = currentRuntime
			policy, supported = as.(RateLimitRetrySession)
			if policy != nil && r != nil {
				policy.SetRetryProgressHandler(r.progressText)
			}
		}
		if canClean && r != nil && err != nil && turn == nil && !session.contextHistoryBlocked() && e.encryptedCleanupAutoEnabled() {
			if recovery, ok := agent.(SessionRecoveryProvider); ok && recovery.CanRecoverSession(err) {
				if r.claimEncryptedRepair() {
					if policy != nil {
						policy.SetRetryProgressHandler(nil)
					}
					restored, cleaned := e.repairEncryptedAttempt(r, state, session, sessions, sessionKey, lockGen, as)
					if restored != nil {
						as = restored
						policy, supported = as.(RateLimitRetrySession)
						if policy != nil {
							policy.SetRetryProgressHandler(r.progressText)
						}
					}
					if cleaned {
						if next := e.dispatchEncryptedContinuation(r, state, session, sessions, sessionKey, lockGen, as); next != nil {
							sendDone, msgID, turnStart, stopTyping = next, "", time.Now(), nil
							accounting.retry(turnStart)
							continue
						}
					}
				} else {
					state.mu.Lock()
					platform := state.platform
					state.mu.Unlock()
					e.send(platform, replyCtx, e.i18n.T(MsgEncryptedCleanupAutoExhausted))
				}
			}
		}
		if r == nil || !supported || !e.waitAutoRetry(r, state, session, sessions, as, policy, err) {
			if err == nil {
				err = fmt.Errorf("%s", e.i18n.T(MsgRelayLiveInterrupted))
			}
			_ = turn.finish("", err, false)
			return
		}
		if len(r.completed) > 0 {
			sendDone = nil
			continue
		}
		next := e.dispatchAutoRetry(r, state, session, sessions, as, turn)
		if next == nil {
			return
		}
		state.mu.Lock()
		replyCtx = state.replyCtx
		state.mu.Unlock()
		sendDone, msgID, turnStart, stopTyping = next, "", time.Now(), nil
		accounting.retry(turnStart)
	}
}
