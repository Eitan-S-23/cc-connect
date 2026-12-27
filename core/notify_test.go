package core

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newNotifyTestEngine(t *testing.T, name string) *Engine {
	t.Helper()
	dir := t.TempDir()
	e := NewEngine(name, nil, nil, filepath.Join(dir, "sessions.json"), LangEnglish)
	e.SetProjectStateStore(NewProjectStateStore(filepath.Join(dir, "state.json")))
	e.SetAdminFrom("admin")
	t.Cleanup(e.cancel)
	return e
}

func TestNotifyBotIsolationAndPersistence(t *testing.T) {
	a, b := newNotifyTestEngine(t, "a"), newNotifyTestEngine(t, "b")
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	a.SetAttentionNotify(cfg)
	b.SetAttentionNotify(cfg)
	a.notifyCommandCard([]string{"off"}, "admin", true)
	if a.effectiveAttentionNotify().Enabled || !b.effectiveAttentionNotify().Enabled {
		t.Fatal("disabling bot a must not disable bot b")
	}
	reloaded := NewProjectStateStore(a.projectState.storePath)
	if enabled, overridden := reloaded.NotifyEnabled(); enabled || !overridden {
		t.Fatal("explicit off must survive restart")
	}
	a.SetProjectStateStore(reloaded)
	a.notifyCommandCard([]string{"on"}, "admin", true)
	a.notifyCommandCard([]string{"on"}, "admin", true)
	if enabled, overridden := NewProjectStateStore(reloaded.storePath).NotifyEnabled(); !enabled || !overridden {
		t.Fatal("repeated on must persist on, not toggle")
	}
	if !b.effectiveAttentionNotify().Enabled {
		t.Fatal("enabling a changed bot b")
	}
}

func TestNotifyOnWithDisabledGlobalDefaults(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	if e.effectiveAttentionNotify().Enabled {
		t.Fatal("feature must remain disabled by default")
	}
	card := e.notifyCommandCard([]string{"ON"}, "admin", true)
	cfg := e.effectiveAttentionNotify()
	if !cfg.Enabled || !cfg.OnTurnComplete || !cfg.OnQuestion || !cfg.OnPermission || !cfg.OnError || !cfg.OnInterrupted || !cfg.MentionUser {
		t.Fatalf("on must enable the default triggers: %+v", cfg)
	}
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifySaved)) {
		t.Fatal("on should confirm successful persistence")
	}
}

func TestNotifyPreservesTriggerOptions(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	cfg := AttentionNotifyCfg{OnError: true, MinDuration: time.Minute, Content: "custom"}
	e.SetAttentionNotify(cfg)
	e.notifyCommandCard([]string{"on"}, "admin", true)
	cfg.Enabled = true
	cfg.OnTurnComplete, cfg.OnQuestion, cfg.OnPermission, cfg.OnError, cfg.OnInterrupted = true, true, true, true, true
	if got := e.effectiveAttentionNotify(); got != cfg {
		t.Fatalf("toggle changed trigger settings: got %+v, want %+v", got, cfg)
	}
	e.notifyCommandCard([]string{"off"}, "admin", true)
	cfg.Enabled = false
	cfg.OnTurnComplete, cfg.OnQuestion, cfg.OnPermission, cfg.OnError, cfg.OnInterrupted = false, false, false, false, false
	if got := e.effectiveAttentionNotify(); got != cfg {
		t.Fatalf("off changed trigger settings: %+v", got)
	}
}

func TestNotifyStatusAndInvalidArgsDoNotMutate(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	for _, args := range [][]string{nil, {"toggle"}, {"on", "off"}, {"off", "extra"}} {
		card := e.notifyCommandCard(args, "admin", true)
		if card == nil || !strings.Contains(card.RenderText(), "bot") {
			t.Fatalf("missing status card for %v", args)
		}
		if _, overridden := e.projectState.NotifyEnabled(); overridden {
			t.Fatalf("read/invalid command %v wrote an override", args)
		}
	}
}

func TestNotifySaveFailureKeepsPreviousState(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.notifyCommandCard([]string{"on"}, "admin", true)
	// A file cannot be used as the parent directory of the state file.
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.projectState.storePath = filepath.Join(parent, "state.json")
	card := e.notifyCommandCard([]string{"off"}, "admin", true)
	if !e.effectiveAttentionNotify().Enabled {
		t.Fatal("failed persistence changed the live state")
	}
	text := card.RenderText()
	if !strings.Contains(text, e.i18n.T(MsgNotifySaveFailed)) || strings.Contains(text, e.i18n.T(MsgNotifySaved)) {
		t.Fatal("save failure should be visible without claiming success")
	}
}

