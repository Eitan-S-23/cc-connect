package feishu

import (
	"context"
	"errors"
	"net/url"
	"strings"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// WorkCardLink uses only the platform's official message link. A missing link
// gets one bounded metadata lookup; it never guesses a route from a message ID.
func (p *Platform) WorkCardLink(ctx context.Context, receipt any, label string) (string, error) {
	handle, ok := receipt.(*feishuPreviewHandle)
	if !ok || handle == nil {
		return "", errors.New("feishu: invalid work card receipt")
	}
	handle.mu.Lock()
	link, messageID, chatID := handle.messageLink, handle.messageID, handle.chatID
	handle.mu.Unlock()
	if link == "" && messageID != "" && p.client != nil {
		var resp *larkim.GetMessageResp
		err := p.withFreshTenantAccessTokenRetry(ctx, "work card link", func(client *lark.Client, options ...larkcore.RequestOptionFunc) error {
			var err error
			resp, err = client.Im.Message.Get(ctx, larkim.NewGetMessageReqBuilder().MessageId(messageID).Build(), options...)
			return err
		})
		if err != nil {
			return "", err
		}
		if resp != nil && resp.Success() && resp.Data != nil {
			for _, item := range resp.Data.Items {
				if item != nil && stringValue(item.MessageId) == messageID &&
					(item.ChatId == nil || stringValue(item.ChatId) == chatID) && (item.Deleted == nil || !*item.Deleted) {
					link = stringValue(item.MessageAppLink)
					break
				}
			}
		}
	}
	formatted, err := formatWorkCardLink(link, label)
	if err != nil {
		return "", err
	}
	handle.mu.Lock()
	handle.messageLink = link
	handle.mu.Unlock()
	return formatted, nil
}

func formatWorkCardLink(link, label string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || strings.ContainsAny(link, "\r\n") ||
		(u.Hostname() != "applink.feishu.cn" && u.Hostname() != "applink.larksuite.com") {
		return "", errors.New("feishu: official work card link unavailable")
	}
	label = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;").Replace(label)
	target := strings.NewReplacer("(", "%28", ")", "%29").Replace(u.String())
	return "[" + label + "](" + target + ")", nil
}
