package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
)

func captureCodexRetryHistory(ctx context.Context, home, id, prompt string, cache *core.RetryHistoryCaptureCache) (core.RetryHistoryCheckpoint, error) {
	root, name, err := openContextCleanupRoot(resolveCodexHomeDir(home), id)
	if err != nil {
		return core.RetryHistoryCheckpoint{}, err
	}
	defer closeContextResource(root)
	file, err := root.Open(name)
	if err != nil {
		return core.RetryHistoryCheckpoint{}, err
	}
	defer closeContextResource(file)
	store := core.RecoveryContextDigest(filepath.Join(root.Name(), name))
	return cache.Capture(ctx, file, id, prompt, store, maxEncryptedCleanupBytes)
}

func (s *appServerSession) CaptureRetryHistory(ctx context.Context, prompt string) (core.RetryHistoryCheckpoint, error) {
	s.stateMu.Lock()
	if s.currentTurn != "" || s.compact != nil {
		s.stateMu.Unlock()
		return core.RetryHistoryCheckpoint{}, core.ErrSessionResumeUnsafe
	}
	if !s.preambleSent {
		prompt = prependCodexPromptPreamble(prompt, s.promptPreamble)
	}
	s.stateMu.Unlock()
	return captureCodexRetryHistory(ctx, s.codexHome, s.CurrentSessionID(), prompt, &s.retryHistoryCapture)
}

func (s *codexSession) CaptureRetryHistory(ctx context.Context, prompt string) (core.RetryHistoryCheckpoint, error) {
	return captureCodexRetryHistory(ctx, core.EnvLast(s.extraEnv, "CODEX_HOME"), s.CurrentSessionID(), prompt, &s.retryHistoryCapture)
}

func (a *Agent) CleanRetryHistory(ctx context.Context, id string, request core.RetryHistoryRequest) (core.RetryHistoryResult, error) {
	if !a.encryptedCleanupMu.TryLock() {
		return core.RetryHistoryResult{}, fmt.Errorf("another native-history repair is in progress")
	}
	defer a.encryptedCleanupMu.Unlock()
	a.mu.RLock()
	home, work := resolveCodexHomeDir(a.codexHome), a.workDir
	a.mu.RUnlock()
	if _, err := originalThreadProvider(home, work, id); err != nil {
		return core.RetryHistoryResult{}, core.ErrSessionResumeUnsafe
	}
	root, name, err := openContextCleanupRoot(home, id)
	if err != nil {
		return core.RetryHistoryResult{}, err
	}
	store := core.RecoveryContextDigest(filepath.Join(root.Name(), name))
	closeContextResource(root)
	for _, cp := range request.Checkpoints() {
		if cp.StoreDigest != store {
			return core.RetryHistoryResult{}, core.ErrSessionResumeUnsafe
		}
	}
	var localEdits []core.RetryHistoryLocalEdit
	build := func(ctx context.Context, data []byte, id string) (contextHistoryCandidate, error) {
		candidate, err := buildCodexRetryCleanup(ctx, data, id, request)
		localEdits = append([]core.RetryHistoryLocalEdit(nil), candidate.retryLocalEdits...)
		return candidate, err
	}
	plan, err := analyzeCodexContextWithBuilder(ctx, home, id, build)
	if err != nil {
		return core.RetryHistoryResult{}, err
	}
	result, err := cleanCodexContextWithBuilder(ctx, home, id, plan.Revision, build, nil)
	if err != nil {
		localEdits = nil
	}
	return core.RetryHistoryResult{Requests: result.RetryRequests, Failures: result.FailureRecords, Bytes: result.TextBytesBefore - result.TextBytesAfter, BackupPath: result.BackupPath, LocalHistoryEdits: localEdits}, err
}

type retryCodexRow struct {
	start, end      int64
	fields, payload map[string]json.RawMessage
}

type retryCodexFacts struct {
	turn                                      string
	users                                     int
	matched, failed, completed, tools, useful bool
	finalText                                 bool
	errors                                    map[string]bool
	ambiguousTurn, foreignThread              bool
	starts, completions                       int
}

