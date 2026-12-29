package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type handoffPickerPlatform struct {
	*liveTestPlatform
	pickerMu sync.Mutex
	cards    []*Card
}

func (*handoffPickerPlatform) SupportsCardForms() bool { return true }

func (p *handoffPickerPlatform) ReplyCard(_ context.Context, _ any, card *Card) error {
	p.pickerMu.Lock()
	defer p.pickerMu.Unlock()
	p.cards = append(p.cards, card)
	return nil
}

func (p *handoffPickerPlatform) SendCard(ctx context.Context, rc any, card *Card) error {
	return p.ReplyCard(ctx, rc, card)
}

func (p *handoffPickerPlatform) lastCard(t *testing.T) *Card {
	t.Helper()
	p.pickerMu.Lock()
	defer p.pickerMu.Unlock()
	if len(p.cards) == 0 {
		t.Fatalf("no picker card; replies: %v", p.getSent())
	}
	return p.cards[len(p.cards)-1]
}

func newHandoffPickerFixture(t *testing.T) (*handoffCardFixture, *handoffPickerPlatform, *Session, *Session) {
	t.Helper()
	f := newHandoffCardFixture(t)
	source, prior := handoffCardSetup(t, f)
	p := &handoffPickerPlatform{liveTestPlatform: f.pa}
	f.a.platforms = []Platform{p}
	f.a.platformReady[p] = true
	return f, p, source, prior
}

func handoffPickerForm(t *testing.T, card *Card) CardForm {
	t.Helper()
	for _, element := range card.Elements {
		if form, ok := element.(CardForm); ok {
			return form
		}
	}
	t.Fatal("handoff target picker must use a native multi-select form")
	return CardForm{}
}

func TestHandoffPickerUsesNativeMultiSelectAndStackedButtons(t *testing.T) {
	f, p, _, _ := newHandoffPickerFixture(t)
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	if !form.StackButtons || form.Submit.Value != "cmd:/handoff select submit" || form.Cancel.Value != "cmd:/handoff select cancel" {
		t.Fatal("handoff actions must stack on mobile and preserve submit/cancel semantics")
	}
	for _, field := range form.Fields {
		if field.Name == "targets" {
			if !field.Multi || field.DefaultValue != "" || len(field.Options) != 1 || field.Options[0].Text != "b" {
				t.Fatalf("unexpected initial target selector: %+v", field)
			}
			return
		}
	}
	t.Fatal("handoff form has no target selector")
}

func addHandoffPickerTarget(t *testing.T, f *handoffCardFixture, p *handoffPickerPlatform, name string) (*Engine, *handoffCardPlatform, *Session, *liveTestAgent) {
	t.Helper()
	cp := &handoffCardPlatform{liveTestPlatform: &liveTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	agent := &liveTestAgent{session: &liveTestSession{events: make(chan Event, 10)}}
	e := NewEngine(name, agent, []Platform{cp}, "", LangEnglish)
	e.SetAdminFrom("admin")
	e.SetRelayManager(f.rm)
	f.rm.RegisterEngine(name, e)
	e.platformReady[cp] = true
	e.sessions = NewSessionManager(filepath.Join(t.TempDir(), "sessions.json"), e.relayActivity)
	t.Cleanup(e.cancel)
	f.command(e, cp, name+"-chat", "/bind here")
	f.command(f.a, p, "a-chat", "/bind "+name)
	prior := e.sessions.GetOrCreateActive("test:" + name + "-chat:admin")
	prior.SetAgentSessionID(name+"-old", name+"-agent")
	prior.AddHistory("user", "PRIOR_"+name)
	return e, cp, prior, agent
}

func pickerValues(form CardForm, names ...string) string {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	var values []string
	for _, field := range form.Fields {
		if field.Name == "targets" {
			for _, option := range field.Options {
				if wanted[option.Text] {
					values = append(values, option.Value)
				}
			}
		}
	}
	return strings.Join(values, ",")
}

func submitHandoffPicker(f *handoffCardFixture, p *handoffPickerPlatform, form CardForm, action, values, filter string) {
	f.a.ReceiveMessage(p, &Message{SessionKey: handoffSourceKey, Platform: "test", UserID: "admin",
		Content: "/handoff select " + action, ReplyCtx: liveTestContext{handoffSourceKey, true},
		Form: &CardFormSubmission{ID: form.ID, Values: map[string]string{"targets": values, "filter": filter}}})
}

func waitHandoffBatch(t *testing.T, f *handoffCardFixture, form CardForm) *handoffDraft {
	t.Helper()
	id, _, _ := strings.Cut(form.ID, ":")
	f.rm.mu.RLock()
	d := f.rm.handoffDrafts[id]
	f.rm.mu.RUnlock()
	if d == nil {
		t.Fatal("handoff draft disappeared")
	}
	liveWait(t, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.submitted && !d.running
	})
	return d
}

