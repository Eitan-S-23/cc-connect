package antigravity

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/core"
)

func TestAgyNativeQuestionGetsRealBridgeAnswerInsteadOfEmptyA1(t *testing.T) {
	for _, answer := range []string{"COPPER", ""} {
		t.Run("answer-"+answer, func(t *testing.T) {
			events := make(chan core.Event, 4)
			bridge, err := newAgyPermissionBridge(t.Context(), events, t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(bridge.Close)
			data := `{"conversationId":"native-question","stepIdx":1,"toolCall":{"name":"ask_question","args":{"questions":[{"question":"Which word?","options":["AMBER","COPPER"]}]}}}`
			var output bytes.Buffer
			done := make(chan error, 1)
			go func() { done <- antigravityhook.Relay(strings.NewReader(data), &output, bridge.address, bridge.token) }()
			var event core.Event
			select {
			case event = <-events:
			case <-time.After(3 * time.Second):
				t.Fatal("native question did not reach core")
			}
			if event.ToolName != "AskUserQuestion" || len(event.Questions) != 1 || event.Questions[0].Question != "Which word?" || len(event.Questions[0].Options) != 2 {
				t.Fatal("question structure was lost", event)
			}
			result := core.PermissionResult{Behavior: "allow", UpdatedInput: map[string]any{"answers": map[string]any{"Which word?": answer}}}
			if err := bridge.RespondPermission(event.RequestID, result); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("answer did not return through native hook")
			}
			var response antigravityhook.BridgeResponse
			if err := json.Unmarshal(output.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Decision != "deny" {
				t.Fatal("native empty-answer UI was allowed to execute")
			}
			if answer == "" && strings.Contains(response.Reason, "Answers:") || answer != "" && !strings.Contains(response.Reason, answer) {
				t.Fatal("fabricated or missing bridge answer", response)
			}
		})
	}
}

func TestAgyManagedYoloQuestionsDoNotChangeToolPermissionMode(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "CC_PROJECT=fixture", "CC_SESSION_KEY=fixture-chat"}
	as, err := newAntigravitySession(t.Context(), "unused", nil, t.TempDir(), "", "yolo", "", env, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = as.Close() })
	if as.mode != "yolo" || as.permissionBridge == nil || !as.permissionBridge.questionsOnly {
		t.Fatal("managed question bridge changed native policy or was omitted")
	}
	data, err := os.ReadFile(filepath.Join(as.permissionBridge.AgyConfigDir(), "config", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"matcher": "ask_question"`) || strings.Contains(string(data), `"matcher": "*"`) {
		t.Fatal("question-only bridge captured unrelated tools")
	}
}

func TestAgyUnknownQuestionShapeCannotBecomeConsent(t *testing.T) {
	for _, raw := range []string{`{}`, `{"questions":[]}`, `{"questions":[{}]}`, `{"questions":["same","same"]}`} {
		var input map[string]any
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		if _, err := agyNativeQuestions(input); err == nil {
			t.Fatal("unsupported question accepted", raw)
		}
	}
}