func TestNotifyCardUsesVerifiedActor(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	ownerKey := "feishu:chat:admin"
	card := e.handleAuthenticatedCardNav("act:/notify on", ownerKey, "guest")
	if e.effectiveAttentionNotify().Enabled || !strings.Contains(card.RenderText(), e.i18n.Tf(MsgAdminRequired, "/notify")) {
		t.Fatal("guest must not borrow the card owner's admin identity")
	}
	card = e.handleAuthenticatedCardNav("act:/notify on", "feishu:shared-chat", "admin")
	if !e.effectiveAttentionNotify().Enabled || !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifySaved)) {
		t.Fatal("verified admin must be able to operate a shared-chat card")
	}
	e.handleCardNav("act:/notify off", ownerKey)
	if !e.effectiveAttentionNotify().Enabled {
		t.Fatal("legacy unauthenticated navigation must not change notify")
	}
	e.SetAdminFrom("*")
	e.handleAuthenticatedCardNav("act:/notify off", ownerKey, "")
	if !e.effectiveAttentionNotify().Enabled {
		t.Fatal("missing callback identity must fail closed even with wildcard admin")
	}
}

func TestNotifyDisabledCommandBlocksCardAndText(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetDisabledCommands([]string{"notify"})
	card := e.handleAuthenticatedCardNav("act:/notify on", "test:admin", "admin")
	if !strings.Contains(card.RenderText(), e.i18n.Tf(MsgCommandDisabled, "/notify")) {
		t.Fatal("disabled command was not rejected by card handler")
	}
	p := &stubPlatformEngine{n: "test"}
	e.handleCommand(p, &Message{UserID: "admin", ReplyCtx: "ctx"}, "/notify on")
	if _, overridden := e.projectState.NotifyEnabled(); overridden {
		t.Fatal("disabled command mutated state")
	}
}

func TestNotifyUserRolePolicyAppliesToCards(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	roles := NewUserRoleManager()
	roles.Configure("restricted", []RoleInput{{
		Name: "restricted", UserIDs: []string{"admin"}, DisabledCommands: []string{"notify"},
	}})
	e.SetUserRoles(roles)
	card := e.handleAuthenticatedCardNav("act:/notify on", "test:admin", "admin")
	if !strings.Contains(card.RenderText(), e.i18n.Tf(MsgCommandDisabled, "/notify")) {
		t.Fatal("card callback bypassed user-role restrictions")
	}
	if _, overridden := e.projectState.NotifyEnabled(); overridden {
		t.Fatal("role-disabled card callback changed the bot state")
	}
}

type notifyNavigablePlatform struct {
	stubCardPlatform
	navigate AuthenticatedCardNavigationHandler
}

func (p *notifyNavigablePlatform) SetAuthenticatedCardNavigationHandler(h AuthenticatedCardNavigationHandler) {
	p.navigate = h
}

func TestNotifyCardCapabilityWiring(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	p := &notifyNavigablePlatform{}
	p.n = "test"
	e.initPlatformCapabilities(p)
	if p.navigate == nil {
		t.Fatal("engine did not wire the authenticated card callback")
	}
	e.ReceiveMessage(p, &Message{Platform: "test", SessionKey: "test:admin", UserID: "admin", Content: "/notify"})
	if len(p.repliedCards) != 1 {
		t.Fatal("/notify did not produce a rich card")
	}
	card := p.navigate("act:/notify on", "test:admin", "admin")
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifySaved)) || !e.effectiveAttentionNotify().Enabled {
		t.Fatal("wired button did not update the bot")
	}
	e.ReceiveMessage(p, &Message{Platform: "test", SessionKey: "test:admin", UserID: "admin", Content: "/notify off"})
	if e.effectiveAttentionNotify().Enabled {
		t.Fatal("text command did not share the card's state")
	}
}

func TestNotifyOffSuppressesAllExtraAlerts(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	cfg := DefaultAttentionNotifyCfg()
	cfg.Enabled = true
	e.SetAttentionNotify(cfg)
	e.notifyCommandCard([]string{"off"}, "admin", true)
	p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	state := &interactiveState{platform: p, currentUserID: "user", currentUserName: "User"}
	turn := func() *attentionTurn { return e.newAttentionTurn(state, "ctx", time.Now().Add(-time.Minute)) }
	turn().finish(true, false)
	e.notifyBlocked(p, "ctx", "user", "User", "waiting", true)
	turn().finish(false, false)
	if len(p.getNotifications()) != 0 || len(p.getSent()) != 0 {
		t.Fatal("off must suppress all extra alerts, including unmentioned notices")
	}
	e.notifyCommandCard([]string{"on"}, "admin", true)
	turn().finish(true, false)
	if len(p.getNotifications()) != 1 {
		t.Fatal("on did not immediately restore notifications")
	}
}

