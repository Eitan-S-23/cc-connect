package codex

import (
	"encoding/json"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func (s *appServerSession) handleAsyncUserInput(item map[string]any) bool {
	if item["delivery"] != "async" {
		return false
	}
	var input []struct {
		Title   string   `json:"title"`
		Options []string `json:"options"`
	}
	raw, err := json.Marshal(item["questions"])
	if err == nil {
		err = json.Unmarshal(raw, &input)
	}
	var questions []core.UserQuestion
	if err == nil {
		for _, in := range input {
			if strings.TrimSpace(in.Title) == "" {
				continue
			}
			q := core.UserQuestion{Question: in.Title}
			for _, option := range in.Options {
				q.Options = append(q.Options, core.UserQuestionOption{Label: option})
			}
			questions = append(questions, q)
		}
	}
	id, _ := item["id"].(string)
	if id != "" && len(questions) > 0 {
		s.emit(core.Event{Type: core.EventUserInputRequest, RequestID: id, Questions: questions})
	} else if text, _ := item["text"].(string); strings.TrimSpace(text) != "" {
		s.emit(core.Event{Type: core.EventText, Content: text})
	}
	return true
}

func (s *appServerSession) SteerUserInput(prompt string) (bool, error) {
	s.stateMu.Lock()
	turnID := s.currentTurn
	s.stateMu.Unlock()
	if turnID == "" {
		return false, nil
	}
	input := []map[string]any{{"type": "text", "text": prompt, "text_elements": []any{}}}
	if err := s.steerTurn(s.CurrentSessionID(), turnID, input); err != nil {
		return false, err
	}
	return true, nil
}

// SteerUserInputWithAttachments 把带图片/文件的补充送入当前回合：文件落盘后
// 以路径引用拼入文本，图片通过 localImage 原生输入传给 turn/steer。
func (s *appServerSession) SteerUserInputWithAttachments(prompt, messageID string, images []core.ImageAttachment, files []core.FileAttachment) (bool, error) {
	if len(images) == 0 && len(files) == 0 {
		return s.SteerUserInput(prompt)
	}
	s.stateMu.Lock()
	turnID := s.currentTurn
	s.stateMu.Unlock()
	if turnID == "" {
		return false, nil
	}
	if len(files) > 0 {
		filePaths := core.SaveFilesToDisk(s.workDir, messageID, files)
		prompt = core.AppendFileRefs(prompt, filePaths)
	}
	prompt, imagePaths, err := s.stageImages(prompt, images)
	if err != nil {
		return false, err
	}
	input := make([]map[string]any, 0, 1+len(imagePaths))
	input = append(input, map[string]any{"type": "text", "text": prompt, "text_elements": []any{}})
	for _, path := range imagePaths {
		input = append(input, map[string]any{"type": "localImage", "path": path})
	}
	if err := s.steerTurn(s.CurrentSessionID(), turnID, input); err != nil {
		return false, err
	}
	return true, nil
}

var _ core.UserInputSteerer = (*appServerSession)(nil)
var _ core.AttachmentUserInputSteerer = (*appServerSession)(nil)
