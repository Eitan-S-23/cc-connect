package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ResultLimiter measures a platform's encoded message, including the footer.
// A nonempty card is the actual serialized rich card intended for the wire.
type ResultLimiter interface {
	ResultTooLarge(body, footer, card string) bool
}

// DurableResultSender returns a platform receipt for an idempotent delivery.
// Exactly one of text, card or file is supplied. A blank receipt is ambiguous.
type DurableResultSender interface {
	SendResult(ctx context.Context, reply any, id, text, card string, file *FileAttachment) (string, error)
}

// ErrDeliveryUnknown distinguishes a missing acknowledgement from rejection.
var ErrDeliveryUnknown = errors.New("delivery outcome unknown")

func IsDeliveryUnknown(err error) bool {
	var netErr net.Error
	return errors.Is(err, ErrDeliveryUnknown) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr)
}

const (
	maxResultSegments = 3
	resultPageSize    = 1800
	resultTextTimeout = 30 * time.Second
	resultFileTimeout = 2 * time.Minute
)

func needsResultFile(p Platform, body, footer, card string) bool {
	if body == "" {
		return false
	}
	if len(body) > 4*maxResultSegments*maxPlatformMessageLen {
		return true
	}
	if limiter, ok := p.(ResultLimiter); ok && limiter.ResultTooLarge(body, footer, card) {
		return true
	}
	if splitter, ok := p.(MarkdownTableSplitter); ok && len(splitter.SplitMarkdownByTables(body, 5)) > 1 {
		return true
	}
	if card != "" {
		return len(card) > 28000
	}
	return utf8.RuneCountInString(body) > maxResultSegments*maxPlatformMessageLen || len(SplitMessageCodeFenceAware(body, maxPlatformMessageLen)) > maxResultSegments
}

func (e *Engine) SetMaxAttachmentSize(size int64) { e.maxAttachmentBytes.Store(size) }

func (e *Engine) canSendResultFile(p Platform, size int64) bool {
	if _, ok := p.(FileSender); !ok || e.attachmentSendDisabled.Load() {
		return false
	}
	limit := e.maxAttachmentBytes.Load()
	if limit <= 0 {
		limit = DefaultMaxAttachmentSize
	}
	if l, ok := p.(interface{ MaxFileSize() int64 }); ok && l.MaxFileSize() > 0 && limit > l.MaxFileSize() {
		limit = l.MaxFileSize()
	}
	return size > 0 && size <= limit
}

func resultID(body string) string {
	sum := sha256.Sum256([]byte(body))
	return fmt.Sprintf("%x", sum[:12])
}

func resultMarkdown(body string) FileAttachment {
	return FileAttachment{Data: []byte(body), MimeType: "text/markdown; charset=utf-8", FileName: "result-" + resultID(body) + ".md"}
}

func historyResultCommand(text string) string { return "/history result " + resultID(text) + " 1" }

// IsResultPageCommand uses the same command resolution as handleCommand.
// A platform must check the original conversation before paging its history.
func IsResultPageCommand(text string) bool {
	parts := splitCommandArgs(text)
	if len(parts) < 2 || parts[1] != "result" {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(strings.ToLower(parts[0]), "/"), "@")
	return matchPrefix(name, builtinCommands) == "history"
}

func (e *Engine) resultSummary(body, command string, attach bool) string {
	key := MsgKey("result_pages")
	if attach {
		key = "result_file"
	}
	// A short plain excerpt never creates a second Markdown table or code block.
	excerpt := body
	if len(excerpt) > 1024 {
		excerpt = excerpt[:1024]
	}
	head := strings.Join(strings.Fields(truncateRelay(excerpt, 220)), " ")
	head = strings.NewReplacer("|", "｜", "`", "｀", "<", "＜", ">", "＞", "@", "＠").Replace(head)
	return head + "\n\n" + e.i18n.Tf(key, len(body), command)
}

func (e *Engine) sendLongResult(p Platform, reply any, body string) {
	if !e.canSendResultFile(p, int64(len(body))) {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, resultFileTimeout)
	defer cancel()
	if err := p.(FileSender).SendFile(ctx, reply, resultMarkdown(body)); err != nil {
		slog.Warn("result attachment not confirmed", "platform", p.Name())
		e.send(p, reply, e.i18n.Tf("result_unconfirmed", historyResultCommand(body)))
	}
}

// Use plain note elements to avoid interpreting partial tables or action links
// when paging through a document split in the middle of a Markdown block.
func (e *Engine) resultPage(body, command string, page int) *CardBuilder {
	runes := []rune(body)
	pages := max(1, (len(runes)+resultPageSize-1)/resultPageSize)
	page = min(max(1, page), pages)
	start := (page - 1) * resultPageSize
	b := NewCard().Title(e.i18n.Tf("result_page", page, pages), "blue").Note(string(runes[start:min(len(runes), start+resultPageSize)]))
	if page > 1 {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_previous"), "cmd:"+command+strconv.Itoa(page-1)))
	}
	if page < pages {
		b.ButtonsEqual(DefaultBtn(e.i18n.T("relay_next"), "cmd:"+command+strconv.Itoa(page+1)))
	}
	return b
}

func (e *Engine) historyResult(p Platform, msg *Message, s *Session, args []string) {
	if len(args) == 2 {
		page, err := strconv.Atoi(args[1])
		if err == nil && page > 0 {
			for _, item := range s.GetHistory(0) {
				if item.Role != "assistant" {
					continue
				}
				body := item.Content
				if stripped, ok := stripTrailingSilent(body); ok {
					body = stripped
				}
				if isSilentReply(body) || resultID(body) != args[0] {
					continue
				}
				cmd := "/history result " + args[0] + " "
				b := e.resultPage(body, cmd, page)
				if !supportsCards(p) && page < (utf8.RuneCountInString(body)+resultPageSize-1)/resultPageSize {
					b.Note(cmd + strconv.Itoa(page+1))
				}
				e.replyWithCard(p, msg.ReplyCtx, b.Build())
				return
			}
		}
	}
	e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHistoryEmpty))
}

func (e *Engine) boundedPreview(p Platform, body string) string {
	if needsResultFile(p, body, "", "") {
		return e.i18n.T("result_preview")
	}
	return body
}

// deliverSavedText handles results outside the foreground preview loop.
func (e *Engine) deliverSavedText(p Platform, reply any, body string) error {
	if needsResultFile(p, body, "", "") {
		summary := e.resultSummary(body, historyResultCommand(body), e.canSendResultFile(p, int64(len(body))))
		if err := e.sendWithError(p, reply, summary); err != nil {
			return err
		}
		e.sendLongResult(p, reply, body)
		return nil
	}
	for _, part := range SplitMessageCodeFenceAware(body, maxPlatformMessageLen) {
		if err := e.sendWithError(p, reply, part); err != nil {
			return err
		}
	}
	return nil
}
