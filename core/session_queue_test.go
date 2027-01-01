package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rivo/uniseg"
	"github.com/stretchr/testify/require"
)

type queueTestPlatform struct {
	*stubPlatformEngine
	cards chan *Card
}

func (*queueTestPlatform) SupportsCardForms() bool { return true }
func (*queueTestPlatform) QueueReplyContext(key, actor, message string) (any, error) {
	return message, nil
}
func (p *queueTestPlatform) ReplyCard(_ context.Context, _ any, c *Card) error {
	p.cards <- c
	return nil
}
func (p *queueTestPlatform) SendCard(_ context.Context, _ any, c *Card) error {
	p.cards <- c
	return nil
}

func testQueueItem(n int) queueItem {
	id := fmt.Sprint(n)
	return queueItem{queueScope: queueScope{"test", "test:user", "test:user", "s1", "user"}, ID: id, Revision: queueToken(), Message: "msg" + id, Prompt: "task " + id, Total: 1}
}

func TestSessionQueueNarrowScreenButtons(t *testing.T) {
	// 并排的两个按钮各占半宽，约容纳 5 个汉字；独占一行时按 320 宽的屏幕约容纳 28 个显示单元。
	const halfWidth, fullWidth = 10, 28
	for _, lang := range []Language{LangChinese, LangTraditionalChinese, LangEnglish, LangJapanese, LangSpanish} {
		t.Run(string(lang), func(t *testing.T) {
			e := &Engine{i18n: NewI18n(lang), maxQueuedMessages: defaultMaxQueuedMessages}
			items := []queueItem{testQueueItem(1), testQueueItem(2), testQueueItem(3)}
			fit := func(view string, row []CardButton) int {
				t.Helper()
				require.LessOrEqual(t, len(row), 2, view)
				for _, btn := range row {
					width := uniseg.StringWidth(btn.Text)
					require.LessOrEqual(t, width, fullWidth, "%s: %q", view, btn.Text)
					if len(row) == 2 {
						require.LessOrEqual(t, width, halfWidth, "%s: %q needs a full row", view, btn.Text)
					}
				}
				return len(row)
			}
			// check 返回卡片的按钮总数；表单按钮由平台每行排两个，StackButtons 时每行一个。
			check := func(view string, card *Card) int {
				t.Helper()
				count := 0
				for _, elem := range card.Elements {
					switch el := elem.(type) {
					case CardActions:
						require.Equal(t, CardActionLayoutEqualColumns, el.Layout, view)
						count += fit(view, el.Buttons)
					case CardForm:
						per := 2
						if el.StackButtons {
							per = 1
						}
						buttons := append(append([]CardButton{el.Submit}, el.ExtraSubmits...), el.Cancel)
						for len(buttons) > 0 {
							n := min(per, len(buttons))
							count += fit(view, buttons[:n])
							buttons = buttons[n:]
						}
					}
				}
				require.Positive(t, count, view)
				return count
			}
			// A middle task exposes all four movement actions.
			require.Equal(t, 19, check("middle", e.queueCard(items, items[1].ID, "", "")))
			require.Equal(t, 7, check("admission", e.queueAdmission(items[1], 2)))
			check("first", e.queueCard(items, items[0].ID, "", qSaved))
			check("last", e.queueCard(items, items[2].ID, "", ""))
			check("single", e.queueCard(items[:1], items[0].ID, "", ""))
			check("no match", e.queueCard(items, "", "no such task", ""))
			states := map[string]func(*queueItem){
				"stopping":  func(v *queueItem) { v.Claim, v.Paused = "run", true },
				"steer":     func(v *queueItem) { v.Claim = "steer" },
				"paused":    func(v *queueItem) { v.Paused = true },
				"editing":   func(v *queueItem) { v.EditingUntil = time.Now().Add(time.Minute) },
				"uncertain": func(v *queueItem) { v.Uncertain = true },
				"scheduled": func(v *queueItem) { v.Due, v.Interval = time.Now().Add(time.Hour), 5*time.Minute },
				"media":     func(v *queueItem) { v.Files = []FileAttachment{{FileName: "a.txt"}} },
			}
			for view, set := range states {
				changed := append([]queueItem(nil), items...)
				set(&changed[1])
				check(view, e.queueCard(changed, changed[1].ID, "", ""))
				want := 7
				if view == "media" {
					// 带附件条目额外内嵌随附文字表单（保存/取消），并放开“转为 /ps”。
					want = 9
				}
				require.Equal(t, want, check(view+" admission", e.queueAdmission(changed[1], 2)))
			}
			for _, warn := range []MsgKey{qDeleteWarn, qRetryWarn, qSteerWarn} {
				check(string(warn), e.queueConfirm(warn, "remove "+items[1].ref(), items[1].ID))
			}
			check(string(qClearWarn), e.queueConfirm(qClearWarn, "clearok "+queueStamp(items), ""))
			check("search", e.queueForm(qSearch, queueToken(), "filter", "", []CardFormField{{Name: "keyword", Label: e.i18n.T(qSearch), MaxLength: 120}}))
			check("count", e.queueCountCard(items[1]))
			check("notifications", e.queueNotificationCard(items[1]))
			check("time", e.queueTimeCard(items[1]))
			check("move", e.queueMoveCard(items, 1))
			check("move single", e.queueMoveCard(items[:1], 0))
			check("edit", e.editQueueCard(items[1], 0))
			long := items[1]
			long.Prompt = strings.Repeat("长", 2000)
			require.Equal(t, 3, check("edit sections", e.editQueueCard(long, 1)))
			items[1].Claim = "run"
			require.Equal(t, 11, check("running", e.queueCard(items, items[1].ID, "", "")))
		})
	}
}

