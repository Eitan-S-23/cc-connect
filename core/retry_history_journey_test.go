package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

type retryJourneyAgent struct {
	*retryMaintenanceAgent
	offset atomic.Int64
}

type retryJourneySession struct {
	*encryptedTestSession
	offset *atomic.Int64
}

func (a *retryJourneyAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	s, err := a.encryptedTestAgent.StartSession(ctx, id)
	if err != nil {
		return nil, err
	}
	return &retryJourneySession{s.(*encryptedTestSession), &a.offset}, nil
}

func (s *retryJourneySession) CaptureRetryHistory(_ context.Context, prompt string) (RetryHistoryCheckpoint, error) {
	return RetryHistoryCheckpoint{ThreadID: s.CurrentSessionID(), Offset: s.offset.Add(100), PrefixDigest: RecoveryContextDigest("prefix"), PromptDigest: RecoveryContextDigest(prompt), StoreDigest: RecoveryContextDigest("store")}, nil
}

func runRetryLiveEvidenceJourney(t *testing.T) {
	t.Helper()
	e, p, decoy, base, source := newEncryptedTestFixture(t, []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}})
	cleaned := make(chan RetryHistoryRequest, 1)
	a := &retryJourneyAgent{retryMaintenanceAgent: &retryMaintenanceAgent{encryptedTestAgent: base, clean: func(_ context.Context, id string, r RetryHistoryRequest) (RetryHistoryResult, error) {
		if id != source.GetAgentSessionID() || len(r.Failed) != 2 || !r.Failed[0].KeepRequest || r.Failed[1].KeepRequest || !r.Failed[1].HasBridgeFailureProof(r.Succeeded) {
			t.Error("cleanup lost exact live request provenance")
		}
		cleaned <- r
		return RetryHistoryResult{Requests: 1, Bytes: 10, BackupPath: "native-fixture-backup"}, nil
	}}}
	e.agent = a
	route := struct{ chat, reply string }{"original-chat", "original-reply"}
	encryptedSend(e, p, "/queue settings", route)
	encryptedSend(e, p, "/queue cleanup on", route)
	item := testQueueItem(1)
	item.Session = "test:user"
	item.Conversation = source.ID
	item.Actor = "user"
	item.Total = 4
	item.Continue = true
	item.Claim = "run"
	item.Prompt = "original repeated task"
	item.Platform = p.Name()
	e.queue.items = []queueItem{item}
	send := func() *sessionQueueReceipt {
		t.Helper()
		e.queue.mu.Lock()
		v := e.queue.items[0]
		e.queue.mu.Unlock()
		msg := v.message(route)
		e.ReceiveMessage(p, msg)
		waitAttentionSessionIdle(t, e, "test:user")
		if err := e.queue.finish(v.ID, msg.queueReceipt.result.Load(), msg.queueReceipt); err != nil {
			t.Fatal(err)
		}
		return msg.queueReceipt
	}
	first := send()
	if first.result.Load() != queueFailed {
		t.Fatal("first 429 was not recorded as a terminal queue failure")
	}
	_, live, _ := base.snapshot()
	live[0].mu.Lock()
	live[0].pendingEvents = []Event{{Type: EventError, Error: errors.New("HTTP 429 Too Many Requests")}}
	live[0].mu.Unlock()
	claim := func() {
		t.Helper()
		e.queue.mu.Lock()
		v := e.queue.items[0]
		e.queue.mu.Unlock()
		ok, err := e.queue.claim(v, "run")
		if err != nil || !ok {
			t.Fatal("next automatic queue claim", err)
		}
	}
	claim()
	second := send()
	if second.result.Load() != queueFailed {
		t.Fatal("second automatic 429 was not recorded")
	}
	claim()
	third := send()
	if third.result.Load() != queueSucceeded {
		t.Fatal("native success was not recorded")
	}
	select {
	case <-cleaned:
	default:
		t.Fatal("successful automatic retry did not reach native cleanup")
	}
	text := strings.Join(p.getSent(), "\n")
	if !strings.Contains(text, "native-fixture-backup") || !strings.Contains(text, "continued original task") || source.GetAgentSessionID() != "broken-thread" {
		t.Fatal("user did not see same-thread success and cleanup receipt", text)
	}
	for _, prompt := range base.prompts() {
		if prompt != item.Prompt {
			t.Fatal("internal trace metadata or a maintenance work prompt reached the agent", prompt)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, delivery := range p.deliveries {
		if delivery.ctx != route {
			t.Fatal("retry output left the original chat")
		}
	}
	if len(decoy.getSent()) != 0 {
		t.Fatal("cleanup replied on another platform")
	}
}
