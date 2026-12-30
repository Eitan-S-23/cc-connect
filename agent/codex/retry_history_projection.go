package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
)

func decodeRetryProjectionItem(text string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var item map[string]any
	if err := decoder.Decode(&item); err != nil || item == nil {
		return nil, fmt.Errorf("invalid retry projection message")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("invalid trailing retry projection data")
	}
	return item, nil
}

func retryHistoryProjectionEdit(text string, edit contextProjectionEdit) (contextProjectionEdit, error) {
	native, err := decodeRetryProjectionItem(edit.before)
	if err != nil {
		return contextProjectionEdit{}, err
	}
	projected, err := decodeRetryProjectionItem(text)
	if err != nil {
		return contextProjectionEdit{}, err
	}
	nativeType, _ := native["type"].(string)
	projectedType, _ := projected["type"].(string)
	if !strings.EqualFold(nativeType, projectedType) || (!strings.EqualFold(nativeType, "UserMessage") && !strings.EqualFold(nativeType, "AgentMessage")) {
		return contextProjectionEdit{}, fmt.Errorf("retry projection message type differs from native history")
	}
	// Native rollout enums and API ThreadItems use different casing; the API
	// also materializes absent UserMessage.clientId as null. Nothing else differs.
	projected["type"] = native["type"]
	if _, exists := native["clientId"]; !exists && strings.EqualFold(nativeType, "UserMessage") {
		if value, present := projected["clientId"]; present && value == nil {
			delete(projected, "clientId")
		}
	}
	if !reflect.DeepEqual(projected, native) {
		return contextProjectionEdit{}, fmt.Errorf("retry projection differs from its exact native mirror")
	}
	role, _, beforeSafe := retryCodexMessage(json.RawMessage(edit.before), false)
	afterRole, afterText, afterSafe := retryCodexMessage(json.RawMessage(edit.after), false)
	if !beforeSafe || !afterSafe || role == "" || role != afterRole {
		return contextProjectionEdit{}, fmt.Errorf("ambiguous retry projection text edit")
	}
	updated, err := editRetryCodexMessage(json.RawMessage(text), false, afterText)
	if err != nil || !json.Valid(bytes.TrimSpace(updated)) {
		return contextProjectionEdit{}, fmt.Errorf("invalid retry projection edit")
	}
	// Edit the projected record itself, retaining its API shape and every extra field.
	return contextProjectionEdit{edit.turn, edit.item, text, string(updated)}, nil
}