func TestSessionQueueBoundsTimeAndMovement(t *testing.T) {
	var q sessionQueue
	require.Equal(t, 100, defaultMaxQueuedMessages)
	for i := 1; i <= 100; i++ {
		item := testQueueItem(i)
		item.Total = 999
		pos, err := q.add(item, 100)
		require.Empty(t, err)
		require.Equal(t, i, pos)
	}
	_, err := q.add(testQueueItem(101), 100)
	require.Equal(t, MsgQueueFull, err)
	v := q.items[85]
	to, ok := queuePosition(q.items, 85, map[string]string{"pos": "3"})
	require.True(t, ok)
	require.Equal(t, 2, to)
	to, ok = queuePosition(q.items, 85, map[string]string{"target": "3", "side": "before"})
	require.True(t, ok)
	require.Equal(t, 2, to)
	to, ok = queuePosition(q.items, 2, map[string]string{"target": "86", "side": "after"})
	require.True(t, ok)
	require.Equal(t, 85, to)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, queueZone)
	require.True(t, applyQueueSettings(&v, "schedule", map[string]string{"at": "2026-01-01 10:30", "delay": "idle"}, now))
	require.False(t, v.ready(now))
	require.True(t, v.ready(now.Add(30*time.Minute)))
	require.False(t, applyQueueSettings(&v, "schedule", map[string]string{"at": "2025-01-01 11:00"}, now))
	for _, s := range []string{"0", "-1", "1000", "abc", "1.2", ""} {
		require.False(t, applyQueueSettings(&v, "times", map[string]string{"count": s, "failure": "pause"}, now))
	}
	require.True(t, applyQueueSettings(&v, "times", map[string]string{"count": "999", "interval": "5m", "failure": "pause"}, now))
	require.Equal(t, 999, v.Total)
	require.Equal(t, 5*time.Minute, v.Interval)
	q.items[0].Due = time.Now().Add(time.Hour)
	q.items[1].Paused = true
	require.Equal(t, "3", q.candidates(time.Now())[0].ID)
}

func TestSessionQueueSchedulePicker(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, queueZone)
	want := now.Add(90 * time.Minute)
	for _, at := range []string{
		"2026-12-24 09:30 +0800", "2026-12-24 09:30:00 +0800",
		"2026-12-23 20:30 -0500", "2026-12-24 01:30 +00:00",
		"2026-12-24 09:30", "2026-12-24 09:30:00",
	} {
		v := testQueueItem(1)
		require.True(t, applyQueueSettings(&v, "schedule", map[string]string{"at": at, "delay": "10m"}, now), at)
		require.Equal(t, want, v.Due, at)
		require.False(t, v.ready(want.Add(-time.Second)))
		require.True(t, v.ready(want))
	}
	v := testQueueItem(1)
	v.Due = want
	for _, at := range []string{"2026-12-24 08:00 +0800", "2026-12-24 09:30 +1000", "2026-12-24 09:30 bad", "2026-12-32 09:30 +0800"} {
		require.False(t, applyQueueSettings(&v, "schedule", map[string]string{"at": at, "delay": "30m"}, now), at)
		require.Equal(t, want, v.Due)
	}
	for delay, d := range map[string]time.Duration{"10m": 10 * time.Minute, "30m": 30 * time.Minute} {
		require.True(t, applyQueueSettings(&v, "schedule", map[string]string{"at": "", "delay": delay}, now))
		require.Equal(t, now.Add(d), v.Due)
	}
}