func runHandoffMultiSelectJourney(t *testing.T) {
	t.Helper()
	f, p, source, prior := newHandoffPickerFixture(t)
	c, cp, cprior, ca := addHandoffPickerTarget(t, f, p, "c")
	native := &nativeWorkLogAgent{liveTestAgent: f.a.agent.(*liveTestAgent), log: SessionWorkLog{Entries: []HistoryEntry{
		{Role: "user", Content: "SHARED_REQUIREMENT"}, {Role: "tool result", Content: "SHARED_TOOL_RESULT"},
	}}}
	f.a.agent = native
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	values := pickerValues(form, "b", "c")
	submitHandoffPicker(f, p, form, "submit", values, "")
	d := waitHandoffBatch(t, f, form)
	if native.called.Load() != 1 || len(f.pb.inviteCards()) != 1 || len(cp.inviteCards()) != 1 {
		t.Fatal("each target needs one invitation from exactly one source snapshot")
	}
	d.mu.Lock()
	report := f.a.handoffReportCard(d, 0).RenderText()
	d.mu.Unlock()
	if !strings.Contains(report, "Sent: 2; failed: 0") || strings.Contains(report, "SHARED_REQUIREMENT") {
		t.Fatal("compact receipt leaked history or omitted results")
	}
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior || c.sessions.GetOrCreateActive("test:c-chat:admin") != cprior {
		t.Fatal("sending invitations switched a recipient before consent")
	}
	submitHandoffPicker(f, p, form, "submit", values, "")
	if native.called.Load() != 1 || len(f.pb.inviteCards()) != 1 || len(cp.inviteCards()) != 1 {
		t.Fatal("duplicate form submission resent an invitation")
	}
	f.click(handoffAcceptAction(t, f.pb.inviteCards()[0]))
	prepared := f.b.sessions.GetOrCreateActive(handoffTargetKey)
	if prepared == prior || c.sessions.GetOrCreateActive("test:c-chat:admin") != cprior {
		t.Fatal("one recipient's consent affected another recipient")
	}
	f.command(c, cp, "c-chat", strings.TrimPrefix(handoffAcceptAction(t, cp.inviteCards()[0]), "cmd:"))
	cprepared := c.sessions.GetOrCreateActive("test:c-chat:admin")
	if cprepared == cprior || prepared.RecoveryContext != cprepared.RecoveryContext || !strings.Contains(prepared.RecoveryContext, "SHARED_TOOL_RESULT") {
		t.Fatal("recipients did not receive the same readable snapshot")
	}
	if source.GetAgentSessionID() != "source-thread" || source.HistoryLen() != 2 || f.agent.starts.Load() != 0 || ca.starts.Load() != 0 {
		t.Fatal("handoff mutated the source or automatically started agent work")
	}
}

func TestHandoffBatchSharesOneSnapshotAndRequiresEachConsent(t *testing.T) {
	runHandoffMultiSelectJourney(t)
}

