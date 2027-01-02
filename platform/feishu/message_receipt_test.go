package feishu

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/stretchr/testify/require"
)

type messageReceiptTransport struct {
	scenario string
	ids      []string
	uploads  int
}

func (s *messageReceiptTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
	}
	ok := func(jsonBody string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(jsonBody))}, nil
	}
	switch {
	case strings.Contains(r.URL.Path, "tenant_access_token"):
		return ok(`{"code":0,"expire":7200,"tenant_access_token":"local-only"}`)
	case strings.HasSuffix(r.URL.Path, "/files") || strings.HasSuffix(r.URL.Path, "/images"):
		s.uploads++
		if s.scenario == "upload" && s.uploads == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return ok(`{"code":0,"data":{"file_key":"fixture","image_key":"fixture"}}`)
	case strings.Contains(r.URL.Path, "/messages"):
		var body struct{ UUID string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		s.ids = append(s.ids, body.UUID)
		switch s.scenario {
		case "first":
			if len(s.ids) == 1 {
				return nil, io.ErrUnexpectedEOF
			}
		case "lost-then-refused":
			if len(s.ids) == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			return ok(`{"code":230002,"msg":"refused"}`)
		case "blank":
			return ok(`{"code":0,"data":{"message_id":"  "}}`)
		case "deleted":
			return ok(`{"code":0,"data":{"message_id":"receipt","deleted":true}}`)
		case "other-chat":
			return ok(`{"code":0,"data":{"message_id":"receipt","chat_id":"other"}}`)
		case "lost":
			return nil, io.ErrUnexpectedEOF
		case "empty":
			return ok(`{"code":0,"data":{}}`)
		case "refused":
			return ok(`{"code":230002,"msg":"refused"}`)
		}
		return ok(`{"code":0,"data":{"message_id":"receipt"}}`)
	}
	return nil, io.ErrUnexpectedEOF
}

func TestMessageReceiptRetriesKeepOneIDPerSend(t *testing.T) {
	initial, maximum := transientRetryInitial, transientRetryMaxDelay
	transientRetryInitial, transientRetryMaxDelay = time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { transientRetryInitial, transientRetryMaxDelay = initial, maximum })
	for _, route := range []string{"create", "reply"} {
		for _, kind := range []string{"file", "image", "audio", "video", "caption", "result", "preview"} {
			for _, failure := range []string{"normal", "first", "lost", "upload", "empty", "refused", "blank", "deleted", "other-chat", "lost-then-refused"} {
				if (kind == "caption" || kind == "preview") && failure == "upload" {
					continue
				}
				t.Run(route+"/"+kind+"/"+failure, func(t *testing.T) {
					tr := &messageReceiptTransport{scenario: failure}
					p := &Platform{platformName: "feishu", client: lark.NewClient("mock", "test", lark.WithHttpClient(&http.Client{Transport: tr}), lark.WithOpenBaseUrl("https://fixture.invalid"))}
					rc := replyContext{chatID: "local", sessionKey: "feishu:local:fixture"}
					if route == "reply" {
						rc.messageID = "parent"
					}
					data := []byte("sample")
					ctx := t.Context()
					file := core.FileAttachment{FileName: "报告.pdf", Data: data}
					send := func() error {
						switch kind {
						case "file":
							return p.SendFile(ctx, rc, file)
						case "image":
							return p.SendImage(ctx, rc, core.ImageAttachment{FileName: "sample.png", Data: data})
						case "audio":
							return p.SendAudio(ctx, rc, data, "opus")
						case "video":
							return p.SendVideo(ctx, rc, data, "mp4", "sample.mp4")
						case "preview":
							p.useInteractiveCard = true
							_, err := p.SendPreviewStart(ctx, rc, "preview")
							return err
						case "result":
							_, err := p.SendResult(ctx, rc, "result-1", "", "", &file)
							return err
						default:
							return p.Send(ctx, rc, "caption")
						}
					}
					err := send()
					sends := 1
					switch {
					case failure == "refused":
						require.Error(t, err)
						require.False(t, core.IsDeliveryUnknown(err))
					case failure == "lost-then-refused":
						require.True(t, core.IsDeliveryUnknown(err))
						if kind != "result" {
							sends++
						}
					case failure == "empty" || failure == "blank" || failure == "other-chat" || failure == "deleted" || failure == "lost" || failure == "first" && kind == "result":
						require.True(t, core.IsDeliveryUnknown(err), "missing confirmation: %v", err)
						if failure == "lost" && kind != "result" {
							sends += maxTransientRetries
						}
					default:
						require.NoError(t, err)
						if failure == "first" {
							sends++
						}
					}
					require.Len(t, tr.ids, sends)
					require.NotEmpty(t, tr.ids[0])
					for _, id := range tr.ids {
						require.Equal(t, tr.ids[0], id)
					}
					if failure == "upload" {
						require.Equal(t, 2, tr.uploads)
					} else if kind != "caption" && kind != "preview" {
						require.Equal(t, 1, tr.uploads)
					}
					if failure == "normal" {
						require.NoError(t, send())
						require.Len(t, tr.ids, 2)
						if kind == "result" {
							require.Equal(t, tr.ids[0], tr.ids[1])
						} else {
							require.NotEqual(t, tr.ids[0], tr.ids[1])
						}
					}
				})
			}
		}
	}
}