func TestSessionQueueRestartAndAmbiguity(t *testing.T) {
	dir := t.TempDir()
	open := func() *Engine {
		e := newTestEngine()
		e.SetDataDir(dir)
		require.NoError(t, e.loadSessionQueue())
		return e
	}
	e := open()
	v := testQueueItem(1)
	v.Total = 3
	v.Files = []FileAttachment{{FileName: "a", Data: []byte("body")}}
	_, reason := e.queue.add(v, 1)
	require.Empty(t, reason)
	ok, err := e.queue.claim(v, "run")
	require.True(t, ok)
	require.NoError(t, err)
	require.NoError(t, e.queue.finish(v.ID, queueFailed))
	reloaded := open()
	row := reloaded.queue.view(v.queueScope)[0]
	require.Equal(t, 1, row.Done)
	require.Equal(t, 1, row.Failed)
	require.True(t, row.Paused)
	require.Equal(t, v.Files, row.Files)
	_, reason = reloaded.queueAction(v.queueScope, []queueItem{row}, strings.Fields("resume "+row.ref()), &CardFormSubmission{})
	require.Empty(t, reason)
	row = reloaded.queue.view(v.queueScope)[0]
	ok, err = reloaded.queue.claim(row, "run")
	require.NoError(t, err)
	require.True(t, ok)
	restored := open()
	held := restored.queue.view(v.queueScope)[0]
	require.True(t, held.Uncertain)
	require.False(t, held.ready(time.Now()))
	_, reason = restored.queueAction(v.queueScope, []queueItem{held}, strings.Fields("resume "+held.ref()), &CardFormSubmission{})
	require.Equal(t, qUnknown, reason)
	restored.recallQueueItem(v.Platform, v.Message)
	require.Empty(t, open().queue.view(v.queueScope))
}

func TestSessionQueueAtomicAndScoped(t *testing.T) {
	e := newTestEngine()
	a, b, c := testQueueItem(1), testQueueItem(2), testQueueItem(3)
	b.Actor = "other"
	e.queue.items = []queueItem{a, b, c}
	before := e.queue.view(a.queueScope)
	require.Len(t, before, 2)
	_, reason := e.queueAction(a.queueScope, before, strings.Fields("pause "+b.ref()), &CardFormSubmission{})
	require.Equal(t, qStale, reason)
	require.Empty(t, e.queue.change(a.queueScope, before, []queueItem{c, a}))
	require.Equal(t, []queueItem{c, b, a}, e.queue.items)
	require.Equal(t, qStale, e.queue.change(a.queueScope, before, nil))
	e.queue.path = filepath.Join(t.TempDir(), "queue.json")
	var wg sync.WaitGroup
	wins := make(chan bool, 20)
	for n := 0; n < 20; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := e.queue.claim(c, "run")
			if err != nil {
				t.Error(err)
			}
			if ok {
				wins <- true
			}
		}()
	}
	wg.Wait()
	require.Len(t, wins, 1)
	require.NoError(t, e.queue.finish(c.ID, queueSucceeded))
	require.Equal(t, []queueItem{b, a}, e.queue.items)
	e.queue.path = filepath.Join(e.queue.path, "child")
	require.Equal(t, qWriteError, e.queue.change(a.queueScope, []queueItem{a}, nil))
	require.Equal(t, []queueItem{b, a}, e.queue.items)
}

