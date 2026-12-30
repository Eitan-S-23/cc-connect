package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func (s *appServerSession) IsFreshRecoverySession(id string) bool {
	return id != "" && id == s.CurrentSessionID() && s.alive.Load() && s.freshRecovery.Load() && !s.recoveryInputStarted.Load()
}

// The live native thread is authoritative even before its rollout is flushed.
// Missing/unsupported RPC history falls back to the exact scoped transcript,
// never to an assumed negative receipt.
func (s *appServerSession) SessionHasRecoveryContext(ctx context.Context, id, snapshot string) (bool, error) {
	if id == "" || id != s.CurrentSessionID() || !s.alive.Load() {
		return false, core.ErrSessionResumeUnsafe
	}
	var response struct {
		Thread struct {
			ID     string            `json:"id"`
			Turns  []json.RawMessage `json:"turns"`
			Status json.RawMessage   `json:"status"`
		} `json:"thread"`
	}
	err := s.requestContext(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true}, &response, 10*time.Second)
	if err == nil && response.Thread.ID == id && response.Thread.Turns != nil {
		terminalTurns := len(response.Thread.Turns) > 0
		for _, raw := range response.Thread.Turns {
			var turn struct {
				Items  []json.RawMessage `json:"items"`
				Status string            `json:"status"`
			}
			if json.Unmarshal(raw, &turn) != nil {
				return false, fmt.Errorf("cannot classify native recovery turn")
			}
			if turn.Status != "completed" && turn.Status != "failed" && turn.Status != "interrupted" {
				terminalTurns = false
			}
			for _, item := range turn.Items {
				var message struct {
					Type    string          `json:"type"`
					Content json.RawMessage `json:"content"`
				}
				if json.Unmarshal(item, &message) != nil {
					return false, fmt.Errorf("cannot classify native recovery item")
				}
				if message.Type != "userMessage" {
					continue
				}
				var content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(message.Content, &content) != nil {
					return false, fmt.Errorf("cannot classify native recovery user content")
				}
				for _, part := range content {
					if part.Type == "text" && codexRecoveredHistoryContains(part.Text, snapshot) {
						return true, nil
					}
				}
			}
		}
		s.stateMu.Lock()
		settled := s.currentTurn == "" && len(s.pendingMsgs) == 0
		s.stateMu.Unlock()
		s.pendingMu.Lock()
		settled = settled && len(s.pending) == 0
		s.pendingMu.Unlock()
		var status struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(response.Thread.Status, &status)
		if settled && (status.Type == "idle" || terminalTurns) {
			return false, nil
		}
		return false, fmt.Errorf("native recovery input is not settled")
	}
	if err == nil && response.Thread.ID != id {
		return false, core.ErrSessionResumeUnsafe
	}
	agent := &Agent{codexHome: s.codexHome}
	return agent.SessionHasRecoveryContext(ctx, id, snapshot)
}

var _ core.FreshRecoverySession = (*appServerSession)(nil)
var _ core.RecoveryContextReceiptProvider = (*appServerSession)(nil)
