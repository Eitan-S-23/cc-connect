package claudecode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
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

func TestClaudeSteerWithAttachmentsUsesMultimodalContent(t *testing.T) {
	output := &steerWriteBuffer{}
	cs := &claudeSession{stdin: output, workDir: t.TempDir()}
	cs.alive.Store(true)
	img := core.ImageAttachment{MimeType: "image/png", Data: []byte("png-bytes"), FileName: "chart.png"}
	file := core.FileAttachment{FileName: "notes.txt", Data: []byte("hello"), MimeType: "text/plain"}
	if sent, err := cs.SteerUserInputWithAttachments("look", "msg-1", []core.ImageAttachment{img}, []core.FileAttachment{file}); sent || err != nil || output.Len() != 0 {
		t.Fatal("idle supplement started a new native turn")
	}
	cs.StartRetryTurn()
	if sent, err := cs.SteerUserInputWithAttachments("look", "msg-1", []core.ImageAttachment{img}, []core.FileAttachment{file}); !sent || err != nil {
		t.Fatal(sent, err)
	}
	var input struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &input); err != nil || input.Type != "user" || len(input.Message.Content) != 2 {
		t.Fatalf("invalid multimodal supplement: %v %s", err, output.String())
	}
	imagePart, textPart := input.Message.Content[0], input.Message.Content[1]
	if imagePart.Type != "image" || imagePart.Source.Type != "base64" || imagePart.Source.MediaType != "image/png" || imagePart.Source.Data != base64.StdEncoding.EncodeToString(img.Data) {
		t.Fatalf("image part = %#v", imagePart)
	}
	if textPart.Type != "text" || !strings.Contains(textPart.Text, "look") || !strings.Contains(textPart.Text, "notes.txt") {
		t.Fatalf("text part = %#v", textPart)
	}
	if !cs.RetryTurnActive() {
		t.Fatal("supplement reset the active native turn")
	}
	cs.FinishRetryTurn()
}