func TestSessionQueueEditHoldLongInputAndSearch(t *testing.T) {
	e := newTestEngine()
	v := testQueueItem(1)
	v.Prompt = strings.Repeat("文", 905) + "needle"
	v.Total = 42
	e.queue.items = []queueItem{v, testQueueItem(2)}
	run := func(op string, f *CardFormSubmission) (*Card, MsgKey) {
		return e.queueAction(v.queueScope, e.queue.view(v.queueScope), strings.Fields(op), f)
	}
	card, reason := run("filter", &CardFormSubmission{Values: map[string]string{"keyword": "NeEdLe"}})
	require.Empty(t, reason)
	require.Len(t, card.Elements[0].(CardSelect).Options, 1)
	edit, reason := run("edit "+v.ref(), &CardFormSubmission{})
	require.Empty(t, reason)
	form := edit.Elements[len(edit.Elements)-1].(CardForm)
	require.True(t, form.StackButtons, "save and keep editing needs a full row")
	require.Len(t, form.ExtraSubmits, 1)
	require.Equal(t, "2", e.queue.candidates(time.Now())[0].ID)
	held := e.queue.items[0]
	f := &CardFormSubmission{ID: held.Revision, Values: map[string]string{"prompt": "updated"}}
	_, reason = run("save "+held.ref()+" 1", f)
	require.Empty(t, reason)
	require.Equal(t, strings.Repeat("文", 900)+"updated", e.queue.items[0].Prompt)
	require.Equal(t, 42, e.queue.items[0].Total)
	_, reason = run("save "+held.ref()+" 1", f)
	require.Equal(t, qStale, reason)
}

func TestSessionQueueCardStopPausesOnlySender(t *testing.T) {
	e := newTestEngine()
	a, b := testQueueItem(1), testQueueItem(2)
	a.Conversation = e.sessions.GetOrCreateActive(a.Session).ID
	b.Conversation, b.Actor = a.Conversation, "other"
	e.queue.items = []queueItem{a, b}
	e.handleAuthenticatedCardNav("act:/stop", a.Session, a.Actor)
	require.True(t, e.queue.view(a.queueScope)[0].Paused)
	require.False(t, e.queue.view(b.queueScope)[0].Paused)
}

func TestSessionQueueClaimRecheckedBeforeSend(t *testing.T) {
	for _, action := range []string{"stop", "switch", "recall", "unlock"} {
		t.Run(action, func(t *testing.T) {
			e := newTestEngine()
			v := testQueueItem(1)
			s := e.sessions.GetOrCreateActive(v.Session)
			v.Conversation = s.ID
			e.queue.items = []queueItem{v}
			gen, ok := s.TryLock()
			require.True(t, ok)
			defer s.Unlock(gen)
			ok, err := e.queue.claim(v, "run")
			require.NoError(t, err)
			require.True(t, ok)
			msg := v.message(nil)
			require.True(t, e.queueDispatchAllowed(msg, s, e.sessions, gen))
			switch action {
			case "stop":
				e.pauseQueueForStop(v.Session, v.Actor)
			case "switch":
				e.sessions.NewSession(v.Session, "other")
			case "recall":
				e.recallQueueItem(v.Platform, v.Message)
			case "unlock":
				s.ForceUnlock()
			}
			require.False(t, e.queueDispatchAllowed(msg, s, e.sessions, gen))
			require.NoError(t, e.queue.finish(v.ID, msg.queueReceipt.result.Load()))
			items := e.queue.view(v.queueScope)
			if action == "recall" {
				require.Empty(t, items)
			} else {
				require.Len(t, items, 1)
				require.True(t, items[0].Paused)
				require.False(t, items[0].Uncertain)
				require.Zero(t, items[0].Done)
			}
		})
	}
}

func TestSessionQueueChangedWorkDirDoesNotBlockQueue(t *testing.T) {
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}}
	e := newTestEngine()
	e.markPlatformReady(p)
	a, b := testQueueItem(1), testQueueItem(2)
	a.Conversation = e.sessions.GetOrCreateActive(a.Session).ID
	b.Conversation, a.Agent, b.Agent = a.Conversation, e.agent.Name(), e.agent.Name()
	a.WorkDir = "previous-directory"
	e.queue.items = []queueItem{a, b}
	e.tryQueueTurn(a)
	require.True(t, e.queue.view(a.queueScope)[0].Paused)
	require.Equal(t, b.ID, e.queue.candidates(time.Now())[0].ID)
}

