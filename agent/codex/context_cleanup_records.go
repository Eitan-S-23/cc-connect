package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
)

type contextHistoryCandidate struct {
	updated         []byte
	plan            core.ContextCleanupPlan
	records         int
	mirrorKeepers   map[string]string
	failures        map[string]*contextFailureFacts
	retryMode       bool
	retryBudget     int64
	retryEdits      map[[2]string]contextProjectionEdit
	retryUnmirrored bool
	retryLocalEdits []core.RetryHistoryLocalEdit
}

type contextFailureFacts struct {
	texts                    map[string]bool
	failed, completed, tools bool
}

func nativeContextFailureCode(code string) bool {
	switch code {
	case "context_length_exceeded", "context_window_exceeded", "invalid_encrypted_content", "rate_limit_exceeded":
		return true
	}
	return false
}

func nativeContextError(payload map[string]json.RawMessage) (string, string, bool) {
	code, message := cleanupJSONString(payload["code"]), cleanupJSONString(payload["message"])
	if nested := payload["error"]; len(nested) > 0 {
		var failure map[string]json.RawMessage
		if json.Unmarshal(nested, &failure) == nil {
			code, message = cleanupJSONString(failure["code"]), cleanupJSONString(failure["message"])
		}
	}
	return code, message, nativeContextFailureCode(code) && message != ""
}

// Only a failed, tool-free native turn can corroborate a standalone assistant
// failure. Quoted errors, user requirements and real tool results stay intact.
func contextFailureTurns(rows []map[string]json.RawMessage) map[string]*contextFailureFacts {
	turns := make(map[string]*contextFailureFacts)
	for _, row := range rows {
		var payload map[string]json.RawMessage
		if json.Unmarshal(row["payload"], &payload) != nil {
			continue
		}
		id := cleanupJSONString(payload["turn_id"])
		if id == "" {
			continue
		}
		facts := turns[id]
		if facts == nil {
			facts = &contextFailureFacts{texts: make(map[string]bool)}
			turns[id] = facts
		}
		kind := cleanupJSONString(payload["type"])
		if cleanupJSONString(row["type"]) == "event_msg" {
			switch kind {
			case "error":
				_, text, safe := nativeContextError(payload)
				if safe {
					facts.failed, facts.texts[text] = true, true
				}
			case "task_complete":
				facts.completed = true
			}
		} else if cleanupJSONString(row["type"]) == "response_item" {
			switch kind {
			case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
				facts.tools = true
			}
		}
	}
	return turns
}

func hasContextTextIndexes(value json.RawMessage) bool {
	trimmed := bytes.TrimSpace(value)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("[]")) && !bytes.Equal(trimmed, []byte("null"))
}

