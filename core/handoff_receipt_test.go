package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestHandoffAcceptanceNotifiesSourceOnceAndKeepsItsConversation(t *testing.T) {
	f, source, prior := handoffFixture(t)
	confirm := inviteHandoff(t, f, "/handoff b")
	f.pa.clearSent()
	f.command(f.b, f.pb, "b-chat", confirm)
	if strings.Count(strings.Join(f.pa.getSent(), "\n"), "accepted the handoff") != 1 {
		t.Fatal("local source did not receive its acceptance receipt", f.pa.getSent())
	}
	if source.GetAgentSessionID() != "source-thread" || f.b.sessions.GetOrCreateActive(handoffTargetKey) == prior {
		t.Fatal("acceptance changed the source or failed to prepare the target")
	}
	f.command(f.b, f.pb, "b-chat", confirm)
	if strings.Count(strings.Join(f.pa.getSent(), "\n"), "accepted the handoff") != 1 {
		t.Fatal("a duplicate click emitted another source receipt")
	}
}

func TestHandoffReportDistinguishesAcceptedWaitingAndExpired(t *testing.T) {
	f, _, _ := handoffFixture(t)
	h := &sessionHandoff{accepted: true, expires: time.Now().Add(time.Minute)}
	d := &handoffDraft{results: []handoffOutcome{
		{target: handoffTarget{name: "b"}, state: handoffSent, handoff: h},
		{target: handoffTarget{name: "c"}, state: handoffSent, handoff: &sessionHandoff{expires: time.Now().Add(time.Minute)}},
		{target: handoffTarget{name: "d"}, state: handoffSent, handoff: &sessionHandoff{expires: time.Now().Add(-time.Minute)}},
	}}
	text := f.a.handoffReportCard(d, 1).RenderText()
	if d.results[0].state != handoffAccepted || d.results[1].state != handoffSent || d.results[2].state != handoffExpired ||
		!strings.Contains(text, "Accepted: 1; awaiting acceptance: 1; expired: 1") || strings.Contains(text, "Waiting for the recipient to accept") {
		t.Fatal("handoff report kept showing acceptance as invitation delivery", text)
	}
}

type handoffCallbackContext struct {
	liveTestContext
	callback bool
}

type handoffReceiptPlatform struct {
	*handoffCardPlatform
	callbackMessages []string
	callbackCards    []*Card
}

func (p *handoffReceiptPlatform) IsPrivateChat(rc any) bool {
	if context, ok := rc.(handoffCallbackContext); ok {
		return context.private
	}
	return p.liveTestPlatform.IsPrivateChat(rc)
}

func (p *handoffReceiptPlatform) DetachCardFormReply(rc any) any {
	if context, ok := rc.(handoffCallbackContext); ok {
		return context.liveTestContext
	}
	return rc
}

func (p *handoffReceiptPlatform) Reply(ctx context.Context, rc any, text string) error {
	if context, ok := rc.(handoffCallbackContext); ok && context.callback {
		p.callbackMessages = append(p.callbackMessages, text)
		return nil
	}
	return p.handoffCardPlatform.Reply(ctx, rc, text)
}

func (p *handoffReceiptPlatform) ReplyCard(ctx context.Context, rc any, card *Card) error {
	if context, ok := rc.(handoffCallbackContext); ok && context.callback {
		p.callbackCards = append(p.callbackCards, card)
		return nil
	}
	return p.handoffCardPlatform.ReplyCard(ctx, rc, card)
}

func TestHandoffAcceptanceHasAPersistentMessageInsteadOfALongToast(t *testing.T) {
	f := newHandoffCardFixture(t)
	_, prior := handoffCardSetup(t, f)
	p := &handoffReceiptPlatform{handoffCardPlatform: f.pb}
	f.b.platforms = []Platform{p}
	f.b.platformReady[p] = true
	f.command(f.a, f.pa, "a-chat", "/handoff b")
	action := handoffAcceptAction(t, f.pb.inviteCards()[0])
	f.b.ReceiveMessage(p, &Message{SessionKey: handoffTargetKey, Platform: "test", UserID: "admin", Content: strings.TrimPrefix(action, "cmd:"),
		ReplyCtx: handoffCallbackContext{liveTestContext: liveTestContext{handoffTargetKey, true}, callback: true}})
	if len(p.callbackMessages) != 0 || len(p.callbackCards) != 1 || !strings.Contains(strings.Join(f.pb.getSent(), "\n"), "Received the handoff from a") {
		t.Fatal("acceptance was only temporary callback feedback", p.callbackMessages, f.pb.getSent())
	}
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) == prior || f.agent.starts.Load() != 0 {
		t.Fatal("acceptance failed or automatically started work")
	}
}

func TestHandoffBusyAcceptanceKeepsTheRetryableInvitation(t *testing.T) {
	f := newHandoffCardFixture(t)
	_, prior := handoffCardSetup(t, f)
	p := &handoffReceiptPlatform{handoffCardPlatform: f.pb}
	f.b.platforms = []Platform{p}
	f.b.platformReady[p] = true
	f.command(f.a, f.pa, "a-chat", "/handoff b")
	action := handoffAcceptAction(t, f.pb.inviteCards()[0])
	gen, locked := prior.TryLock()
	if !locked {
		t.Fatal("fixture lock")
	}
	f.b.ReceiveMessage(p, &Message{SessionKey: handoffTargetKey, Platform: "test", UserID: "admin", Content: strings.TrimPrefix(action, "cmd:"),
		ReplyCtx: handoffCallbackContext{liveTestContext: liveTestContext{handoffTargetKey, true}, callback: true}})
	prior.UnlockWithoutUpdate(gen)
	if len(p.callbackCards) != 0 || len(p.callbackMessages) != 1 {
		t.Fatal("busy rejection removed the retryable consent button")
	}
	f.b.ReceiveMessage(p, &Message{SessionKey: handoffTargetKey, Platform: "test", UserID: "admin", Content: strings.TrimPrefix(action, "cmd:"),
		ReplyCtx: handoffCallbackContext{liveTestContext: liveTestContext{handoffTargetKey, true}, callback: true}})
	if len(p.callbackCards) != 1 || f.b.sessions.GetOrCreateActive(handoffTargetKey) == prior {
		t.Fatal("same invitation could not be accepted after the busy state ended")
	}
}