func retryErrorText(payload map[string]json.RawMessage) (string, bool) {
	code, message := cleanupJSONString(payload["code"]), cleanupJSONString(payload["message"])
	if nested := payload["error"]; nested != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(nested, &fields) != nil {
			return "", false
		}
		code, message = cleanupJSONString(fields["code"]), cleanupJSONString(fields["message"])
	}
	switch code {
	case "rate_limit_exceeded", "invalid_encrypted_content", "context_length_exceeded", "context_window_exceeded", "server_error", "internal_server_error", "api_error", "overloaded_error", "upstream_error":
		return message, message != ""
	}
	return "", false
}

func retryCodexMessage(raw json.RawMessage, native bool) (role, text string, safe bool) {
	var item map[string]json.RawMessage
	if json.Unmarshal(raw, &item) != nil {
		return "", "", false
	}
	kind := cleanupJSONString(item["type"])
	if native {
		if kind != "message" {
			return "", "", false
		}
		role = cleanupJSONString(item["role"])
	} else {
		switch strings.ToLower(kind) {
		case "usermessage":
			role = "user"
		case "agentmessage":
			role = "assistant"
		default:
			return "", "", false
		}
		if role == "assistant" && item["text"] != nil {
			return role, cleanupJSONString(item["text"]), !hasContextTextIndexes(item["text_elements"]) && !hasContextTextIndexes(item["textElements"])
		}
	}
	var content []map[string]json.RawMessage
	if json.Unmarshal(item["content"], &content) != nil || len(content) != 1 {
		return role, "", false
	}
	part := content[0]
	kind = cleanupJSONString(part["type"])
	if kind != "input_text" && kind != "output_text" && kind != "text" {
		return role, "", false
	}
	return role, cleanupJSONString(part["text"]), !hasContextTextIndexes(item["text_elements"]) && !hasContextTextIndexes(item["textElements"]) && !hasContextTextIndexes(part["text_elements"]) && !hasContextTextIndexes(part["textElements"])
}

func classifyCodexRetry(rows []retryCodexRow, cp core.RetryHistoryCheckpoint, end int64) retryCodexFacts {
	facts := retryCodexFacts{errors: make(map[string]bool)}
	for _, row := range rows {
		if row.start < cp.Offset || row.start >= end {
			continue
		}
		p := row.payload
		if thread := cleanupJSONString(p["thread_id"]); thread != "" && thread != cp.ThreadID {
			facts.foreignThread = true
		}
		if id := cleanupJSONString(p["turn_id"]); id != "" {
			if facts.turn != "" && facts.turn != id {
				facts.useful, facts.ambiguousTurn = true, true
			}
			facts.turn = id
		}
		if cleanupJSONString(row.fields["type"]) == "event_msg" {
			switch cleanupJSONString(p["type"]) {
			case "task_started":
				facts.starts++
			case "error":
				if text, ok := retryErrorText(p); ok {
					facts.failed, facts.errors[text] = true, true
				} else {
					facts.useful = true
				}
			case "task_complete":
				facts.completions++
				facts.completed = true
				if cleanupJSONString(p["last_agent_message"]) != "" {
					facts.finalText, facts.useful = true, true
				}
			case "turn_aborted":
				facts.useful = true
			}
		}
	}
	for _, row := range rows {
		if row.start < cp.Offset || row.start >= end {
			continue
		}
		p := row.payload
		kind := cleanupJSONString(row.fields["type"])
		if kind == "compacted" {
			facts.useful = true
		}
		if kind != "response_item" {
			continue
		}
		role, text, safe := retryCodexMessage(row.fields["payload"], true)
		switch role {
		case "user":
			facts.users++
			facts.matched = facts.matched || safe && core.RecoveryContextDigest(text) == cp.PromptDigest
		case "assistant":
			if !safe || text != "" && !facts.errors[text] {
				facts.useful = true
				if safe && text != "" && cleanupJSONString(p["channel"]) != "commentary" {
					facts.finalText = true
				}
			}
		default:
			switch cleanupJSONString(p["type"]) {
			case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "web_search_call", "local_shell_call":
				facts.tools = true
			case "reasoning":
				if hasContextTextIndexes(p["summary"]) || hasContextTextIndexes(p["content"]) {
					facts.useful = true
				}
			default:
				facts.useful = true
			}
		}
	}
	return facts
}