func cleanContextMessage(raw json.RawMessage, native bool, seen map[string]string, facts *contextFailureFacts) (json.RawMessage, int, int, int, int, int, error) {
	var item map[string]json.RawMessage
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	kind, role := cleanupJSONString(item["type"]), cleanupJSONString(item["role"])
	user, assistant := kind == "message" && role == "user", kind == "message" && role == "assistant"
	if !native {
		user, assistant = strings.EqualFold(kind, "UserMessage"), strings.EqualFold(kind, "AgentMessage")
	}
	if !user && !assistant {
		return raw, 0, 0, 0, 0, 0, nil
	}
	if assistant && !native && item["text"] != nil {
		text := cleanupJSONString(item["text"])
		if facts == nil || !facts.failed || facts.tools || facts.completed || !facts.texts[text] {
			return raw, 0, 0, len(text), len(text), 0, nil
		}
		item["text"] = json.RawMessage(`""`)
		updated, err := encodeEncryptedCleanup(item)
		return updated, 0, 1, len(text), 0, 0, err
	}
	var content []map[string]json.RawMessage
	if err := json.Unmarshal(item["content"], &content); err != nil {
		return nil, 0, 0, 0, 0, 0, fmt.Errorf("unsupported native message content")
	}
	messages, before, after, snapshots, failures := 0, 0, 0, 0, 0
	if user && native {
		messages = 1
	}
	id := cleanupJSONString(item["id"])
	if id == "" {
		// Older exec records lack IDs. A unique ordinal is supplied by the caller.
		id = fmt.Sprintf("record-%d", len(seen))
	}
	for _, part := range content {
		kind := cleanupJSONString(part["type"])
		if kind != "input_text" && kind != "output_text" && kind != "text" {
			continue
		}
		text := cleanupJSONString(part["text"])
		before += len(text)
		updated := text
		if user {
			head, request, ok := core.RecoveredHistorySpan(text)
			if ok {
				digest := core.RecoveryContextDigest(head)
				if keeper, found := seen[digest]; found && keeper != id {
					updated = request
					snapshots++
				} else if !found {
					seen[digest] = id
				}
			}
		} else if facts != nil && facts.failed && !facts.tools && !facts.completed && len(content) == 1 && facts.texts[text] {
			updated = ""
			failures++
		}
		after += len(updated)
		if updated != text {
			if hasContextTextIndexes(part["text_elements"]) || hasContextTextIndexes(part["textElements"]) {
				return nil, 0, 0, 0, 0, 0, fmt.Errorf("indexed text cannot be safely cleaned")
			}
			encoded, err := encodeEncryptedCleanup(updated)
			if err != nil {
				return nil, 0, 0, 0, 0, 0, err
			}
			part["text"] = encoded
		}
	}
	if snapshots+failures == 0 {
		return raw, 0, 0, before, after, messages, nil
	}
	if hasContextTextIndexes(item["text_elements"]) || hasContextTextIndexes(item["textElements"]) {
		return nil, 0, 0, 0, 0, 0, fmt.Errorf("indexed native message cannot be safely cleaned")
	}
	var err error
	item["content"], err = encodeEncryptedCleanup(content)
	if err != nil {
		return nil, 0, 0, 0, 0, 0, err
	}
	updated, err := encodeEncryptedCleanup(item)
	return updated, snapshots, failures, before, after, messages, err
}

func cleanContextFailureRecord(payload map[string]json.RawMessage) (bool, int, error) {
	_, message, safe := nativeContextError(payload)
	if !safe {
		return false, 0, nil
	}
	if payload["error"] != nil {
		var failure map[string]json.RawMessage
		if err := json.Unmarshal(payload["error"], &failure); err != nil {
			return false, 0, err
		}
		failure["message"] = json.RawMessage(`""`)
		var err error
		payload["error"], err = encodeEncryptedCleanup(failure)
		return true, len(message), err
	}
	payload["message"] = json.RawMessage(`""`)
	return true, len(message), nil
}

