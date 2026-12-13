package feishu

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// Mirror the chat and thread routes supported by the Lark CLI. The two spellings
// of thread parameters serve different clients. Zero is a valid position.
func (p *Platform) positionLink(chat, thread, position, reply *string) string {
	id := stringValue(chat)
	if !strings.HasPrefix(id, "oc_") || !isValidFeishuLookupID(id) {
		return ""
	}
	host := "applink.feishu.cn"
	if p.platformName == "lark" || p.domain == lark.LarkBaseUrl {
		host = "applink.larksuite.com"
	}
	u := url.URL{Scheme: "https", Host: host}
	query := url.Values{}
	if _, err := strconv.ParseUint(stringValue(reply), 10, 64); err == nil && isValidFeishuLookupID(stringValue(thread)) {
		u.Path = "/client/thread/open"
		query.Set("openchatid", id)
		query.Set("open_chat_id", id)
		query.Set("openthreadid", *thread)
		query.Set("open_thread_id", *thread)
		query.Set("thread_position", *reply)
	} else if _, err := strconv.ParseUint(stringValue(position), 10, 64); err == nil {
		u.Path = "/client/chat/open"
		query.Set("openChatId", id)
		query.Set("position", *position)
	} else {
		return ""
	}
	u.RawQuery = query.Encode()
	return u.String()
}

func (p *Platform) WorkCardLink(ctx context.Context, receipt any, label string) (string, error) {
	handle, ok := receipt.(*feishuPreviewHandle)
	if !ok || handle == nil {
		return "", errors.New("feishu: invalid work card receipt")
	}
	handle.mu.Lock()
	link, messageID, chatID := handle.messageLink, handle.messageID, handle.chatID
	fallback := handle.positionLink
	handle.mu.Unlock()
	if messageID == "" || p.isMessageRecalled(messageID) {
		return "", errors.New("feishu: missing or recalled work card")
	}
	if _, err := formatWorkCardLink(link, label); err != nil {
		link = ""
	}
	reason := "missing_metadata"
	if link == "" && p.client != nil {
		var resp *larkim.GetMessageResp
		err := p.withFreshTenantAccessTokenRetry(ctx, "work card link", func(client *lark.Client, options ...larkcore.RequestOptionFunc) error {
			var err error
			resp, err = client.Im.Message.Get(ctx, larkim.NewGetMessageReqBuilder().MessageId(messageID).Build(), options...)
			return err
		})
		if err != nil || resp == nil || !resp.Success() || resp.Data == nil {
			reason = "lookup_failed"
			if ctx.Err() != nil {
				reason = "lookup_timeout"
			}
		} else {
			reason = "receipt_mismatch"
			// An explicit contradiction invalidates even the send-time position.
			originalPosition := fallback
			fallback = ""
			for _, item := range resp.Data.Items {
				if item != nil && stringValue(item.MessageId) == messageID {
					if item.ChatId != nil && stringValue(item.ChatId) != chatID || item.Deleted != nil && *item.Deleted {
						break
					}
					fallback = originalPosition
					reason = "missing_link_and_position"
					link = stringValue(item.MessageAppLink)
					if pos := p.positionLink(&chatID, item.ThreadId, item.MessagePosition, item.ThreadMessagePosition); pos != "" {
						fallback = pos
					}
					break
				}
			}
		}
	}
	formatted, err := formatWorkCardLink(link, label)
	if err != nil && fallback != "" {
		link = fallback
		formatted, err = formatWorkCardLink(link, label)
	}
	if err != nil {
		slog.Warn("feishu: work card link unavailable", "reason", reason)
		return "", err
	}
	if p.isMessageRecalled(messageID) {
		return "", errors.New("feishu: work card recalled during lookup")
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