func TestSessionQueueWakeAfterRestartRespectsConversation(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "sessions.json")
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}, cards: make(chan *Card, 3)}
	as := newCUJAgentSession()
	newEngine := func() *Engine {
		e := NewEngine("restart", &controllableAgent{nextSession: as}, []Platform{p}, store, LangEnglish)
		e.SetDataDir(dir)
		return e
	}
	e := newEngine()
	require.NoError(t, e.loadSessionQueue())
	s := e.sessions.GetOrCreateActive("test:user")
	v := testQueueItem(1)
	v.Conversation, v.Agent = s.ID, e.agent.Name()
	v.WorkDir = e.commandWorkDir(e.agent, v.message(nil))
	v.Total, v.Done, v.CreatedMS = 3, 2, 100
	_, reason := e.queue.add(v, 100)
	require.Empty(t, reason)
	other := testQueueItem(2)
	other.Conversation, other.Agent, other.WorkDir = "unrelated", v.Agent, v.WorkDir
	_, reason = e.queue.add(other, 100)
	require.Empty(t, reason)
	require.NoError(t, e.Stop())
	e = newEngine()
	require.NoError(t, e.Start())
	t.Cleanup(func() { _ = e.Stop() })
	require.Eventually(t, func() bool { return len(e.queue.view(v.queueScope)) == 0 }, 5*time.Second, 10*time.Millisecond)
	require.Len(t, e.queue.view(other.queueScope), 1)
	as.mu.Lock()
	got := append([]string(nil), as.sentPrompts...)
	as.mu.Unlock()
	require.Len(t, got, 1)
	require.Contains(t, got[0], v.Prompt)
}

type queueSteerSession struct {
	*cujAgentSession
	err    error
	calls  int
	prompt string
}

func (s *queueSteerSession) SteerUserInput(prompt string) (bool, error) {
	s.calls++
	s.prompt = prompt
	return s.err == nil, s.err
}
func TestSessionQueueSteerOnce(t *testing.T) {
	for _, fail := range []bool{false, true} {
		e := newTestEngine()
		v := testQueueItem(1)
		v.Total = 999
		sess := e.sessions.GetOrCreateActive(v.Session)
		v.Conversation = sess.ID
		gen, ok := sess.TryLock()
		require.True(t, ok)
		as := &queueSteerSession{cujAgentSession: newCUJAgentSession()}
		if fail {
			as.err = errors.New("uncertain")
		}
		e.interactiveStates[v.Key] = &interactiveState{currentMessageID: "active", currentUserID: v.Actor, agentSession: as, busySession: sess}
		e.queue.items = []queueItem{v}
		confirm, reason := e.queueSteer(v, []string{"ps"})
		require.Empty(t, reason)
		args := strings.Fields(confirm.Elements[1].(CardActions).Buttons[0].Value)[1:]
		// A repeat reuses the original message ID, but not the lock generation.
		sess.Unlock(gen)
		gen, ok = sess.TryLock()
		require.True(t, ok)
		_, reason = e.queueSteer(v, args)
		require.Equal(t, qStale, reason)
		require.Zero(t, as.calls)
		confirm, reason = e.queueSteer(v, []string{"ps"})
		require.Empty(t, reason)
		args = strings.Fields(confirm.Elements[1].(CardActions).Buttons[0].Value)[1:]
		_, reason = e.queueSteer(v, args)
		require.Empty(t, reason)
		_, reason = e.queueSteer(v, args)
		require.Equal(t, qStale, reason)
		require.Equal(t, 1, as.calls)
		if fail {
			require.True(t, e.queue.items[0].Uncertain)
		} else {
			require.Empty(t, e.queue.items)
		}
		sess.Unlock(gen)
	}
}