func TestHandoffBatchRetriesOnlyKnownFailures(t *testing.T) {
	f, p, source, _ := newHandoffPickerFixture(t)
	c, cp, _, _ := addHandoffPickerTarget(t, f, p, "c")
	c.platformLifecycleMu.Lock()
	c.platformReady[cp] = false
	c.platformLifecycleMu.Unlock()
	native := &nativeWorkLogAgent{liveTestAgent: f.a.agent.(*liveTestAgent), log: SessionWorkLog{Entries: []HistoryEntry{{Role: "user", Content: "INITIAL_SNAPSHOT"}}}}
	f.a.agent = native
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	submitHandoffPicker(f, p, form, "submit", pickerValues(form, "b", "c"), "")
	d := waitHandoffBatch(t, f, form)
	d.mu.Lock()
	if d.results[0].state != handoffSent || d.results[1].state != handoffFailed {
		t.Fatal("partial failure was not recorded independently")
	}
	d.results[0].state = handoffUnknown
	d.mu.Unlock()
	c.platformLifecycleMu.Lock()
	c.platformReady[cp] = true
	c.platformLifecycleMu.Unlock()
	source.AddHistory("user", "LATER_CONTEXT")
	f.command(f.a, p, "a-chat", "/handoff select retry "+d.id)
	waitHandoffBatch(t, f, form)
	if len(f.pb.inviteCards()) != 1 || len(cp.inviteCards()) != 1 || native.called.Load() != 1 {
		t.Fatal("retry resent an uncertain/successful target or recaptured the source")
	}
	f.command(c, cp, "c-chat", strings.TrimPrefix(handoffAcceptAction(t, cp.inviteCards()[0]), "cmd:"))
	prepared := c.sessions.GetOrCreateActive("test:c-chat:admin")
	if !strings.Contains(prepared.RecoveryContext, "INITIAL_SNAPSHOT") || strings.Contains(prepared.RecoveryContext, "LATER_CONTEXT") {
		t.Fatal("retry did not preserve the original shared snapshot")
	}
}

type handoffLostReplyPlatform struct {
	*handoffCardPlatform
}

