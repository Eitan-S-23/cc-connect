package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/stretchr/testify/require"
)

// Use the real SQLite store with a manual clock (only due dates are advanced).
// No pollers or live connections run while a send is deliberately interrupted.
type deliveryFixture struct {
	rm      *RelayManager
	e       *Engine
	p       *liveTestPlatform
	id, dir string
	t       *testing.T
}

func newDeliveryFixture(t *testing.T, body string) *deliveryFixture {
	t.Helper()
	f := &deliveryFixture{t: t, dir: t.TempDir(), rm: NewRelayManager(""), p: &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	store, err := relaytask.Open(f.dir)
	require.NoError(t, err)
	f.rm.tasks = store
	f.rm.taskCtx = context.Background()
	f.e = NewEngine("b", &stubAgent{}, []Platform{f.p}, "", LangEnglish)
	f.e.SetAdminFrom("admin")
	f.e.SetRelayManager(f.rm)
	f.e.platformReady[f.p] = true
	f.rm.RegisterEngine("b", f.e)
	t.Cleanup(func() { f.e.cancel(); _ = f.rm.tasks.Close() })
	v, err := store.Allocate(relaytask.Request{SourceProject: "a", TargetNode: store.Node, TargetProject: "b", Generation: "test"}, relaytask.Route{Project: "a", Platform: "test", User: "admin", Session: "test:a:admin"}, 0)
	require.NoError(t, err)
	f.id = v.ID
	f.change(func(t *relaytask.Task) {
		t.DispatchStarted = true
		t.Attempts = 1
		t.SourceReceived = true
		t.SourceChat = "delivered"
		t.TargetRoute = relaytask.Route{Project: "b", Platform: "test", User: "admin", Session: "test:b:admin"}
		t.TargetChat = "failed"
	})
	require.NoError(t, store.Finish(v.ID, "completed", body, "", false))
	return f
}

func (f *deliveryFixture) change(fn func(*relaytask.Task)) {
	f.t.Helper()
	require.NoError(f.t, f.rm.tasks.Update(f.id, func(t *relaytask.Task) error { fn(t); return nil }))
}

func (f *deliveryFixture) read() *relaytask.Task {
	f.t.Helper()
	v, err := f.rm.tasks.Get(f.id)
	require.NoError(f.t, err)
	return v
}

func (f *deliveryFixture) restart() {
	f.t.Helper()
	require.NoError(f.t, f.rm.tasks.Close())
	store, err := relaytask.Open(f.dir)
	require.NoError(f.t, err)
	f.rm.tasks = store
}

func (f *deliveryFixture) action(user, session, action, rev string) (*Card, error) {
	msg := &Message{Platform: "test", UserID: user, SessionKey: session, ReplyCtx: liveTestContext{key: session, private: true}}
	return f.e.manageDelivery(f.p, msg, []string{"delivery", f.id, "target", action, rev})
}

func TestRelayThirdPartFailureResumesFromDurableReceipt(t *testing.T) {
	body := strings.Repeat("a", 4000) + strings.Repeat("b", 4000) + strings.Repeat("c", 900)
	f := newDeliveryFixture(t, body)
	var deadlines []time.Time
	f.p.beforeSend = func(ctx context.Context) error {
		when, ok := ctx.Deadline()
		require.True(t, ok)
		require.Greater(t, time.Until(when), 20*time.Second)
		deadlines = append(deadlines, when)
		if len(deadlines) == 3 {
			return errors.New("third part rejected")
		}
		return nil
	}
	f.rm.deliverTasks()
	v := f.read()
	require.Equal(t, "failed", v.TargetChat)
	require.Len(t, v.TargetDelivery.Receipts, 2)
	require.True(t, deadlines[2].After(deadlines[0]))
	f.restart()
	f.change(func(v *relaytask.Task) { v.TargetRetryAt = time.Time{} })
	f.rm.deliverTasks()
	v = f.read()
	require.Equal(t, "delivered", v.TargetChat)
	require.Equal(t, 1, v.Attempts)
	require.Len(t, v.TargetDelivery.Receipts, 3)
	require.Equal(t, body, strings.Join(f.p.getSent(), ""))
	require.Len(t, deadlines, 4)
}

func TestRelayInterruptedWriteRequiresRouteOwnerConfirmation(t *testing.T) {
	for _, kind := range []string{"timeout", "crash", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			f := newDeliveryFixture(t, "saved answer")
			if kind == "timeout" {
				f.p.beforeSend = func(context.Context) error { return context.DeadlineExceeded }
				f.rm.deliverTasks()
				f.p.beforeSend = nil
			} else {
				f.change(func(v *relaytask.Task) {
					if kind == "legacy" {
						v.DeliveryVersion = 0
						v.TargetAttempts = 39
						return
					}
					v.TargetChat = "sending"
					v.TargetDelivery.InFlight = true
				})
			}
			f.restart()
			for range 5 {
				f.rm.deliverTasks()
			}
			require.Equal(t, "paused", f.read().TargetChat)
			require.Len(t, f.p.getSent(), 1)
			require.NotContains(t, f.p.getSent()[0], "saved answer")
			_, err := f.action("other", "test:b:admin", "view", "1")
			require.Error(t, err)
			_, err = f.action("admin", "test:other:admin", "retry", "1")
			require.Error(t, err)
			card, err := f.action("admin", "test:b:admin", "view", "1")
			require.NoError(t, err)
			require.Contains(t, card.RenderText(), "saved answer")
			rev := "1"
			if kind == "timeout" {
				rev = "0"
			}
			_, err = f.action("admin", "test:b:admin", "retry", rev)
			require.NoError(t, err)
			require.Equal(t, "paused", f.read().TargetChat)
			_, err = f.action("admin", "test:b:admin", "confirm", rev)
			require.NoError(t, err)
			_, err = f.action("admin", "test:b:admin", "confirm", rev)
			require.Error(t, err)
			f.rm.deliverTasks()
			require.Equal(t, "delivered", f.read().TargetChat)
			require.Equal(t, 1, f.read().Attempts)
			require.Len(t, f.p.getSent(), 2)
			require.Equal(t, "saved answer", f.p.getSent()[1])
		})
	}
}