func TestNotifyCardButtonActionsAndMenu(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	for _, inPlace := range []bool{false, true} {
		card := e.renderNotifyCard(inPlace, "")
		prefix := "cmd:"
		if inPlace {
			prefix = "act:"
		}
		found := map[string]bool{}
		for _, element := range card.Elements {
			if actions, ok := element.(CardActions); ok {
				for _, button := range actions.Buttons {
					found[button.Value] = true
				}
			}
		}
		if !found[prefix+"/notify on"] || !found[prefix+"/notify off"] {
			t.Fatalf("missing explicit button actions: %v", found)
		}
	}
	for _, command := range e.GetAllCommands() {
		if command.Command == "notify" {
			return
		}
	}
	t.Fatal("notify is missing from the command menu")
}

func TestNotifyConcurrentToggleAndReads(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	var wg sync.WaitGroup
	for worker := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				if worker%2 == 0 {
					if err := e.projectState.SetNotifyEnabled(i%2 == 0); err != nil {
						t.Errorf("save failed: %v", err)
					}
				} else {
					e.effectiveAttentionNotify()
					e.renderNotifyCard(true, "")
				}
			}
		}()
	}
	wg.Wait()
}

func TestNotifyTriggerFormSaveAllNoneClose(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetAttentionNotify(DefaultAttentionNotifyCfg())
	// Global default has the feature disabled; saving a selection turns it on.
	card := e.notifyCommandCardWithForms([]string{"save"}, "admin", true, true, &CardFormSubmission{
		ID:     "notify",
		Values: map[string]string{"triggers": "turn_complete,error"},
	})
	cfg := e.effectiveAttentionNotify()
	if !cfg.Enabled || !cfg.OnTurnComplete || cfg.OnQuestion || cfg.OnPermission || !cfg.OnError || cfg.OnInterrupted || !cfg.MentionUser {
		t.Fatalf("form selection did not apply: %+v", cfg)
	}
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifySaved)) {
		t.Fatal("form save should confirm persistence")
	}
	reloaded, overridden := NewProjectStateStore(e.projectState.storePath).NotifyTriggers()
	if !overridden || reloaded != (NotifyTriggers{TurnComplete: true, Error: true}) {
		t.Fatalf("selection did not persist: %+v overridden=%v", reloaded, overridden)
	}
	if _, legacy := NewProjectStateStore(e.projectState.storePath).NotifyEnabled(); legacy {
		t.Fatal("new trigger selection must clear the legacy override")
	}

	e.notifyCommandCardWithForms([]string{"all"}, "admin", true, true, nil)
	if got := e.effectiveAttentionNotify(); !got.Enabled || !got.OnTurnComplete || !got.OnQuestion || !got.OnPermission || !got.OnError || !got.OnInterrupted {
		t.Fatalf("all must enable every category: %+v", got)
	}
	e.notifyCommandCardWithForms([]string{"none"}, "admin", true, true, nil)
	if got := e.effectiveAttentionNotify(); got.Enabled || got.OnTurnComplete || got.OnQuestion || got.OnPermission || got.OnError || got.OnInterrupted {
		t.Fatalf("none must disable every category: %+v", got)
	}

	e.notifyCommandCardWithForms([]string{"save"}, "admin", true, true, &CardFormSubmission{ID: "notify", Values: map[string]string{"triggers": "question"}})
	before := e.effectiveAttentionNotify()
	closed := e.notifyCommandCardWithForms([]string{"close"}, "admin", true, true, nil)
	if got := e.effectiveAttentionNotify(); got != before {
		t.Fatalf("close must not mutate state: %+v -> %+v", before, got)
	}
	if closed == nil || !strings.Contains(closed.RenderText(), "bot") {
		t.Fatal("close must still render the current status")
	}

	// Empty selection means all five off and the feature is off.
	e.notifyCommandCardWithForms([]string{"save"}, "admin", true, true, &CardFormSubmission{ID: "notify", Values: map[string]string{}})
	if got := e.effectiveAttentionNotify(); got.Enabled || got.OnQuestion {
		t.Fatalf("empty selection must disable everything: %+v", got)
	}
}