func buildContextCleanup(ctx context.Context, original []byte, id string) (contextHistoryCandidate, error) {
	result := contextHistoryCandidate{updated: bytes.Clone(original), mirrorKeepers: make(map[string]string)}
	if len(original) == 0 || !utf8.Valid(original) {
		return result, fmt.Errorf("history is not valid UTF-8")
	}
	lines := bytes.SplitAfter(original, []byte{'\n'})
	var rows []map[string]json.RawMessage
	for i, line := range lines {
		if len(line) == 0 && i == len(lines)-1 {
			break
		}
		var row map[string]json.RawMessage
		if json.Unmarshal(line, &row) != nil || row == nil {
			return result, fmt.Errorf("invalid native history record %d", i+1)
		}
		rows = append(rows, row)
	}
	var meta map[string]json.RawMessage
	if len(rows) == 0 || cleanupJSONString(rows[0]["type"]) != "session_meta" || json.Unmarshal(rows[0]["payload"], &meta) != nil || cleanupJSONString(meta["id"]) != id {
		return result, core.ErrSessionResumeUnsafe
	}
	if base := bytes.TrimSpace(meta["history_base"]); len(base) > 0 && !bytes.Equal(base, []byte("null")) {
		return result, fmt.Errorf("referenced parent history cannot be cleaned in place; use native /compress or /recover")
	}
	facts, seen := contextFailureTurns(rows), make(map[string]string)
	result.failures = facts
	offset := 0
	for index, row := range rows {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		line := lines[index]
		body := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		var payload map[string]json.RawMessage
		if json.Unmarshal(row["payload"], &payload) != nil {
			return result, fmt.Errorf("invalid native payload at record %d", index+1)
		}
		changed := false
		switch cleanupJSONString(row["type"]) {
		case "response_item":
			// Distinct ordinal IDs make ID-less legacy exec inputs deduplicable.
			input := row["payload"]
			originalID := payload["id"]
			syntheticID := cleanupJSONString(payload["id"]) == ""
			if syntheticID {
				payload["id"] = json.RawMessage(fmt.Sprintf(`"cc-context-ordinal-%d"`, index))
				input, _ = encodeEncryptedCleanup(payload)
			}
			updated, snapshots, failures, before, after, messages, err := cleanContextMessage(input, true, seen, facts[cleanupJSONString(payload["turn_id"])])
			if err != nil {
				return result, err
			}
			result.plan.DuplicateSnapshots += snapshots
			result.plan.FailureRecords += failures
			result.plan.Messages += messages
			result.plan.TextBytesBefore += before
			result.plan.TextBytesAfter += after
			if snapshots+failures > 0 {
				if syntheticID {
					var edited map[string]json.RawMessage
					_ = json.Unmarshal(updated, &edited)
					if originalID != nil {
						edited["id"] = originalID
					} else {
						delete(edited, "id")
					}
					updated, _ = encodeEncryptedCleanup(edited)
				}
				row["payload"], changed = updated, true
			}
		case "event_msg":
			if cleanupJSONString(payload["type"]) == "item_completed" {
				if thread := cleanupJSONString(payload["thread_id"]); thread != "" && thread != id {
					return result, fmt.Errorf("foreign thread in native mirrored history")
				}
				updated, snapshots, failures, _, _, _, err := cleanContextMessage(payload["item"], false, result.mirrorKeepers, facts[cleanupJSONString(payload["turn_id"])])
				if err != nil {
					return result, err
				}
				if snapshots+failures > 0 {
					result.plan.DuplicateSnapshots += snapshots
					result.plan.FailureRecords += failures
					payload["item"], changed = updated, true
				}
			} else if cleanupJSONString(payload["type"]) == "error" {
				var saved int
				var err error
				changed, saved, err = cleanContextFailureRecord(payload)
				if err != nil {
					return result, err
				}
				if changed {
					result.plan.FailureRecords++
					result.plan.TextBytesBefore += saved
				}
			}
			if changed {
				row["payload"], _ = encodeEncryptedCleanup(payload)
			}
		case "compacted":
			if payload["replacement_history"] == nil {
				break
			}
			var history []json.RawMessage
			if err := json.Unmarshal(payload["replacement_history"], &history); err != nil {
				return result, fmt.Errorf("invalid compacted replacement history")
			}
			replacementSeen := make(map[string]string)
			for i, item := range history {
				var fields map[string]json.RawMessage
				if json.Unmarshal(item, &fields) != nil {
					return result, fmt.Errorf("invalid replacement item")
				}
				originalID := fields["id"]
				syntheticID := cleanupJSONString(fields["id"]) == ""
				if syntheticID {
					fields["id"] = json.RawMessage(fmt.Sprintf(`"cc-context-replacement-%d"`, i))
					item, _ = encodeEncryptedCleanup(fields)
				}
				updated, snapshots, _, before, after, messages, err := cleanContextMessage(item, true, replacementSeen, nil)
				if err != nil {
					return result, err
				}
				result.plan.DuplicateSnapshots += snapshots
				result.plan.Messages += messages
				result.plan.TextBytesBefore += before
				result.plan.TextBytesAfter += after
				if snapshots > 0 {
					if syntheticID {
						_ = json.Unmarshal(updated, &fields)
						if originalID != nil {
							fields["id"] = originalID
						} else {
							delete(fields, "id")
						}
						updated, _ = encodeEncryptedCleanup(fields)
					}
					history[i], changed = updated, true
				}
			}
			if changed {
				payload["replacement_history"], _ = encodeEncryptedCleanup(history)
				row["payload"], _ = encodeEncryptedCleanup(payload)
			}
		}
		if changed {
			encoded, err := encodeEncryptedCleanup(row)
			if err != nil || len(encoded) > len(body) {
				return result, fmt.Errorf("cleanup cannot preserve native record offsets at record %d", index+1)
			}
			copy(result.updated[offset:offset+len(body)], encoded)
			for i := offset + len(encoded); i < offset+len(body); i++ {
				result.updated[i] = ' '
			}
		}
		offset += len(line)
	}
	result.records = len(rows)
	return result, nil
}