func editRetryCodexMessage(raw json.RawMessage, native bool, value string) (json.RawMessage, error) {
	var item map[string]json.RawMessage
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	encoded, _ := encodeEncryptedCleanup(value)
	if !native && item["text"] != nil {
		item["text"] = encoded
	} else {
		var content []map[string]json.RawMessage
		if json.Unmarshal(item["content"], &content) != nil || len(content) != 1 {
			return nil, fmt.Errorf("ambiguous retry message content")
		}
		content[0]["text"] = encoded
		item["content"], _ = encodeEncryptedCleanup(content)
	}
	return encodeEncryptedCleanup(item)
}

func padRetryCodexRow(updated []byte, row retryCodexRow) ([]byte, error) {
	encoded, err := encodeEncryptedCleanup(row.fields)
	bodyEnd := row.end
	for bodyEnd > row.start && (updated[bodyEnd-1] == '\r' || updated[bodyEnd-1] == '\n') {
		bodyEnd--
	}
	if err != nil || int64(len(encoded)) > bodyEnd-row.start {
		return nil, fmt.Errorf("retry cleanup cannot preserve native record offsets")
	}
	copy(updated[row.start:bodyEnd], encoded)
	for i := row.start + int64(len(encoded)); i < bodyEnd; i++ {
		updated[i] = ' '
	}
	return updated, nil
}