func TestRelayStopRedeliveryWinsAgainstLateCallback(t *testing.T) {
	f := newDeliveryFixture(t, strings.Repeat("answer", 900))
	f.p.beforeSend = func(context.Context) error {
		_, err := f.action("admin", "test:b:admin", "stop", "0")
		require.NoError(t, err)
		return errors.New("late send failure")
	}
	f.rm.deliverTasks()
	f.restart()
	f.rm.deliverTasks()
	require.Equal(t, "suppressed", f.read().TargetChat)
	require.Equal(t, "completed", f.read().State)
	require.Equal(t, 1, f.read().TargetAttempts)
	require.Equal(t, 1, f.read().Attempts)
	require.Empty(t, f.p.getSent())
}

func TestRelayRetryCapAndSuppressedSource(t *testing.T) {
	f := newDeliveryFixture(t, "answer")
	f.change(func(t *relaytask.Task) { t.SourceChat = "suppressed" })
	f.p.fail = true
	for range 4 {
		f.change(func(t *relaytask.Task) { t.TargetRetryAt = time.Time{} })
		f.rm.deliverTasks()
	}
	f.p.fail = false
	for range 6 {
		f.rm.deliverTasks()
	}
	require.Equal(t, 4, f.read().TargetAttempts)
	require.Equal(t, "paused", f.read().TargetChat)
	require.Equal(t, "suppressed", f.read().SourceChat)
	require.Equal(t, 0, f.read().SourceAttempts)
	require.Len(t, f.p.getSent(), 1)
}

func TestRelayLongResultAttachmentRetryDoesNotReplaySummary(t *testing.T) {
	body := strings.Repeat("正文\n", 11253) + "end"
	f := newDeliveryFixture(t, body)
	sender := &relayAttachmentPlatform{liveTestPlatform: f.p, failName: resultMarkdown(body).FileName}
	f.e.platforms = []Platform{sender}
	f.e.platformReady[sender] = true
	f.rm.deliverTasks()
	require.Equal(t, "failed", f.read().TargetChat)
	require.Len(t, f.p.getSent(), 1)
	require.Len(t, f.read().TargetDelivery.Receipts, 1)
	f.restart()
	f.change(func(t *relaytask.Task) { t.TargetRetryAt = time.Time{} })
	f.rm.deliverTasks()
	require.Equal(t, "delivered", f.read().TargetChat)
	require.Len(t, f.p.getSent(), 1)
	require.Len(t, sender.files, 1)
	require.Equal(t, body, string(sender.files[0].Data))
	require.Equal(t, body, f.read().Text)
}

type resultRichSink struct {
	*stubRichCardSilentPlatform
	files []FileAttachment
}

func (p *resultRichSink) SendFile(_ context.Context, _ any, f FileAttachment) error {
	p.files = append(p.files, f)
	return nil
}
func TestLongRichReplyKeepsExactMarkdownAndBoundsEveryPreview(t *testing.T) {
	body := "```go\n" + strings.Repeat("界", 37508) + "\n```"
	require.Len(t, body, 112534)
	for _, mode := range []string{"rich", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			p := &resultRichSink{stubRichCardSilentPlatform: &stubRichCardSilentPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
			defer e.cancel()
			e.SetDisplayConfig(DisplayCfg{Mode: "full", CardMode: mode, ToolMessages: true})
			session := e.sessions.GetOrCreateActive("test:owner")
			agent := newControllableSession("rich")
			state := &interactiveState{agentSession: agent, platform: p, replyCtx: "test"}
			e.interactiveStates["test:owner"] = state
			agent.events <- Event{Type: EventText, Content: body}
			agent.events <- Event{Type: EventResult, Content: body, Done: true}
			e.processInteractiveEvents(state, session, e.sessions, "test:owner", "first", time.Now(), nil, nil, state.replyCtx, 0)
			require.Len(t, p.files, 1)
			require.Equal(t, body, string(p.files[0].Data))
			require.Equal(t, body, session.GetHistory(1)[0].Content)
			starts, streams, updates, _ := p.snapshot()
			for _, part := range append(append(append(starts, streams...), updates...), p.getSent()...) {
				require.Less(t, len(part), 28000)
			}
			e.SetMaxAttachmentSize(10)
			require.False(t, e.canSendResultFile(p, int64(len(body))))
		})
	}
}