func TestNotifyTriggerFormRequiresAdminAndForm(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetAttentionNotify(DefaultAttentionNotifyCfg())
	for _, args := range [][]string{{"save"}, {"all"}, {"none"}} {
		form := &CardFormSubmission{ID: "notify", Values: map[string]string{"triggers": "question"}}
		card := e.notifyCommandCardWithForms(args, "guest", true, true, form)
		if !strings.Contains(card.RenderText(), e.i18n.Tf(MsgAdminRequired, "/notify")) {
			t.Fatalf("%v by guest did not require admin", args)
		}
		if _, overridden := e.projectState.NotifyTriggers(); overridden {
			t.Fatalf("%v by guest mutated state", args)
		}
		if _, overridden := e.projectState.NotifyEnabled(); overridden {
			t.Fatalf("%v by guest mutated legacy state", args)
		}
	}
	// Plain text /notify save without a submitted form must not guess a selection.
	card := e.notifyCommandCardWithForms([]string{"save"}, "admin", true, true, nil)
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgNotifyUsage)) {
		t.Fatal("formless save should explain usage")
	}
	if _, overridden := e.projectState.NotifyTriggers(); overridden {
		t.Fatal("formless save mutated state")
	}
	// Invalid trigger values are rejected without writing.
	card = e.notifyCommandCardWithForms([]string{"save"}, "admin", true, true, &CardFormSubmission{ID: "notify", Values: map[string]string{"triggers": "bogus"}})
	if !strings.Contains(card.RenderText(), e.i18n.T(MsgNativeFormInvalid)) {
		t.Fatal("invalid trigger value should be rejected")
	}
	if _, overridden := e.projectState.NotifyTriggers(); overridden {
		t.Fatal("invalid trigger value mutated state")
	}
}

func TestNotifyLegacyStateCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   string
		enabled bool
	}{
		{"legacy_on", `{"notify_enabled": true}`, true},
		{"legacy_off", `{"notify_enabled": false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := filepath.Join(dir, "state.json")
			if err := os.WriteFile(store, []byte(tc.state), 0o600); err != nil {
				t.Fatal(err)
			}
			e := NewEngine("bot", nil, nil, filepath.Join(dir, "sessions.json"), LangEnglish)
			e.SetProjectStateStore(NewProjectStateStore(store))
			e.SetAttentionNotify(DefaultAttentionNotifyCfg())
			t.Cleanup(e.cancel)
			got := e.effectiveAttentionNotify()
			if got.Enabled != tc.enabled || got.OnTurnComplete != tc.enabled || got.OnQuestion != tc.enabled ||
				got.OnPermission != tc.enabled || got.OnError != tc.enabled || got.OnInterrupted != tc.enabled {
				t.Fatalf("legacy notify_enabled=%v mapped to %+v", tc.enabled, got)
			}
			if !got.MentionUser {
				t.Fatal("legacy mapping must keep the global mention setting")
			}
		})
	}
}

func TestNotifyQuestionAndPermissionAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		cfg                          AttentionNotifyCfg
		wantQuestion, wantPermission int
	}{
		{"question_only", AttentionNotifyCfg{Enabled: true, OnQuestion: true, MentionUser: true}, 1, 0},
		{"permission_only", AttentionNotifyCfg{Enabled: true, OnPermission: true, MentionUser: true}, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			e := newAttentionTestEngine(t, p, tc.cfg, LangEnglish)
			n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: "alice"}, "ctx", time.Now())
			n.notifyQuestion("q-1")
			n.notifyBlocked("p-1", "Permission requested.")
			got := p.getNotifications()
			if len(got) != tc.wantQuestion+tc.wantPermission {
				t.Fatalf("got %d notifications, want %d", len(got), tc.wantQuestion+tc.wantPermission)
			}
			if tc.wantQuestion == 1 && len(got) != 1 {
				t.Fatalf("question alert missing: %+v", got)
			}
			if tc.wantPermission == 1 && (len(got) != 1 || !strings.Contains(got[0].text, "Permission")) {
				t.Fatalf("permission alert missing: %+v", got)
			}
		})
	}
}

func TestNotifyErrorAndInterruptedAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cfg        AttentionNotifyCfg
		failure    MsgKey
		wantAlerts int
	}{
		{"error_on_interrupted_off", AttentionNotifyCfg{Enabled: true, OnError: true, MentionUser: true}, MsgAttentionIdleTimeout, 0},
		{"error_on_interrupted_off_turn", AttentionNotifyCfg{Enabled: true, OnError: true, MentionUser: true}, MsgAttentionTurnFailed, 1},
		{"error_off_interrupted_on_timeout", AttentionNotifyCfg{Enabled: true, OnInterrupted: true, MentionUser: true}, MsgAttentionTurnTimeout, 1},
		{"error_off_interrupted_on_stop", AttentionNotifyCfg{Enabled: true, OnInterrupted: true, MentionUser: true}, MsgAttentionStopped, 1},
		{"error_off_interrupted_on_exit", AttentionNotifyCfg{Enabled: true, OnInterrupted: true, MentionUser: true}, MsgAttentionProcessExited, 1},
		{"error_off_interrupted_on_turn", AttentionNotifyCfg{Enabled: true, OnInterrupted: true, MentionUser: true}, MsgAttentionTurnFailed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &attentionRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			e := newAttentionTestEngine(t, p, tc.cfg, LangEnglish)
			n := e.newAttentionTurn(&interactiveState{platform: p, currentUserID: "alice"}, "ctx", time.Now())
			n.failure = tc.failure
			n.finish(false, false)
			if got := len(p.getNotifications()) + len(p.getSent()); got != tc.wantAlerts {
				t.Fatalf("failure %s: got %d alerts, want %d", tc.failure, got, tc.wantAlerts)
			}
		})
	}
}

func TestNotifyCardFormOnFormCapablePlatform(t *testing.T) {
	e := newNotifyTestEngine(t, "bot")
	e.SetAttentionNotify(DefaultAttentionNotifyCfg())
	card := e.renderNotifyCardWithForms(true, true, "")
	var form *CardForm
	for _, element := range card.Elements {
		if f, ok := element.(CardForm); ok {
			form = &f
		}
	}
	if form == nil {
		t.Fatal("form-capable platform did not receive a CardForm")
	}
	if form.ID != "notify" || len(form.Fields) != 1 || form.Fields[0].Name != "triggers" || !form.Fields[0].Multi {
		t.Fatalf("unexpected form: %+v", form)
	}
	if len(form.Fields[0].Options) != 5 {
		t.Fatalf("expected 5 trigger options, got %d", len(form.Fields[0].Options))
	}
	if form.Fields[0].DefaultValue != "turn_complete,question,permission,error,interrupted" {
		t.Fatalf("default value = %q", form.Fields[0].DefaultValue)
	}
	if form.Submit.Value != "cmd:/notify save" || form.Cancel.Value != "cmd:/notify close" {
		t.Fatalf("unexpected submit/cancel: %+v %+v", form.Submit, form.Cancel)
	}
	if len(form.ExtraSubmits) != 2 || form.ExtraSubmits[0].Value != "cmd:/notify all" || form.ExtraSubmits[1].Value != "cmd:/notify none" {
		t.Fatalf("unexpected extra submits: %+v", form.ExtraSubmits)
	}
	if !form.StackButtons {
		t.Fatal("four form buttons should stack on narrow screens")
	}
	// Non-form platform keeps the legacy two-button card.
	legacy := e.renderNotifyCardWithForms(true, false, "")
	for _, element := range legacy.Elements {
		if _, ok := element.(CardForm); ok {
			t.Fatal("non-form platform must not receive a CardForm")
		}
	}
}

func TestNotifyTranslations(t *testing.T) {
	keys := []MsgKey{
		MsgNotifyTitle, MsgNotifyStatus, MsgNotifyOn, MsgNotifyOff, MsgNotifyUsage,
		MsgNotifySaved, MsgNotifySaveFailed, MsgBuiltinCmdNotify,
		MsgNotifyTriggerTurnComplete, MsgNotifyTriggerQuestion, MsgNotifyTriggerPermission,
		MsgNotifyTriggerError, MsgNotifyTriggerInterrupted, MsgNotifyStateLine,
		MsgNotifyStateOn, MsgNotifyStateOff, MsgNotifyTriggersLabel, MsgNotifyTriggersPlaceholder,
		MsgNotifySave, MsgNotifyAllOn, MsgNotifyAllOff, MsgNotifyClose, MsgNotifyMentionHint,
	}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		if !strings.Contains(NewI18n(lang).T(MsgHelp), "/notify") {
			t.Errorf("plain help is missing notify for %s", lang)
		}
		for _, key := range keys {
			if text := NewI18n(lang).T(key); text == "" || text == string(key) {
				t.Errorf("missing translation %s/%s", lang, key)
			}
		}
	}
}
