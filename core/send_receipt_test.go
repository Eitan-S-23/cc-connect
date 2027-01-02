package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type receiptTestPlatform struct {
	audioVideoStubPlatform
	failAt int
	err    error
}

func (p *receiptTestPlatform) SendFile(ctx context.Context, dest any, f FileAttachment) error {
	if len(p.files)+1 == p.failAt {
		return p.err
	}
	return p.stubMediaPlatform.SendFile(ctx, dest, f)
}

func TestSendReceiptReportsOnlyDeliveredItems(t *testing.T) {
	for _, route := range []string{"protected", "ordinary"} {
		for _, tc := range []struct {
			label   string
			failure error
		}{
			{"Failed", errors.New("private test failure")}, {"Unconfirmed", ErrDeliveryUnknown},
		} {
			t.Run(route+tc.label, func(t *testing.T) {
				client, _, _ := protectedTestClient(t, false)
				p := &receiptTestPlatform{failAt: 2, err: tc.failure}
				p.n = "test"
				client.engine.interactiveStates[client.chat].platform = p
				q := SendRequest{
					Message: "file batch",
					Images:  []ImageAttachment{{FileName: "sample.png", MimeType: "image/png", Data: []byte("image")}},
					Files:   []FileAttachment{{FileName: "one.txt", Data: []byte("1")}, {FileName: "two.txt", Data: []byte("2")}, {FileName: "three.txt", Data: []byte("3")}},
					Audios:  []FileAttachment{{FileName: "sound.mp3", MimeType: "audio/mpeg", Data: []byte("audio")}},
					Videos:  []FileAttachment{{FileName: "movie.mp4", MimeType: "video/mp4", Data: []byte("video")}},
				}
				var rec *httptest.ResponseRecorder
				if route == "protected" {
					rec = protectedRequest(t, client, "/send", q)
					require.Equal(t, 502, rec.Code)
					require.NotContains(t, rec.Body.String(), "private test failure")
				} else {
					q.Project, q.SessionKey = "test", client.chat
					data, err := json.Marshal(q)
					require.NoError(t, err)
					rec = httptest.NewRecorder()
					api := &APIServer{engines: map[string]*Engine{"test": client.engine}}
					api.handleSend(rec, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(data)))
					require.Equal(t, 500, rec.Code)
				}
				require.Len(t, p.getSent(), 1)
				require.Len(t, p.images, 1)
				require.Len(t, p.files, 1)
				require.Empty(t, p.audios)
				require.Empty(t, p.videos)
				body := rec.Body.String()
				require.Contains(t, body, "Confirmed — --message, --image[1], --file[1]")
				require.Contains(t, body, tc.label+" — --file[2]")
				require.Contains(t, body, "Not attempted — --file[3], --audio[1], --video[1]")
			})
		}
	}
}

type receiptMediaPlatform struct {
	audioVideoStubPlatform
	failAudio bool
}

func (p *receiptMediaPlatform) SendAudio(ctx context.Context, dest any, data []byte, format string) error {
	if p.failAudio && len(p.audios) == 1 {
		return ErrDeliveryUnknown
	}
	return p.audioVideoStubPlatform.SendAudio(ctx, dest, data, format)
}
func (p *receiptMediaPlatform) SendVideo(ctx context.Context, dest any, data []byte, format, file string) error {
	if len(p.videos) == 1 {
		return errors.New("rejected")
	}
	return p.audioVideoStubPlatform.SendVideo(ctx, dest, data, format, file)
}

func TestSendReceiptAudioVideoRangesAndPreflight(t *testing.T) {
	q := SendRequest{Message: "note", Audios: make([]FileAttachment, 4), Videos: make([]FileAttachment, 4), TTSText: "last"}
	for _, tc := range []struct {
		name     string
		platform Platform
		want     string
	}{
		{"no destination", nil, "Not attempted — --message, --audio[1-4], --video[1-4], --tts"},
		{"audio", &receiptMediaPlatform{failAudio: true}, "Confirmed — --message, --audio[1]\nUnconfirmed — --audio[2]\nNot attempted — --audio[3-4], --video[1-4], --tts"},
		{"video", &receiptMediaPlatform{}, "Confirmed — --message, --audio[1-4], --video[1]\nFailed — --video[2]\nNot attempted — --video[3-4], --tts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCUJEnv(t)
			var receipt sendReceipt
			err := env.engine.deliverBatch(sendTarget{platform: tc.platform, replyCtx: "fixture"}, q, &receipt)
			require.Error(t, err)
			require.Equal(t, tc.want, receipt.failure(env.engine.i18n, q, err))
		})
	}
}
