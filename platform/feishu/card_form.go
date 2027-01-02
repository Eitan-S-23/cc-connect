package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func (*interactivePlatform) SupportsCardForms() bool { return true }

func (*interactivePlatform) DetachCardFormReply(replyCtx any) any {
	if rc, ok := replyCtx.(replyContext); ok {
		rc.formResult = nil
		return rc
	}
	return replyCtx
}

type cardFormResult struct {
	card    *core.Card
	message string
}

func isProviderNewCardCommand(action string) bool {
	args := strings.Fields(strings.TrimPrefix(action, "cmd:"))
	return strings.HasPrefix(action, "cmd:") && len(args) >= 2 && args[0] == "/provider" && args[1] == "new"
}

func renderInputForm(form core.CardForm, sessionKey string, languages ...core.Language) map[string]any {
	lang := core.LangEnglish
	if len(languages) > 0 {
		lang = languages[0]
	}
	var elements []map[string]any
	for _, field := range form.Fields {
		if field.DateTime {
			elements = append(elements, map[string]any{"tag": "picker_datetime", "name": field.Name, "required": field.Required, "width": "fill", "placeholder": plainText(field.Label), "value": map[string]string{"field": field.Name}})
			continue
		}
		if len(field.Options) > 0 || field.Multi {
			options := make([]map[string]any, 0, len(field.Options))
			for _, option := range field.Options {
				options = append(options, map[string]any{"text": plainText(option.Text), "value": option.Value})
			}
			selectField := map[string]any{"tag": "select_static", "name": field.Name, "label": plainText(field.Label), "label_position": "top", "placeholder": plainText(field.Label), "width": "fill", "required": field.Required, "options": options}
			selectField["disabled"] = field.Disabled
			if field.Placeholder != "" {
				selectField["placeholder"] = plainText(field.Placeholder)
			}
			if field.Multi {
				selectField["tag"] = "multi_select_static"
				if field.DefaultValue != "" {
					selectField["selected_values"] = strings.Split(field.DefaultValue, ",")
				}
			} else if field.DefaultValue != "" {
				selectField["initial_option"] = field.DefaultValue
			}
			elements = append(elements, selectField)
			continue
		}
		inputType := "text"
		if field.Secret {
			inputType = "password"
		} else if field.Multiline {
			inputType = "multiline_text"
		}
		// The Feishu v1 input schema only accepts max_length in [1, 1000].
		maxLength := field.MaxLength
		if maxLength <= 0 || maxLength > 1000 {
			maxLength = 1000
		}
		input := map[string]any{
			"tag": "input", "name": field.Name,
			"label": plainText(field.Label), "label_position": "top",
			"placeholder": plainText(field.Placeholder), "width": "fill",
			"required": field.Required, "max_length": maxLength, "input_type": inputType,
		}
		if field.DefaultValue != "" && !field.Secret {
			input["default_value"] = field.DefaultValue
		}
		elements = append(elements, input)
	}
	var columns []map[string]any
	buttons := append([]core.CardButton{form.Submit}, form.ExtraSubmits...)
	buttons = append(buttons, form.Cancel)
	for i, btn := range buttons {
		button := map[string]any{
			"tag": "button", "name": "provider_form_cancel", "text": plainText(btn.Text),
			"type": btn.Type, "width": "fill", "action_type": "request",
			"value": map[string]string{"action": btn.Value, "form_id": form.ID, "session_key": sessionKey, "language": string(lang)},
		}
		if btn.Disabled {
			button["disabled"] = true
		}
		if i < len(buttons)-1 {
			button["name"] = "provider_form_submit"
			if i > 0 {
				button["name"] = "provider_form_submit_" + strconv.Itoa(i)
			}
			// renderCardMap emits the v1 schema, which uses action_type.
			// https://open.feishu.cn/document/feishu-cards/card-components/containers/form-container
			button["action_type"] = "form_submit"
		}
		columns = append(columns, map[string]any{
			"tag": "column", "width": "weighted", "weight": 1,
			"elements": []map[string]any{button},
		})
	}
	width := 2
	if form.StackButtons {
		width = 1
	}
	for start := 0; start < len(columns); start += width {
		elements = append(elements, map[string]any{"tag": "column_set", "flex_mode": "none", "columns": columns[start:min(len(columns), start+width)]})
	}
	return map[string]any{"tag": "form", "name": form.ID, "elements": elements}
}

