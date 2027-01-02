package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func (p *Platform) MaxFileSize() int64 { return 30 << 20 }

func (p *Platform) ResultTooLarge(body, footer, card string) bool {
	if len(body) > maxRichCardJSONBytes || countMarkdownTables(body) > maxCardTables {
		return true
	}
	if card != "" {
		return len(card) > maxRichCardJSONBytes
	}
	if footer != "" {
		body = sanitizeMarkdownURLs(preprocessFeishuMarkdown(body))
		footer = sanitizeMarkdownURLs(preprocessFeishuMarkdown(footer))
		return len(buildCardJSONWithStatusFooter(body, footer)) > maxRichCardJSONBytes
	}
	_, encoded := buildReplyContent(body)
	return len(encoded) > maxRichCardJSONBytes || len(buildPreviewCardJSON(body)) > maxRichCardJSONBytes
}

// SendResult always uses the original journal route and a stable, bounded
// Feishu UUID. A transport error can follow a successful message creation.
func (p *Platform) SendResult(ctx context.Context, rctx any, id, text, card string, file *core.FileAttachment) (string, error) {
	rc, ok := rctx.(replyContext)
	if !ok || rc.chatID == "" || id == "" || !strings.HasPrefix(rc.sessionKey, p.tag()+":"+rc.chatID+":") {
		return "", fmt.Errorf("%s: result route unavailable", p.tag())
	}
	var kind, content string
	switch {
	case file != nil:
		var err error
		kind, content, err = p.uploadAttachment(ctx, *file)
		if err != nil {
			return "", err
		}
	case card != "":
		if !isCardJSON(card) || len(card) > maxRichCardJSONBytes {
			return "", fmt.Errorf("%s: invalid result card", p.tag())
		}
		kind, content = larkim.MsgTypeInteractive, card
	default:
		text = p.resolveMentionsInContent(ctx, rc.chatID, text)
		kind, content = buildReplyContent(text)
		if len(content) > maxRichCardJSONBytes {
			return "", fmt.Errorf("%s: result exceeds platform limit", p.tag())
		}
	}
	hash := sha256.Sum256([]byte(rc.sessionKey + "\n" + id))
	uuid := hex.EncodeToString(hash[:16])
	var receipt string
	err := p.withFreshTenantAccessTokenRetry(ctx, "result", func(client *lark.Client, options ...larkcore.RequestOptionFunc) error {
		if p.shouldUseThreadOrReplyAPI(rc) {
			body := p.buildReplyMessageReqBody(rc, kind, content)
			body.Uuid = &uuid
			req := larkim.NewReplyMessageReqBuilder().MessageId(rc.messageID).Body(body).Build()
			result, err := client.Im.Message.Reply(ctx, req, options...)
			if err != nil {
				return fmt.Errorf("%w: reply result: %w", core.ErrDeliveryUnknown, err)
			}
			if !result.Success() {
				return fmt.Errorf("%s: reply result code=%d", p.tag(), result.Code)
			}
			if result.Data != nil && validMessageReceipt(rc.chatID, result.Data.MessageId, result.Data.ChatId, result.Data.Deleted) {
				receipt = *result.Data.MessageId
			}
		} else {
			body := larkim.NewCreateMessageReqBodyBuilder().ReceiveId(rc.chatID).MsgType(kind).Content(content).Uuid(uuid).Build()
			req := larkim.NewCreateMessageReqBuilder().ReceiveIdType(larkim.CreateMessageV1ReceiveIDTypeChatId).Body(body).Build()
			result, err := client.Im.Message.Create(ctx, req, options...)
			if err != nil {
				return fmt.Errorf("%w: create result: %w", core.ErrDeliveryUnknown, err)
			}
			if !result.Success() {
				return fmt.Errorf("%s: create result code=%d", p.tag(), result.Code)
			}
			if result.Data != nil && validMessageReceipt(rc.chatID, result.Data.MessageId, result.Data.ChatId, result.Data.Deleted) {
				receipt = *result.Data.MessageId
			}
		}
		if receipt == "" {
			return core.ErrDeliveryUnknown
		}
		return nil
	})
	return receipt, err
}
