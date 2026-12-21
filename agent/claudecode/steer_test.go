package claudecode

import (
	"bytes"
	"encoding/json"
	"testing"
)

type steerWriteBuffer struct{ bytes.Buffer }

func (*steerWriteBuffer) Close() error { return nil }

func TestRelayClaudeSupplementDoesNotResetNativeTurn(t *testing.T) {
	output := &steerWriteBuffer{}
	cs := &claudeSession{stdin: output}
	cs.alive.Store(true)
	if sent, err := cs.SteerUserInput("idle"); sent || err != nil || output.Len() != 0 {
		t.Fatal("idle supplement started a new native turn")
	}
	cs.StartRetryTurn()
	if sent, err := cs.SteerUserInput("review-child"); !sent || err != nil {
		t.Fatal(sent, err)
	}
	var input struct {
		Type    string `json:"type"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &input); err != nil || input.Type != "user" || input.Message.Content != "review-child" {
		t.Fatal("invalid native supplement", err)
	}
	if !cs.RetryTurnActive() {
		t.Fatal("supplement reset the active native turn")
	}
	cs.FinishRetryTurn()
	before := output.Len()
	if sent, _ := cs.SteerUserInput("late"); sent || output.Len() != before {
		t.Fatal("late supplement escaped the active turn")
	}
}