// Text replies become validation toasts, leaving every native input untouched.
// A successful submit/cancel replaces the form with the updated Provider menu.
func (p *Platform) onCardFormSubmit(event *callback.CardActionTriggerEvent, action, sessionKey, userID, chatID, messageID string) (*callback.CardActionTriggerResponse, error) {
	id, _ := event.Event.Action.Value["form_id"].(string)
	translate := p.cardTranslator(event.Event.Action.Value)
	invalid := func() (*callback.CardActionTriggerResponse, error) {
		return cardFormResponse(cardFormResult{message: translate(core.MsgNativeFormInvalid)}, sessionKey), nil
	}
	values := make(map[string]string)
	if strings.HasPrefix(action, "cmd:/queue ") {
		for k, v := range event.Event.Action.FormValue {
			if k == "notify_events" || k == "mention_events" {
				if v == nil {
					values[k] = ""
					continue
				}
				selected, ok := v.([]any)
				if !ok {
					return invalid()
				}
				var events []string
				for _, item := range selected {
					value, ok := item.(string)
					if !ok {
						return invalid()
					}
					events = append(events, value)
				}
				values[k] = strings.Join(events, ",")
				continue
			}
			s, ok := v.(string)
			if !ok {
				return invalid()
			}
			values[k] = s
		}
	}
	if action == "cmd:/upgrade auth submit" {
		values["token"], _ = event.Event.Action.FormValue["token"].(string)
	}
	if action == "cmd:/provider new submit" {
		if v, exists := event.Event.Action.FormValue["sync"]; exists {
			choice, ok := v.(string)
			if !ok {
				return invalid()
			}
			values["sync"] = choice
		}
		for _, name := range []string{"name", "base_url", "api_key", "model"} {
			values[name], _ = event.Event.Action.FormValue[name].(string)
		}
	}
	if action == "cmd:/provider manage edit-submit" {
		for _, name := range []string{"base_url", "api_key", "sync"} {
			values[name], _ = event.Event.Action.FormValue[name].(string)
		}
	}
	if action == "cmd:/provider manage edit-select" {
		values["provider"], _ = event.Event.Action.FormValue["provider"].(string)
	}
	if action == "cmd:/provider manage delete-preview" {
		selected, ok := event.Event.Action.FormValue["providers"].([]any)
		if !ok {
			return invalid()
		}
		var tokens []string
		for _, value := range selected {
			token, ok := value.(string)
			if !ok {
				return invalid()
			}
			tokens = append(tokens, token)
		}
		values["providers"] = strings.Join(tokens, ",")
	}
	if (strings.HasPrefix(action, "cmd:/usage quota ") || strings.HasPrefix(action, "cmd:/relay ") || strings.HasPrefix(action, "cmd:/handoff ") || strings.HasPrefix(action, "cmd:/project ") || strings.HasPrefix(action, "cmd:/provider manage push-") || strings.HasPrefix(action, "cmd:/notify ") || strings.HasPrefix(action, "cmd:/protect ")) && core.IsNativeFormCommand(strings.TrimPrefix(action, "cmd:")) {
		for name, v := range event.Event.Action.FormValue {
			if v == nil && strings.HasPrefix(action, "cmd:/protect ") && (name == "features" || name == "directories") {
				values[name] = ""
				continue
			}
			if text, ok := v.(string); ok {
				values[name] = text
			} else if selected, ok := v.([]any); ok {
				var text []string
				for _, value := range selected {
					s, ok := value.(string)
					if !ok {
						return invalid()
					}
					text = append(text, s)
				}
				values[name] = strings.Join(text, ",")
			} else {
				return invalid()
			}
		}
	}
	done := make(chan cardFormResult, 1)
	rc := replyContext{privateChat: p.trustedPrivateChat(chatID), messageID: messageID, chatID: chatID, sessionKey: sessionKey, formResult: done}
	var submission *core.CardFormSubmission
	if core.IsNativeFormCommand(strings.TrimPrefix(action, "cmd:")) {
		submission = &core.CardFormSubmission{ID: id, Values: values}
	}
	hasChatContext := event.Event.Context != nil && event.Event.Context.OpenChatID != ""
	// Local creation also works with legacy forms that have no scope selector.
	verifyChat := action == "cmd:/provider new submit" && values["sync"] != "" && values["sync"] != "local"
	if privateCardCommand(action) {
		verifyChat = true
	}
	dispatchRC := rc
	go func() {
		if verifyChat {
			if !hasChatContext {
				done <- cardFormResult{message: translate(core.MsgNativeFormChatUnverified)}
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			private, err := p.resolvePrivateChat(ctx, chatID)
			cancel()
			if err != nil {
				slog.Warn(p.tag()+": callback chat verification failed", "error", err)
				done <- cardFormResult{message: translate(core.MsgNativeFormChatUnverified)}
				return
			}
			dispatchRC.privateChat = private
		}
		p.dispatchCoreMessage(&core.Message{
			SessionKey: sessionKey, Platform: p.platformName, UserID: userID, MessageID: messageID,
			Content: strings.TrimPrefix(action, "cmd:"), ReplyCtx: dispatchRC,
			Form: submission,
		})
	}()
	select {
	case result := <-done:
		return cardFormResponse(result, sessionKey), nil
	case <-time.After(cardNavTimeout):
		go func() {
			select {
			case result := <-done:
				// Address this exact form message, not whichever card was clicked last.
				rc.formResult = nil
				rc.privateChat = p.trustedPrivateChat(chatID)
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				var err error
				if result.card != nil {
					err = p.patchFormCard(ctx, messageID, result.card, sessionKey)
					if err != nil {
						err = p.deliverFormFallback(ctx, rc, messageID, result.card)
					}
				} else {
					err = p.Reply(ctx, rc, result.message)
				}
				if err != nil {
					slog.Warn(p.tag() + ": form feedback delivery failed")
				}
			case <-time.After(2 * time.Minute):
				slog.Warn(p.tag() + ": form submission timed out")
				rc.formResult = nil
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := p.Reply(ctx, rc, translate(core.MsgNativeFormTimeout)); err != nil {
					slog.Warn(p.tag() + ": form timeout feedback delivery failed")
				}
			}
		}()
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: translate(core.MsgNativeFormPending)}}, nil
	}
}

// Feishu deduplicates the stable UUID server-side, including retry after a
// process restart or a response lost after successful creation.
func (p *Platform) deliverFormFallback(ctx context.Context, rc replyContext, messageID string, card *core.Card) error {
	if messageID == "" || !rc.privateChat || !p.trustedPrivateChat(rc.chatID) || !strings.HasPrefix(rc.sessionKey, p.tag()+":"+rc.chatID+":") {
		return fmt.Errorf("%s: original private form route is unavailable", p.tag())
	}
	content := renderCard(card, rc.sessionKey)
	hash := sha256.Sum256([]byte(messageID + "\n" + rc.sessionKey + "\n" + content))
	return p.createMessage(ctx, rc.chatID, larkim.MsgTypeInteractive, content, "send latest form state", hex.EncodeToString(hash[:16]))
}

func cardFormResponse(result cardFormResult, sessionKey string) *callback.CardActionTriggerResponse {
	if result.card != nil {
		return &callback.CardActionTriggerResponse{Card: &callback.Card{Type: "raw", Data: renderCardMap(result.card, sessionKey)}}
	}
	return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: result.message}}
}
