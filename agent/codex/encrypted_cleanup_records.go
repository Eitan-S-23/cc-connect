package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

func cleanupJSONString(value json.RawMessage) string {
	var text string
	_ = json.Unmarshal(value, &text)
	return text
}

func encodeEncryptedCleanup(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}

func cleanReasoningRecord(item json.RawMessage) (json.RawMessage, int, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(item, &fields); err != nil {
		return nil, 0, err
	}
	if cleanupJSONString(fields["type"]) != "reasoning" {
		return item, 0, nil
	}
	if _, exists := fields["encrypted_content"]; !exists {
		return item, 0, nil
	}
	delete(fields, "encrypted_content")
	updated, err := encodeEncryptedCleanup(fields)
	return updated, 1, err
}

func cleanEncryptedRecord(row map[string]json.RawMessage) (int, error) {
	switch cleanupJSONString(row["type"]) {
	case "response_item":
		payload, count, err := cleanReasoningRecord(row["payload"])
		if count > 0 && err == nil {
			row["payload"] = payload
		}
		return count, err
	case "compacted":
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(row["payload"], &payload); err != nil {
			return 0, err
		}
		if payload["replacement_history"] == nil {
			return 0, nil
		}
		var history []json.RawMessage
		if err := json.Unmarshal(payload["replacement_history"], &history); err != nil {
			return 0, err
		}
		count := 0
		for i, item := range history {
			updated, n, err := cleanReasoningRecord(item)
			if err != nil {
				return 0, err
			}
			history[i] = updated
			count += n
		}
		if count > 0 {
			var err error
			payload["replacement_history"], err = encodeEncryptedCleanup(history)
			if err != nil {
				return 0, err
			}
			row["payload"], err = encodeEncryptedCleanup(payload)
			return count, err
		}
	}
	return 0, nil
}

func containsEncryptedCleanupField(value json.RawMessage) bool {
	value = bytes.TrimSpace(value)
	if len(value) == 0 {
		return false
	}
	switch value[0] {
	case '{':
		var fields map[string]json.RawMessage
		if json.Unmarshal(value, &fields) != nil {
			return false
		}
		if _, exists := fields["encrypted_content"]; exists {
			return true
		}
		for _, child := range fields {
			if containsEncryptedCleanupField(child) {
				return true
			}
		}
	case '[':
		var values []json.RawMessage
		if json.Unmarshal(value, &values) != nil {
			return false
		}
		for _, child := range values {
			if containsEncryptedCleanupField(child) {
				return true
			}
		}
	}
	return false
}

func buildEncryptedCleanup(ctx context.Context, original []byte, id string) ([]byte, int, error) {
	if len(original) == 0 || !utf8.Valid(original) {
		return nil, 0, fmt.Errorf("history is not valid UTF-8")
	}
	updated := bytes.Clone(original)
	lines := bytes.SplitAfter(original, []byte{'\n'})
	offset, removed := 0, 0
	for index, line := range lines {
		if len(line) == 0 && index == len(lines)-1 {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		body := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		var row map[string]json.RawMessage
		if err := json.Unmarshal(body, &row); err != nil || row == nil {
			return nil, 0, fmt.Errorf("invalid history JSON at record %d", index+1)
		}
		if index == 0 {
			var meta map[string]json.RawMessage
			if cleanupJSONString(row["type"]) != "session_meta" || json.Unmarshal(row["payload"], &meta) != nil ||
				cleanupJSONString(meta["id"]) != id {
				return nil, 0, fmt.Errorf("history header does not match the requested thread")
			}
			if base := meta["history_base"]; len(base) > 0 && !bytes.Equal(bytes.TrimSpace(base), []byte("null")) {
				return nil, 0, fmt.Errorf("referenced parent history cannot be modified in place; use /recover")
			}
		}
		count, err := cleanEncryptedRecord(row)
		if err != nil {
			return nil, 0, fmt.Errorf("invalid reasoning history at record %d", index+1)
		}
		encoded, err := encodeEncryptedCleanup(row)
		if err != nil {
			return nil, 0, err
		}
		if containsEncryptedCleanupField(encoded) {
			return nil, 0, fmt.Errorf("unsupported opaque history at record %d; use /recover", index+1)
		}
		if count > 0 {
			if len(encoded) > len(body) {
				return nil, 0, fmt.Errorf("cleanup would change record offsets at record %d", index+1)
			}
			copy(updated[offset:offset+len(body)], encoded)
			for i := offset + len(encoded); i < offset+len(body); i++ {
				updated[i] = ' '
			}
			removed += count
		}
		offset += len(line)
	}
	return updated, removed, nil
}
