package feishu

import (
	"context"
	"fmt"
	"strings"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func privateCardCommand(action string) bool {
	for _, command := range []string{"/relay", "/bind", "/handoff", "/project", "/provider manage", "/upgrade auth", "/usage quota", "/usage refresh"} {
		if action == "cmd:"+command || strings.HasPrefix(action, "cmd:"+command+" ") {
			return true
		}
	}
	return false
}

// Cards survive a restart; the inbound-message cache does not. Only Feishu's
// authenticated chat metadata may repopulate it for a card callback.
func (p *Platform) resolvePrivateChat(ctx context.Context, chatID string) (bool, error) {
	if chatID == "" {
		return false, fmt.Errorf("%s: callback chat is missing", p.tag())
	}
	for {
		p.privateChatMu.Lock()
		if private, known := p.privateChats[chatID]; known {
			p.privateChatMu.Unlock()
			return private, nil
		}
		if done, pending := p.privateChatLookups[chatID]; pending {
			p.privateChatMu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		if err := ctx.Err(); err != nil {
			p.privateChatMu.Unlock()
			return false, err
		}
		if p.privateChatLookups == nil {
			p.privateChatLookups = map[string]chan struct{}{}
		}
		done := make(chan struct{})
		p.privateChatLookups[chatID] = done
		p.privateChatMu.Unlock()

		private, err := p.queryPrivateChat(ctx, chatID)
		p.privateChatMu.Lock()
		if current, known := p.privateChats[chatID]; known {
			private, err = current, nil
		} else if err == nil {
			if p.privateChats == nil {
				p.privateChats = map[string]bool{}
			}
			p.privateChats[chatID] = private
		}
		delete(p.privateChatLookups, chatID)
		close(done)
		p.privateChatMu.Unlock()
		return private, err
	}
}

func (p *Platform) queryPrivateChat(ctx context.Context, chatID string) (bool, error) {
	if p.client == nil {
		return false, fmt.Errorf("%s: chat verification client is unavailable", p.tag())
	}
	request := larkim.NewGetChatReqBuilder().ChatId(chatID).Build()
	var response *larkim.GetChatResp
	err := p.withFreshTenantAccessTokenRetry(ctx, "verify callback chat", func(client *lark.Client, options ...larkcore.RequestOptionFunc) error {
		var err error
		response, err = client.Im.Chat.Get(ctx, request, options...)
		if err != nil {
			return fmt.Errorf("%s: chat verification request: %w", p.tag(), err)
		}
		if response == nil {
			return fmt.Errorf("%s: chat verification returned no response", p.tag())
		}
		if !response.Success() {
			return fmt.Errorf("%s: chat verification failed code=%d", p.tag(), response.Code)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if response.Data == nil || response.Data.ChatMode == nil {
		return false, fmt.Errorf("%s: chat verification returned no chat mode", p.tag())
	}
	mode := *response.Data.ChatMode
	if mode != "p2p" && mode != "group" && mode != "topic" {
		return false, fmt.Errorf("%s: chat verification returned an unknown chat mode", p.tag())
	}
	return mode == "p2p", nil
}