func buildCodexRetryCleanup(ctx context.Context, original []byte, id string, request core.RetryHistoryRequest) (contextHistoryCandidate, error) {
	result := contextHistoryCandidate{updated: bytes.Clone(original), retryMode: true, retryBudget: request.BackupBudgetBytes, retryEdits: make(map[[2]string]contextProjectionEdit)}
	if !utf8.Valid(original) {
		return result, fmt.Errorf("native retry history is not UTF-8")
	}
	if err := core.ValidateRetryHistoryRequest(original, id, request); err != nil {
		return result, err
	}
	var rows []retryCodexRow
	var offset int64
	for _, line := range bytes.SplitAfter(original, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		row := retryCodexRow{start: offset, end: offset + int64(len(line))}
		if json.Unmarshal(line, &row.fields) != nil || json.Unmarshal(row.fields["payload"], &row.payload) != nil {
			return result, fmt.Errorf("invalid native retry history record")
		}
		rows = append(rows, row)
		offset = row.end
	}
	if len(rows) == 0 || cleanupJSONString(rows[0].fields["type"]) != "session_meta" || cleanupJSONString(rows[0].payload["id"]) != id || hasContextTextIndexes(rows[0].payload["history_base"]) {
		return result, core.ErrSessionResumeUnsafe
	}
	result.records = len(rows)
	success := classifyCodexRetry(rows, request.Succeeded, request.SuccessEnd(int64(len(original))))
	// Extra inputs in this exact completed turn are preserved, never candidates
	// for removal. Distinct turns must not corroborate an earlier retry.
	if success.turn == "" || success.users < 1 || !success.matched || !success.completed || success.failed ||
		success.ambiguousTurn || success.foreignThread || success.completions != 1 || success.starts > 1 ||
		(success.users > 1 && success.starts != 1) || (!success.finalText && !success.tools) {
		return result, fmt.Errorf("%w: native retry success is not corroborated by this exact rollout", core.ErrRetryHistorySuccessUnconfirmed)
	}
	keepFailureSummary := true
	for index, cp := range request.Failed {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		end := request.Succeeded.Offset
		if index+1 < len(request.Failed) {
			end = request.Failed[index+1].Offset
		}
		facts := classifyCodexRetry(rows, cp, end)
		bridgeFailure := cp.HasBridgeFailureProof(request.Succeeded)
		if facts.turn == "" || facts.users != 1 || !facts.matched || (!facts.failed && !bridgeFailure) || (facts.completed && !bridgeFailure) || facts.tools || facts.useful {
			continue
		}
		changedNative, mirrored := make(map[string]int), make(map[string]int)
		for _, row := range rows {
			if row.start < cp.Offset || row.start >= end {
				continue
			}
			p, kind := row.payload, cleanupJSONString(row.fields["type"])
			if thread := cleanupJSONString(p["thread_id"]); thread != "" && thread != id {
				return result, core.ErrSessionResumeUnsafe
			}
			changed := false
			var item json.RawMessage
			native := kind == "response_item"
			if native {
				item = row.fields["payload"]
			} else if kind == "event_msg" && cleanupJSONString(p["type"]) == "item_completed" {
				item = p["item"]
			}
			if item != nil {
				role, text, safe := retryCodexMessage(item, native)
				value := text
				if safe && role == "user" && !cp.KeepRequest && core.RecoveryContextDigest(text) == cp.PromptDigest {
					if !core.HasRecoveredHistoryEnvelope(text) {
						value = core.RetryHistoryReplacement(text)
					}
				} else if safe && role == "assistant" && text != "" && facts.errors[text] {
					value = ""
				}
				if value != text {
					edited, err := editRetryCodexMessage(item, native, value)
					if err != nil {
						return result, err
					}
					var identity map[string]json.RawMessage
					_ = json.Unmarshal(item, &identity)
					itemID := cleanupJSONString(identity["id"])
					if native {
						row.fields["payload"] = edited
						if role == "user" {
							result.plan.RetryRequests++
						} else {
							result.plan.FailureRecords++
						}
						changedNative[role+":"+core.RecoveryContextDigest(text)]++
						if localEdit, ok := cp.LocalHistoryEdit(role, text, value); ok {
							result.retryLocalEdits = append(result.retryLocalEdits, localEdit)
						}
					} else {
						if itemID == "" || cleanupJSONString(p["turn_id"]) != facts.turn {
							return result, fmt.Errorf("native retry mirror has no exact identity")
						}
						result.retryEdits[[2]string{facts.turn, itemID}] = contextProjectionEdit{facts.turn, itemID, string(item), string(edited)}
						mirrored[role+":"+core.RecoveryContextDigest(text)]++
						p["item"] = edited
						row.fields["payload"], _ = encodeEncryptedCleanup(p)
					}
					if native {
						result.plan.TextBytesBefore += len(text)
						result.plan.TextBytesAfter += len(value)
					}
					changed = true
				}
			} else if kind == "event_msg" && cleanupJSONString(p["type"]) == "error" {
				text, recognized := retryErrorText(p)
				if recognized {
					value := ""
					if keepFailureSummary {
						value = text
						if len([]rune(value)) > 240 {
							value = string([]rune(value)[:240])
						}
						keepFailureSummary = false
					}
					if value != text {
						fields := p
						if p["error"] != nil {
							fields = nil
							_ = json.Unmarshal(p["error"], &fields)
						}
						fields["message"], _ = encodeEncryptedCleanup(value)
						if p["error"] != nil {
							p["error"], _ = encodeEncryptedCleanup(fields)
						}
						row.fields["payload"], _ = encodeEncryptedCleanup(p)
						result.plan.FailureRecords++
						changed = true
					}
				}
			}
			if changed {
				var err error
				result.updated, err = padRetryCodexRow(result.updated, row)
				if err != nil {
					return result, err
				}
			}
		}
		for item, count := range changedNative {
			if mirrored[item] != count {
				result.retryUnmirrored = true
			}
		}
	}
	return result, nil
}

var _ core.RetryHistoryCheckpointProvider = (*appServerSession)(nil)
var _ core.RetryHistoryCheckpointProvider = (*codexSession)(nil)
var _ core.SessionRetryHistoryCleaner = (*Agent)(nil)
