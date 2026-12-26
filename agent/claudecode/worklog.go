package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/agent/internal/worklog"
	"github.com/chenhg5/cc-connect/core"
)

// Claude 原生会话记录可能包含较大的工具结果或附件内容，工作记录导出
// 使用独立且更大的行缓冲；缺失或超限仍由交接核心层回退到本地聊天记录。
const maxClaudeWorkLogLineBytes = 16 * 1024 * 1024

// GetSessionWorkLog 读取 Claude Code 原生会话记录，直接作为交接工作记录快照。
// 导出可见文本、工具调用、工具结果和压缩摘要，跳过思考块、图片/附件、
// synthetic 消息与隐藏的 meta 文本；读取失败由交接核心层回退到本地聊天。
func (a *Agent) GetSessionWorkLog(ctx context.Context, sessionID string) (core.SessionWorkLog, error) {
	path, err := a.sessionFile(sessionID)
	if err != nil {
		return core.SessionWorkLog{}, err
	}
	return readClaudeWorkLog(ctx, path)
}

func readClaudeWorkLog(ctx context.Context, path string) (core.SessionWorkLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return core.SessionWorkLog{}, fmt.Errorf("claudecode: open session file: %w", err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxClaudeWorkLogLineBytes)
	buf := &worklog.Buffer{}
	toolNames := make(map[string]string)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return core.SessionWorkLog{}, err
		}
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var raw struct {
			Type              string `json:"type"`
			Subtype           string `json:"subtype"`
			IsCompactSummary  bool   `json:"isCompactSummary"`
			IsMeta            bool   `json:"isMeta"`
			IsApiErrorMessage bool   `json:"isApiErrorMessage"`
			Message           struct {
				Role    string          `json:"role"`
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &raw) != nil {
			continue
		}
		if raw.Subtype == "compact_boundary" {
			buf.MarkTruncated()
			continue
		}
		if raw.Type != "user" && raw.Type != "assistant" {
			continue
		}
		// synthetic 错误消息不是真实对话内容，不进入交接快照。
		if raw.IsApiErrorMessage || raw.Message.Model == "<synthetic>" {
			continue
		}
		if raw.IsCompactSummary {
			if text := extractTextContent(raw.Message.Content); strings.TrimSpace(text) != "" {
				buf.Add("context", text)
				buf.MarkTruncated()
			}
			continue
		}
		if raw.IsMeta {
			// 隐藏的 meta 记录只保留工具结果，不导出系统注入文本。
			addClaudeToolResults(buf, raw.Message.Content, toolNames)
			continue
		}
		if raw.Type == "user" {
			addClaudeUserContent(buf, raw.Message.Content, toolNames)
		} else {
			addClaudeAssistantContent(buf, raw.Message.Content, toolNames)
		}
	}
	if err := scanner.Err(); err != nil {
		return core.SessionWorkLog{}, fmt.Errorf("claudecode: read work log: %w", err)
	}
	return core.SessionWorkLog{Entries: buf.Entries(), Truncated: buf.Truncated()}, nil
}

type claudeWorkBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func decodeClaudeWorkBlocks(raw json.RawMessage) []claudeWorkBlock {
	if len(raw) == 0 {
		return nil
	}
	var blocks []claudeWorkBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	return blocks
}

func addClaudeUserContent(buf *worklog.Buffer, raw json.RawMessage, toolNames map[string]string) {
	if len(raw) == 0 {
		return
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		buf.Add("user", text)
		return
	}
	var texts []string
	for _, b := range decodeClaudeWorkBlocks(raw) {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		case "tool_result":
			if len(texts) > 0 {
				buf.Add("user", strings.Join(texts, "\n"))
				texts = nil
			}
			result := claudeToolResultText(b.Content)
			if b.IsError {
				result = strings.TrimSpace(result + "\n[tool error]")
			}
			if name := toolNames[b.ToolUseID]; name != "" {
				result = strings.TrimSpace(name + "\n" + result)
			}
			buf.Add("tool result", result)
		}
	}
	if len(texts) > 0 {
		buf.Add("user", strings.Join(texts, "\n"))
	}
}

func addClaudeToolResults(buf *worklog.Buffer, raw json.RawMessage, toolNames map[string]string) {
	for _, b := range decodeClaudeWorkBlocks(raw) {
		if b.Type != "tool_result" {
			continue
		}
		result := claudeToolResultText(b.Content)
		if b.IsError {
			result = strings.TrimSpace(result + "\n[tool error]")
		}
		if name := toolNames[b.ToolUseID]; name != "" {
			result = strings.TrimSpace(name + "\n" + result)
		}
		buf.Add("tool result", result)
	}
}

func addClaudeAssistantContent(buf *worklog.Buffer, raw json.RawMessage, toolNames map[string]string) {
	if len(raw) == 0 {
		return
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		buf.Add("assistant", text)
		return
	}
	var texts []string
	for _, b := range decodeClaudeWorkBlocks(raw) {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		case "tool_use":
			if len(texts) > 0 {
				buf.Add("assistant", strings.Join(texts, "\n"))
				texts = nil
			}
			var input any
			if len(b.Input) > 0 {
				_ = json.Unmarshal(b.Input, &input)
			}
			call := b.Name
			if summary := strings.TrimSpace(summarizeInput(b.Name, input)); summary != "" {
				call += "\n" + summary
			}
			buf.Add("tool call", call)
			if b.ID != "" && b.Name != "" {
				toolNames[b.ID] = b.Name
			}
		}
	}
	if len(texts) > 0 {
		buf.Add("assistant", strings.Join(texts, "\n"))
	}
}

func claudeToolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