func (p *handoffLostReplyPlatform) SendCard(ctx context.Context, replyCtx any, card *Card) error {
	if err := p.handoffCardPlatform.SendCard(ctx, replyCtx, card); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestHandoffBatchLostLocalReplyDoesNotResend(t *testing.T) {
	f, p, _, prior := newHandoffPickerFixture(t)
	receiver := &handoffLostReplyPlatform{handoffCardPlatform: f.pb}
	f.b.platforms = []Platform{receiver}
	f.b.platformReady[receiver] = true
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	submitHandoffPicker(f, p, form, "submit", pickerValues(form, "b"), "")
	d := waitHandoffBatch(t, f, form)
	d.mu.Lock()
	state := d.results[0].state
	d.mu.Unlock()
	if state != handoffUnknown || len(f.pb.inviteCards()) != 1 || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior {
		t.Fatal("a lost local reply must retain the original invitation without claiming failure")
	}
	f.command(f.a, p, "a-chat", "/handoff select retry "+d.id)
	submitHandoffPicker(f, p, form, "submit", pickerValues(form, "b"), "")
	if len(f.pb.inviteCards()) != 1 {
		t.Fatal("an uncertain local invitation was resent")
	}
	f.command(f.b, receiver, "b-chat", strings.TrimPrefix(handoffAcceptAction(t, f.pb.inviteCards()[0]), "cmd:"))
	if f.b.sessions.GetOrCreateActive(handoffTargetKey) == prior || f.agent.starts.Load() != 0 {
		t.Fatal("the original invitation was lost or acceptance started agent work")
	}
	d.mu.Lock()
	report := f.a.handoffReportCard(d, 0).RenderText()
	d.mu.Unlock()
	if !strings.Contains(report, "Sent: 1; failed: 0; uncertain: 0") {
		t.Fatal("the accepted local invitation did not reconcile its uncertain receipt")
	}
}

func TestHandoffTextReceiptsExposeControls(t *testing.T) {
	f, _, _, _ := newHandoffPickerFixture(t)
	d := &handoffDraft{id: "text-receipt", results: []handoffOutcome{{target: handoffTarget{name: "b"}, state: handoffFailed}}}
	f.a.replyHandoffCard(f.pa, liveTestContext{handoffSourceKey, true}, f.a.handoffReportCard(d, 0))
	reply := strings.Join(f.pa.getSent(), "\n")
	if !strings.Contains(reply, "/handoff select report text-receipt 1") || !strings.Contains(reply, "/handoff select retry text-receipt") {
		t.Fatal("plain text receipts must expose usable detail and retry commands")
	}
}

func TestHandoffPickerSelectionSurvivesPagingSearchAndRefresh(t *testing.T) {
	f, p, source, _ := newHandoffPickerFixture(t)
	d := &handoffDraft{id: "picker", source: source, revision: 1, targets: map[string]handoffTarget{}, selected: map[string]bool{}}
	var targets []handoffTarget
	for i := 1; i <= 205; i++ {
		targets = append(targets, handoffTarget{name: fmt.Sprintf("target-%03d", i)})
	}
	d.refreshTargets(targets)
	form := handoffPickerForm(t, f.a.handoffPickerCard(p, d))
	if len(form.Fields[0].Options) != 100 {
		t.Fatal("native dropdown did not enforce its bounded page size")
	}
	if !d.saveSelection(p, &CardFormSubmission{Values: map[string]string{"targets": "1"}}) {
		t.Fatal("first page selection failed")
	}
	d.page = 1
	if !d.saveSelection(p, &CardFormSubmission{Values: map[string]string{"targets": "101"}}) || !d.selected["1"] || !d.selected["101"] {
		t.Fatal("changing pages discarded existing selections")
	}
	d.filter, d.page = "target-20", 0
	if !d.saveSelection(p, &CardFormSubmission{Values: map[string]string{"targets": "205", "filter": "target-20"}}) || len(d.selected) != 3 {
		t.Fatal("search discarded selections outside the visible results")
	}
	d.refreshTargets([]handoffTarget{targets[0], targets[204]})
	if len(d.selected) != 2 || !d.selected["1"] || !d.selected["205"] {
		t.Fatal("refresh must preserve valid selections and remove revoked targets")
	}
	changed := targets[0]
	changed.link.Preset = RelayReadOnly
	d.refreshTargets([]handoffTarget{changed, targets[204]})
	if d.selected["1"] || !d.selected["205"] {
		t.Fatal("refresh reused consent after a binding changed")
	}
}

func TestHandoffPickerRejectsStaleForeignAndTamperedForms(t *testing.T) {
	for _, mode := range []string{"actor", "chat", "group", "revision", "expired", "source", "target", "duplicate", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			f, p, _, prior := newHandoffPickerFixture(t)
			f.a.SetAdminFrom("*")
			f.command(f.a, p, "a-chat", "/handoff")
			form := handoffPickerForm(t, p.lastCard(t))
			values := pickerValues(form, "b")
			id, _, _ := strings.Cut(form.ID, ":")
			msg := &Message{SessionKey: handoffSourceKey, Platform: "test", UserID: "admin", Content: "/handoff select submit",
				ReplyCtx: liveTestContext{handoffSourceKey, true}, Form: &CardFormSubmission{ID: form.ID, Values: map[string]string{"targets": values}}}
			switch mode {
			case "actor":
				msg.UserID = "other"
			case "chat":
				msg.SessionKey = "test:other-chat:admin"
			case "group":
				msg.ReplyCtx = liveTestContext{handoffSourceKey, false}
			case "revision":
				msg.Form.ID = id + ":999"
			case "expired":
				f.rm.mu.Lock()
				f.rm.handoffDrafts[id].created = time.Now().Add(-11 * time.Minute)
				f.rm.mu.Unlock()
			case "source":
				f.a.sessions.NewSession(handoffSourceKey, "different")
			case "target":
				msg.Form.Values["targets"] = "99999"
			case "duplicate":
				msg.Form.Values["targets"] = values + "," + values
			case "cancelled":
				submitHandoffPicker(f, p, form, "cancel", "", "")
			}
			f.a.ReceiveMessage(p, msg)
			if len(f.pb.inviteCards()) != 0 || f.b.sessions.GetOrCreateActive(handoffTargetKey) != prior || f.agent.starts.Load() != 0 {
				t.Fatal("invalid picker sent an invitation or mutated a recipient")
			}
		})
	}
}