func TestSessionQueueAttachmentCaptionForm(t *testing.T) {
	e := newTestEngine()
	v := testQueueItem(1)
	v.Files = []FileAttachment{{FileName: "a.txt", Data: []byte("body")}}
	e.queue.items = []queueItem{v}

	admission := e.queueAdmission(v, 1)
	var form CardForm
	found := false
	for _, el := range admission.Elements {
		if f, ok := el.(CardForm); ok {
			form, found = f, true
		}
	}
	require.True(t, found, "带附件的入队卡片必须内嵌随附文字表单")
	require.Equal(t, v.Revision, form.ID)
	require.Len(t, form.Fields, 1)
	require.Equal(t, "prompt", form.Fields[0].Name)
	require.True(t, form.Fields[0].Multiline)
	require.Equal(t, "cmd:/queue prompt "+v.ref(), form.Submit.Value)
	require.Equal(t, "cmd:/queue show "+v.ID, form.Cancel.Value)
	notes := 0
	for _, el := range admission.Elements {
		if n, ok := el.(CardNote); ok {
			notes++
			if notes == 2 {
				require.Equal(t, e.i18n.T(qAttachQueued), n.Text)
			}
		}
	}
	require.GreaterOrEqual(t, notes, 2)

	run := func(op string, f *CardFormSubmission) (*Card, MsgKey) {
		return e.queueAction(v.queueScope, e.queue.view(v.queueScope), strings.Fields(op), f)
	}
	// 带附件的条目允许留空随附文字。
	card, reason := run("prompt "+v.ref(), &CardFormSubmission{ID: v.Revision, Values: map[string]string{"prompt": "  "}})
	require.Empty(t, reason)
	require.NotNil(t, card)
	require.Empty(t, e.queue.items[0].Prompt)
	updated := e.queue.items[0]
	require.NotEqual(t, v.Revision, updated.Revision)

	// 旧 Revision 的卡片已失效。
	_, reason = run("prompt "+v.ref(), &CardFormSubmission{ID: v.Revision, Values: map[string]string{"prompt": "late"}})
	require.Equal(t, qStale, reason)
	_, reason = run("prompt "+updated.ref(), &CardFormSubmission{ID: "wrong", Values: map[string]string{"prompt": "x"}})
	require.Equal(t, MsgNativeFormInvalid, reason)
	_, reason = run("prompt "+updated.ref(), &CardFormSubmission{ID: updated.Revision, Values: map[string]string{"prompt": strings.Repeat("长", 1001)}})
	require.Equal(t, MsgNativeFormInvalid, reason)
	_, reason = run("prompt "+updated.ref(), &CardFormSubmission{ID: updated.Revision, Values: map[string]string{"prompt": "see ccx1.invite"}})
	require.Equal(t, MsgNativeFormInvalid, reason)
	e.SetBannedWords([]string{"spam"})
	_, reason = run("prompt "+updated.ref(), &CardFormSubmission{ID: updated.Revision, Values: map[string]string{"prompt": "spam here"}})
	require.Equal(t, MsgBannedWordBlocked, reason)
	e.SetBannedWords(nil)
	_, reason = run("prompt "+updated.ref(), &CardFormSubmission{ID: updated.Revision, Values: map[string]string{"prompt": "随附说明"}})
	require.Empty(t, reason)
	require.Equal(t, "随附说明", e.queue.items[0].Prompt)
	require.Contains(t, e.queueAdmission(e.queue.items[0], 1).Elements[0].(CardNote).Text, "随附说明")

	// 无附件的纯文本条目仍走编辑流程，不接受随附文字提交。
	plain := testQueueItem(2)
	e.queue.items = append(e.queue.items, plain)
	_, reason = e.queueAction(plain.queueScope, e.queue.view(plain.queueScope), strings.Fields("prompt "+plain.ref()), &CardFormSubmission{ID: plain.Revision, Values: map[string]string{"prompt": "x"}})
	require.Equal(t, qStale, reason)
}

type queueAttachSteerSession struct {
	*queueSteerSession
	attachCalls int
	lastPrompt  string
	lastID      string
	lastImages  []ImageAttachment
	lastFiles   []FileAttachment
}

func (s *queueAttachSteerSession) SteerUserInputWithAttachments(prompt, messageID string, images []ImageAttachment, files []FileAttachment) (bool, error) {
	s.attachCalls++
	s.lastPrompt, s.lastID, s.lastImages, s.lastFiles = prompt, messageID, images, files
	return s.err == nil, s.err
}

func TestSessionQueueSteerAttachmentsNative(t *testing.T) {
	e := newTestEngine()
	v := testQueueItem(1)
	v.Images = []ImageAttachment{{MimeType: "image/png", Data: []byte("png")}}
	v.Files = []FileAttachment{{FileName: "a.txt", Data: []byte("body")}}
	sess := e.sessions.GetOrCreateActive(v.Session)
	v.Conversation = sess.ID
	gen, ok := sess.TryLock()
	require.True(t, ok)
	defer sess.Unlock(gen)
	as := &queueAttachSteerSession{queueSteerSession: &queueSteerSession{cujAgentSession: newCUJAgentSession()}}
	e.interactiveStates[v.Key] = &interactiveState{currentMessageID: "active", currentUserID: v.Actor, agentSession: as, busySession: sess}
	e.queue.items = []queueItem{v}
	confirm, reason := e.queueSteer(v, []string{"ps"})
	require.Empty(t, reason)
	args := strings.Fields(confirm.Elements[1].(CardActions).Buttons[0].Value)[1:]
	_, reason = e.queueSteer(v, args)
	require.Empty(t, reason)
	require.Equal(t, 1, as.attachCalls)
	require.Zero(t, as.calls, "原生附件通道不应退化为纯文本")
	require.Equal(t, v.Message, as.lastID)
	require.Equal(t, v.Prompt, as.lastPrompt)
	require.Len(t, as.lastImages, 1)
	require.Len(t, as.lastFiles, 1)
	require.Empty(t, e.queue.items)
}

