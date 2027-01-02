package core

import (
	"fmt"
	"math"
	"strings"
)

// SendRequest has a fixed order: text, images, files, audio, video and TTS.
// Stop on the first error and report positions within each flag, even when
// names repeat. Never echo provider errors, content or host paths to an agent.
type sendReceipt struct {
	attempted int
	confirmed int
}

func (r sendReceipt) failure(i *I18n, q SendRequest, err error) string {
	groups := []struct {
		flag     string
		count    int
		numbered bool
	}{
		{"--message", 0, false}, {"--image", len(q.Images), true}, {"--file", len(q.Files), true},
		{"--audio", len(q.Audios), true}, {"--video", len(q.Videos), true}, {"--tts", 0, false},
	}
	if q.Message != "" {
		groups[0].count = 1
	}
	if strings.TrimSpace(q.TTSText) != "" {
		groups[len(groups)-1].count = 1
	}
	// Ranges keep the receipt bounded even for a large ordinary CLI batch.
	span := func(start, stop int) string {
		var parts []string
		offset := 0
		for _, g := range groups {
			first, last := max(start-offset, 0)+1, min(stop-offset, g.count)
			offset += g.count
			if first > last {
				continue
			}
			switch {
			case !g.numbered:
				parts = append(parts, g.flag)
			case first == last:
				parts = append(parts, fmt.Sprintf("%s[%d]", g.flag, first))
			default:
				parts = append(parts, fmt.Sprintf("%s[%d-%d]", g.flag, first, last))
			}
		}
		return strings.Join(parts, ", ")
	}
	var lines []string
	if r.confirmed > 0 {
		lines = append(lines, i.Tf("send_confirmed", span(0, r.confirmed)))
	}
	if r.attempted > r.confirmed {
		key := MsgKey("send_rejected")
		if IsDeliveryUnknown(err) {
			key = "send_unconfirmed"
		}
		lines = append(lines, i.Tf(key, span(r.confirmed, r.attempted)))
	}
	if remaining := span(r.attempted, math.MaxInt); remaining != "" {
		lines = append(lines, i.Tf("send_not_attempted", remaining))
	}
	return strings.Join(lines, "\n")
}

// Resolve once for the entire batch. Protected requests enter deliverBatch
// directly with the target bound to the active turn.
func (e *Engine) sendRequest(q SendRequest, r *sendReceipt) error {
	attachments := len(q.Images)+len(q.Files)+len(q.Audios)+len(q.Videos) > 0
	workDir := q.WorkDir
	if workDir == "" {
		workDir = q.CWD
	}
	if strings.TrimSpace(workDir) != "" && (q.Message != "" || len(q.Images)+len(q.Files) > 0) {
		dir, use, err := e.resolveSendWorkDir(workDir)
		if err != nil {
			return err
		}
		if use {
			return e.sendInWorkDir(q, dir, r)
		}
	}
	state, p, reply, err := e.resolveOutboundSessionTarget(q.SessionKey, attachments)
	if err != nil {
		return err
	}
	return e.deliverBatch(sendTarget{state: state, platform: p, replyCtx: reply}, q, r)
}

func (e *Engine) deliverBatch(t sendTarget, q SendRequest, r *sendReceipt) error {
	if t.platform == nil {
		return fmt.Errorf("missing delivery target")
	}
	if q.Message != "" || len(q.Images)+len(q.Files) > 0 {
		if err := e.sendResolved(t, q, r); err != nil {
			return err
		}
	}
	if len(q.Audios) > 0 {
		if err := e.sendResolvedAudios(t.platform, t.replyCtx, q.Audios, r); err != nil {
			return err
		}
	}
	if len(q.Videos) > 0 {
		if err := e.sendResolvedVideos(t.platform, t.replyCtx, q.Videos, r); err != nil {
			return err
		}
	}
	if text := strings.TrimSpace(q.TTSText); text != "" {
		r.attempted++
		return e.synthesizeAndSendTTS(t.platform, t.replyCtx, text)
	}
	return nil
}