func TestHandoffPickerClearAndRefreshKeepTheSameSource(t *testing.T) {
	f, p, source, _ := newHandoffPickerFixture(t)
	_, _, _, _ = addHandoffPickerTarget(t, f, p, "c")
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	submitHandoffPicker(f, p, form, "refresh", pickerValues(form, "c"), "b")
	filtered := handoffPickerForm(t, p.lastCard(t))
	if filtered.ID == form.ID || len(filtered.Fields[0].Options) != 1 || filtered.Fields[0].Options[0].Text != "b" {
		t.Fatal("refresh did not apply search in the same picker")
	}
	submitHandoffPicker(f, p, filtered, "clear", "", "b")
	cleared := handoffPickerForm(t, p.lastCard(t))
	id, _, _ := strings.Cut(cleared.ID, ":")
	f.rm.mu.RLock()
	d := f.rm.handoffDrafts[id]
	f.rm.mu.RUnlock()
	d.mu.Lock()
	selected := len(d.selected)
	d.mu.Unlock()
	if selected != 0 || f.a.sessions.GetOrCreateActive(handoffSourceKey) != source {
		t.Fatal("clear changed the source or left hidden selected targets")
	}
}

func TestHandoffPickerLegacyTargetNamedSelectStillWorks(t *testing.T) {
	f, p, _, _ := newHandoffPickerFixture(t)
	_, cp, _, _ := addHandoffPickerTarget(t, f, p, "select")
	f.command(f.a, p, "a-chat", "/handoff select")
	if len(cp.inviteCards()) != 1 {
		t.Fatal("picker namespace stole a legacy target name")
	}
}

func TestHandoffPickerConcurrentSubmitIsIdempotent(t *testing.T) {
	f, p, _, _ := newHandoffPickerFixture(t)
	native := &nativeWorkLogAgent{liveTestAgent: f.a.agent.(*liveTestAgent), delay: 20 * time.Millisecond,
		log: SessionWorkLog{Entries: []HistoryEntry{{Role: "user", Content: "ONE_SNAPSHOT"}}}}
	f.a.agent = native
	f.command(f.a, p, "a-chat", "/handoff")
	form := handoffPickerForm(t, p.lastCard(t))
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			submitHandoffPicker(f, p, form, "submit", pickerValues(form, "b"), "")
		}()
	}
	wg.Wait()
	waitHandoffBatch(t, f, form)
	if native.called.Load() != 1 || len(f.pb.inviteCards()) != 1 {
		t.Fatal("concurrent submissions created duplicate work")
	}
}

func TestHandoffPickerEveryLanguageStacksNativeButtons(t *testing.T) {
	f, p, source, _ := newHandoffPickerFixture(t)
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		f.a.i18n.SetLang(lang)
		d := &handoffDraft{id: "mobile", source: source, revision: 1, targets: map[string]handoffTarget{"1": {token: "1", name: "b"}}, selected: map[string]bool{}}
		form := handoffPickerForm(t, f.a.handoffPickerCard(p, d))
		if !form.StackButtons || len(form.ExtraSubmits) != 2 || form.Submit.Text == string(MsgHandoffSend) {
			t.Fatal("mobile layout or handoff translation missing for", lang)
		}
	}
}

func TestHandoffPickerTextFallbackIsBounded(t *testing.T) {
	f, _, source, _ := newHandoffPickerFixture(t)
	d := &handoffDraft{id: "text", source: source, targets: map[string]handoffTarget{}, selected: map[string]bool{}}
	for i := 1; i <= 35; i++ {
		token := strconv.Itoa(i)
		d.targets[token] = handoffTarget{token: token, name: fmt.Sprintf("project-%02d", i)}
	}
	card := f.a.handoffPickerCard(f.pa, d)
	if strings.Count(card.RenderText(), ". [ ] project-") != 10 || !strings.Contains(card.RenderText(), "/handoff select send text") {
		t.Fatal("text fallback did not bound its target list or explain submission")
	}
}