func TestSessionQueueSteerAttachmentsFallbackSavesPaths(t *testing.T) {
	dir := t.TempDir()
	e := NewEngine("test", &stubWorkDirAgent{workDir: dir}, []Platform{&stubPlatformEngine{n: "test"}}, "", LangEnglish)
	v := testQueueItem(1)
	v.Prompt = "" // 仅附件也允许转为 /ps
	v.Files = []FileAttachment{{FileName: "a.txt", Data: []byte("body")}}
	v.Images = []ImageAttachment{{MimeType: "image/png", Data: []byte("png")}}
	sess := e.sessions.GetOrCreateActive(v.Session)
	v.Conversation = sess.ID
	v.WorkDir = e.commandWorkDir(e.agent, v.message(nil))
	gen, ok := sess.TryLock()
	require.True(t, ok)
	defer sess.Unlock(gen)
	as := &queueSteerSession{cujAgentSession: newCUJAgentSession()}
	e.interactiveStates[v.Key] = &interactiveState{currentMessageID: "active", currentUserID: v.Actor, agentSession: as, busySession: sess}
	e.queue.items = []queueItem{v}
	confirm, reason := e.queueSteer(v, []string{"ps"})
	require.Empty(t, reason)
	args := strings.Fields(confirm.Elements[1].(CardActions).Buttons[0].Value)[1:]
	_, reason = e.queueSteer(v, args)
	require.Empty(t, reason)
	require.Equal(t, 1, as.calls)
	attachDir := filepath.Join(v.WorkDir, ".cc-connect", "attachments", v.Message)
	require.Contains(t, as.prompt, filepath.Join(attachDir, "a.txt"))
	_, err := os.Stat(filepath.Join(attachDir, "a.txt"))
	require.NoError(t, err)
	require.Empty(t, e.queue.items)
}

func TestCmdPs_AttachmentOnlyWithBusySession(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	key := "test:user1"
	dir := t.TempDir()
	e := NewEngine("test", &stubWorkDirAgent{workDir: dir}, []Platform{p}, "", LangEnglish)
	as := &queueAttachSteerSession{queueSteerSession: &queueSteerSession{cujAgentSession: newCUJAgentSession()}}
	e.interactiveMu.Lock()
	e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p}
	e.interactiveMu.Unlock()
	session := e.sessions.GetOrCreateActive(key)
	if _, ok := session.TryLock(); !ok {
		t.Fatal("expected TryLock to succeed")
	}
	defer session.Unlock(0)
	msg := &Message{SessionKey: key, MessageID: "m1", Content: "/ps", ReplyCtx: "ctx",
		Images: []ImageAttachment{{MimeType: "image/png", Data: []byte("png")}},
		Files:  []FileAttachment{{FileName: "a.txt", Data: []byte("body")}}}
	e.cmdPs(p, msg, nil)
	require.Equal(t, 1, as.attachCalls)
	require.Equal(t, "m1", as.lastID)
	require.Equal(t, "", as.lastPrompt)
	require.Len(t, as.lastImages, 1)
	require.Len(t, as.lastFiles, 1)
	require.Contains(t, strings.Join(p.getSent(), "\n"), e.i18n.T(MsgPsSent))
}

func TestIsAttachmentSteerCommand(t *testing.T) {
	for raw, want := range map[string]bool{
		"/ps":           true,
		"/ps 看看这张图":     true,
		"/btw extra":    true,
		"/PS uppercase": true,
		"/help":         false,
		"/psx":          false,
		"not a command": false,
		"/compact":      false,
	} {
		require.Equal(t, want, isAttachmentSteerCommand(raw), raw)
	}
}
