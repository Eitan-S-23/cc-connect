package core

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderThreadKeptOnlyForValidatedThreadAwareAdapter(t *testing.T) {
	provider := ProviderConfig{Name: "beta", BaseURL: "https://beta.invalid/v1", APIKey: "key"}
	plain := &stubProviderAgent{}
	if providerThreadKept(plain, "thread-1", provider) {
		t.Fatal("adapter without ThreadProviderSwitcher must not keep threads")
	}
	threaded := &stubThreadProviderAgent{}
	if !providerThreadKept(threaded, "thread-1", provider) {
		t.Fatal("thread-aware adapter with passing validation should keep thread")
	}
	if providerThreadKept(threaded, "", provider) {
		t.Fatal("empty thread must not be kept")
	}
	threaded.validate = func(string, ProviderConfig) error { return errors.New("incompatible provider") }
	if providerThreadKept(threaded, "thread-1", provider) {
		t.Fatal("failed thread validation must fall back to clearing thread ID")
	}
}

// 回归：provider manage 编辑当前 provider 的 base_url 时，thread-aware 适配器
// （如 Claude Code）必须保留会话线程 ID 与本地历史；旧进程仍被 retire。
func TestProviderManageEditPreservesThreadForThreadAwareAdapter(t *testing.T) {
	provider := ProviderConfig{Name: "agentrouter-2059", BaseURL: "https://old.invalid/v1", APIKey: "old-key"}
	a := &stubThreadProviderAgent{stubProviderAgent: stubProviderAgent{providers: []ProviderConfig{provider}, active: provider.Name}}
	p := &providerFormPlatform{providerMenuPlatform: &providerMenuPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}}
	e := NewEngine("claude2", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	e.SetAdminFrom("owner")
	t.Cleanup(e.cancel)

	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider(provider.Name)
	session.SetAgentSessionID("b9a4a4aa-thread", "claudecode")
	session.AddHistory("user", "hello")
	live := newControllableSession("b9a4a4aa-thread")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live, agent: a, busySession: session}

	var validated []string
	a.validate = func(thread string, next ProviderConfig) error {
		validated = append(validated, thread+":"+next.Name+":"+next.BaseURL)
		return nil
	}
	reconnected := e.publishManagedProviders(&ProviderManageResult{
		Providers:      []ProviderConfig{{Name: provider.Name, BaseURL: "https://new.invalid/v2", APIKey: "new-key"}},
		ActiveProvider: provider.Name,
		EditedName:     provider.Name,
	}, []string{provider.Name})

	if !reconnected || a.active != provider.Name || !live.closeFinished.Load() {
		t.Fatal("provider edit did not refresh agent or retire the old credential process")
	}
	if session.GetAgentSessionID() != "b9a4a4aa-thread" || len(session.GetHistory(0)) != 1 || session.GetActiveProvider() != provider.Name {
		t.Fatal("thread-aware provider edit cleared the session thread or history")
	}
	if len(validated) != 1 || validated[0] != "b9a4a4aa-thread:"+provider.Name+":https://new.invalid/v2" {
		t.Fatalf("thread validation calls = %#v, want validation against the updated provider snapshot", validated)
	}
	reloaded := NewSessionManager(e.sessions.StorePath()).GetOrCreateActive("test:chat:owner")
	if reloaded.GetAgentSessionID() != "b9a4a4aa-thread" {
		t.Fatal("preserved thread ID did not survive persistence")
	}
}

func TestProviderManageEditFailsClosedWhenThreadValidationRejects(t *testing.T) {
	provider := ProviderConfig{Name: "strict", BaseURL: "https://old.invalid/v1", APIKey: "old-key"}
	a := &stubThreadProviderAgent{
		stubProviderAgent: stubProviderAgent{providers: []ProviderConfig{provider}, active: provider.Name},
		validate:          func(string, ProviderConfig) error { return errors.New("thread incompatible") },
	}
	e := NewEngine("strict-proj", a, []Platform{&stubPlatformEngine{n: "test"}}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(e.cancel)
	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider(provider.Name)
	session.SetAgentSessionID("strict-thread", "codex")
	session.AddHistory("user", "keep me")

	e.publishManagedProviders(&ProviderManageResult{
		Providers:      []ProviderConfig{{Name: provider.Name, BaseURL: "https://new.invalid/v2", APIKey: "new-key"}},
		ActiveProvider: provider.Name,
		EditedName:     provider.Name,
	}, []string{provider.Name})

	if session.GetAgentSessionID() != "" || len(session.GetHistory(0)) != 1 {
		t.Fatal("rejected thread validation must clear only the thread ID and keep local history")
	}
}

func TestProviderManageDeleteRebindsAndKeepsValidatedThread(t *testing.T) {
	a := &stubThreadProviderAgent{stubProviderAgent: stubProviderAgent{
		providers: []ProviderConfig{{Name: "removed", BaseURL: "https://old.invalid/v1", APIKey: "old-key"}, {Name: "fallback", BaseURL: "https://fallback.invalid/v1", APIKey: "fb-key"}},
		active:    "removed",
	}}
	e := NewEngine("delete-proj", a, []Platform{&stubPlatformEngine{n: "test"}}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(e.cancel)
	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider("removed")
	session.SetAgentSessionID("delete-thread", "claudecode")
	session.AddHistory("user", "keep me")
	var target string
	a.validate = func(_ string, next ProviderConfig) error { target = next.Name; return nil }

	e.publishManagedProviders(&ProviderManageResult{
		Providers:      []ProviderConfig{{Name: "fallback", BaseURL: "https://fallback.invalid/v1", APIKey: "fb-key"}},
		ActiveProvider: "fallback",
		Deleted:        []string{"removed"},
	}, []string{"removed"})

	if target != "fallback" || session.GetActiveProvider() != "fallback" || session.GetAgentSessionID() != "delete-thread" || len(session.GetHistory(0)) != 1 {
		t.Fatalf("deleted provider did not rebind and keep a validated thread: target=%q provider=%q sid=%q history=%d",
			target, session.GetActiveProvider(), session.GetAgentSessionID(), len(session.GetHistory(0)))
	}
}

func providerManageTestMsg(user, command string, form *CardFormSubmission) *Message {
	msg := transferMessage(user, command, nil)
	msg.Form = form
	return msg
}

func cardContainsPerAPIButtons(card *Card, apiNames ...string) bool {
	for _, elem := range card.Elements {
		switch e := elem.(type) {
		case CardActions:
			for _, btn := range e.Buttons {
				for _, name := range apiNames {
					if strings.Contains(btn.Value, name) {
						return true
					}
				}
			}
		case CardListItem:
			for _, name := range apiNames {
				if strings.Contains(e.BtnValue, name) {
					return true
				}
			}
		}
	}
	return false
}

func optionValueForLabel(t *testing.T, field CardFormField, name string) string {
	t.Helper()
	for _, opt := range field.Options {
		if strings.HasPrefix(opt.Text, name+" ") || opt.Text == name {
			return opt.Value
		}
	}
	t.Fatalf("option for provider %q not found in %+v", name, field.Options)
	return ""
}

func TestProviderManageEditPreservesBlankKeyNeverEchoesSecretAndProtectsSharedScope(t *testing.T) {
	e, a, p := providerFormEngine(t)
	a.providers = []ProviderConfig{
		{Name: "local-a", BaseURL: "https://local-a.invalid/v1", APIKey: "fixture-secret-a", Model: "model-a"},
		{Name: "shared-b", BaseURL: "https://shared-b.invalid/v1", APIKey: "fixture-secret-b", Model: "model-b"},
	}
	a.active = "local-a"

	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	snap := &ProviderManageSnapshot{
		ProjectName:    "target",
		AgentType:      "codex",
		ActiveProvider: "local-a",
		Revision:       "rev-edit-1",
		Items: []ProviderManageItem{
			{Name: "local-a", BaseURL: "https://local-a.invalid/v1", Model: "model-a", HasAPIKey: true, Active: true},
			{Name: "shared-b", BaseURL: "https://shared-b.invalid/v1", Model: "model-b", HasAPIKey: true, Shared: true, OtherProjects: []string{"peer-proj"}},
		},
	}

	var receivedReqs []ProviderEditRequest
	e.SetProviderManageFuncs(
		func() (*ProviderManageSnapshot, error) { return snap, nil },
		func(req ProviderEditRequest) (*ProviderManageResult, error) {
			receivedReqs = append(receivedReqs, req)
			next := append([]ProviderConfig(nil), a.providers...)
			createdOverride := false
			for i := range next {
				if next[i].Name == req.Name {
					next[i].BaseURL = req.BaseURL
					if req.APIKey != "" {
						next[i].APIKey = req.APIKey
					}
					if req.Name == "shared-b" {
						createdOverride = true
					}
				}
			}
			return &ProviderManageResult{
				Providers:            next,
				ActiveProvider:       a.active,
				EditedName:           req.Name,
				CreatedLocalOverride: createdOverride,
			}, nil
		},
		func([]string, string) (*ProviderManageResult, error) {
			t.Fatal("unexpected delete callback during edit test")
			return nil, nil
		},
	)

	// 1. Open menu: must have no per-API buttons and no secrets.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage", nil), nil)
	menuCard := p.repliedCards[len(p.repliedCards)-1]
	if cardContainsPerAPIButtons(menuCard, "local-a", "shared-b") {
		t.Fatal("manage menu generated per-API buttons")
	}

	// 2. Open edit selector form.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
	selectCard := p.repliedCards[len(p.repliedCards)-1]
	if cardContainsPerAPIButtons(selectCard, "local-a", "shared-b") {
		t.Fatal("edit selector generated per-API buttons")
	}
	selectForm := providerFormFromCard(t, selectCard)
	if !selectForm.StackButtons || len(selectForm.Fields) != 1 || selectForm.Fields[0].Multi || len(selectForm.Fields[0].Options) != 2 {
		t.Fatalf("unexpected edit selector form: %+v", selectForm)
	}

	// 3. Select shared-b -> opens edit URL/Key form with shared-scope notice and NO secret echo.
	sharedOpt := optionValueForLabel(t, selectForm.Fields[0], "shared-b")
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
		ID:     selectForm.ID,
		Values: map[string]string{"provider": sharedOpt},
	}), []string{"edit-select"})

	editCard := p.repliedCards[len(p.repliedCards)-1]
	editForm := providerFormFromCard(t, editCard)
	if editForm.ID == selectForm.ID || !editForm.StackButtons || len(editForm.Fields) != 3 {
		t.Fatalf("unexpected edit form: %+v", editForm)
	}
	if editForm.Fields[2].Name != "sync" || editForm.Fields[2].DefaultValue != "local" {
		t.Fatal("cross-instance editing must be explicit opt-in")
	}
	urlField, keyField := editForm.Fields[0], editForm.Fields[1]
	if urlField.Name != "base_url" || urlField.DefaultValue != "https://shared-b.invalid/v1" || !urlField.Required {
		t.Fatalf("unexpected base_url field: %+v", urlField)
	}
	if keyField.Name != "api_key" || !keyField.Secret || keyField.DefaultValue != "" || keyField.Required {
		t.Fatalf("api_key field must be optional secret with empty default: %+v", keyField)
	}
	editText := editCard.RenderText()
	if !strings.Contains(editText, "project-local override") || !strings.Contains(editText, "peer-proj") {
		t.Fatalf("edit card missing shared provider scope notice: %s", editText)
	}
	if strings.Contains(editText, "fixture-secret-a") || strings.Contains(editText, "fixture-secret-b") {
		t.Fatal("edit card echoed secret API key")
	}

	// 4. Submit with blank API key -> preserves existing key & creates local override.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
		ID: editForm.ID,
		Values: map[string]string{
			"base_url": " https://override-b.invalid/v2 \n",
			"api_key":  "   ",
		},
	}), []string{"edit-submit"})

	if len(receivedReqs) != 1 || receivedReqs[0].Name != "shared-b" || receivedReqs[0].BaseURL != "https://override-b.invalid/v2" || receivedReqs[0].APIKey != "" || receivedReqs[0].ExpectedRevision != "rev-edit-1" {
		t.Fatalf("unexpected edit request: %+v", receivedReqs)
	}
	if a.providers[1].APIKey != "fixture-secret-b" || a.providers[1].BaseURL != "https://override-b.invalid/v2" || a.active != "local-a" {
		t.Fatalf("blank-key edit did not preserve key or corrupted runtime: %+v active=%q", a.providers, a.active)
	}
	savedCard := p.repliedCards[len(p.repliedCards)-1]
	savedText := savedCard.RenderText()
	if !strings.Contains(savedText, "Updated provider **shared-b**") ||
		!strings.Contains(savedText, "Existing API key was preserved") ||
		!strings.Contains(savedText, "project-local override") {
		t.Fatalf("unexpected edit result summary: %s", savedText)
	}

	// 5. Edit active local-a with a new API key -> retires live process & preserves history, never leaks key.
	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider("local-a")
	session.SetAgentSessionID("live-sid-1", "test")
	session.AddHistory("user", "keep my history")
	live := newControllableSession("live-sid-1")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live}
	retry := e.beginAutoRetry("edit-active", session, e.sessions)

	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
	selectForm2 := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
	localOpt := optionValueForLabel(t, selectForm2.Fields[0], "local-a")
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
		ID:     selectForm2.ID,
		Values: map[string]string{"provider": localOpt},
	}), []string{"edit-select"})
	editCard2 := p.repliedCards[len(p.repliedCards)-1]
	if !strings.Contains(editCard2.RenderText(), "reconnect active sessions") {
		t.Fatalf("active edit form missing reconnect notice: %s", editCard2.RenderText())
	}
	editForm2 := providerFormFromCard(t, editCard2)

	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
		ID: editForm2.ID,
		Values: map[string]string{
			"base_url": "https://local-a-new.invalid/v2",
			"api_key":  "fixture-brand-new-secret",
		},
	}), []string{"edit-submit"})

	if a.GetActiveProvider() == nil || a.GetActiveProvider().BaseURL != "https://local-a-new.invalid/v2" ||
		a.GetActiveProvider().APIKey != "fixture-brand-new-secret" {
		t.Fatalf("active provider not refreshed in runtime: %+v", a.GetActiveProvider())
	}
	if !live.closeFinished.Load() || retry.ctx.Err() == nil || session.GetAgentSessionID() != "" || len(session.GetHistory(0)) != 1 {
		t.Fatal("editing active provider failed to retire live process/retry or lost session history")
	}

	allOutput := logs.String() + "\n" + strings.Join(p.getSent(), "\n")
	for _, c := range p.repliedCards {
		allOutput += "\n" + c.RenderText()
	}
	for _, secret := range []string{"fixture-secret-a", "fixture-secret-b", "fixture-brand-new-secret", "rev-edit-1"} {
		if strings.Contains(allOutput, secret) {
			t.Fatalf("secret or revision %q leaked into cards, replies, or logs", secret)
		}
	}
}

func TestProviderManageBatchDeletePreviewAndAtomicApply(t *testing.T) {
	e, a, p := providerFormEngine(t)
	a.providers = []ProviderConfig{
		{Name: "active-local", BaseURL: "https://a.invalid/v1", APIKey: "secret-a"},
		{Name: "shared-ref", BaseURL: "https://s.invalid/v1", APIKey: "secret-s"},
		{Name: "backup-local", BaseURL: "https://b.invalid/v1", APIKey: "secret-b"},
	}
	a.active = "active-local"

	e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	ws := e.workspacePool.GetOrCreate(t.TempDir())
	wsAgent := &stubProviderAgent{providers: append([]ProviderConfig(nil), a.providers...), active: "shared-ref"}
	ws.agent = wsAgent
	ws.sessions = NewSessionManager(filepath.Join(t.TempDir(), "ws-sessions.json"))

	mainSession := e.sessions.GetOrCreateActive("test:chat:owner")
	mainSession.SetActiveProvider("active-local")
	mainSession.SetAgentSessionID("main-sid", "test")
	mainSession.AddHistory("user", "main history")

	wsSession := ws.sessions.GetOrCreateActive("test:chat:owner")
	wsSession.SetActiveProvider("shared-ref")
	wsSession.SetAgentSessionID("ws-sid", "test")
	wsSession.AddHistory("user", "ws history")

	live := newControllableSession("main-sid")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live}
	retry := e.beginAutoRetry("delete-active", mainSession, e.sessions)

	snap := &ProviderManageSnapshot{
		ProjectName:    "target",
		AgentType:      "codex",
		ActiveProvider: "active-local",
		Revision:       "rev-del-1",
		Items: []ProviderManageItem{
			{Name: "active-local", BaseURL: "https://a.invalid/v1", HasAPIKey: true, Active: true},
			{Name: "shared-ref", BaseURL: "https://s.invalid/v1", HasAPIKey: true, Shared: true, OtherProjects: []string{"other-proj"}},
			{Name: "backup-local", BaseURL: "https://b.invalid/v1", HasAPIKey: true},
		},
	}

	var deleteCalls [][]string
	var deleteRevs []string
	e.SetProviderManageFuncs(
		func() (*ProviderManageSnapshot, error) { return snap, nil },
		func(ProviderEditRequest) (*ProviderManageResult, error) {
			t.Fatal("unexpected edit callback during delete test")
			return nil, nil
		},
		func(names []string, expectedRevision string) (*ProviderManageResult, error) {
			deleteCalls = append(deleteCalls, append([]string(nil), names...))
			deleteRevs = append(deleteRevs, expectedRevision)
			return &ProviderManageResult{
				Providers:      []ProviderConfig{{Name: "backup-local", BaseURL: "https://b.invalid/v1", APIKey: "secret-b"}},
				ActiveProvider: "backup-local",
				Deleted:        names,
				DeletedLocal:   []string{"active-local"},
				UnlinkedShared: []string{"shared-ref"},
				ActiveChanged:  true,
			}, nil
		},
	)

	// 1. Open batch delete multi-select form.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
	selectCard := p.repliedCards[len(p.repliedCards)-1]
	if cardContainsPerAPIButtons(selectCard, "active-local", "shared-ref", "backup-local") {
		t.Fatal("batch delete selector generated per-API buttons")
	}
	selectForm := providerFormFromCard(t, selectCard)
	if !selectForm.StackButtons || len(selectForm.Fields) != 1 || !selectForm.Fields[0].Multi || len(selectForm.Fields[0].Options) != 3 {
		t.Fatalf("unexpected batch delete form: %+v", selectForm)
	}

	// 2. Submit multi-select -> preview card must show names, count, active warning, shared scope notice.
	tokA := optionValueForLabel(t, selectForm.Fields[0], "active-local")
	tokS := optionValueForLabel(t, selectForm.Fields[0], "shared-ref")
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
		ID:     selectForm.ID,
		Values: map[string]string{"providers": tokA + "," + tokS},
	}), []string{"delete-preview"})

	if len(deleteCalls) != 0 {
		t.Fatal("delete callback executed before confirmation")
	}
	previewCard := p.repliedCards[len(p.repliedCards)-1]
	previewForm := providerFormFromCard(t, previewCard)
	if previewForm.ID == selectForm.ID || !previewForm.StackButtons || previewForm.Submit.Type != "danger" {
		t.Fatalf("unexpected delete confirm form: %+v", previewForm)
	}
	previewText := previewCard.RenderText()
	for _, want := range []string{"**2**", "active-local", "shared-ref", "backup-local", "unlinked", "other-proj"} {
		if !strings.Contains(previewText, want) {
			t.Fatalf("delete preview missing %q: %s", want, previewText)
		}
	}

	// 3. Confirm batch delete -> persists once, refreshes main + workspace, retires live process, keeps history.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-confirm", &CardFormSubmission{
		ID: previewForm.ID,
	}), []string{"delete-confirm"})

	if len(deleteCalls) != 1 || !reflect.DeepEqual(deleteCalls[0], []string{"active-local", "shared-ref"}) || len(deleteRevs) != 1 || deleteRevs[0] != "rev-del-1" {
		t.Fatalf("unexpected delete callback calls: %+v revs=%+v", deleteCalls, deleteRevs)
	}
	if strings.Contains(previewText, "rev-del-1") {
		t.Fatal("delete preview card leaked server revision")
	}
	if a.active != "backup-local" || len(a.providers) != 1 || wsAgent.active != "backup-local" || len(wsAgent.providers) != 1 {
		t.Fatalf("runtime providers/workspaces not refreshed: main=%+v/%q ws=%+v/%q", a.providers, a.active, wsAgent.providers, wsAgent.active)
	}
	if !live.closeFinished.Load() || retry.ctx.Err() == nil {
		t.Fatal("batch delete of active provider did not retire live process or cancel auto-retry")
	}
	for _, sm := range []*SessionManager{e.sessions, ws.sessions} {
		s := sm.GetOrCreateActive("test:chat:owner")
		if s.GetActiveProvider() != "backup-local" || s.GetAgentSessionID() != "" || len(s.GetHistory(0)) != 1 {
			t.Fatalf("session state invalid after batch delete: active=%q sid=%q hist=%d", s.GetActiveProvider(), s.GetAgentSessionID(), len(s.GetHistory(0)))
		}
	}
	doneText := p.repliedCards[len(p.repliedCards)-1].RenderText()
	if !strings.Contains(doneText, "Removed **2**") || !strings.Contains(doneText, "Unlinked shared") || !strings.Contains(doneText, "backup-local") {
		t.Fatalf("unexpected delete completion summary: %s", doneText)
	}
}

func TestProviderManageBatchDeleteAllClearsActiveSelection(t *testing.T) {
	e, a, p := providerFormEngine(t)
	a.providers = []ProviderConfig{{Name: "only", BaseURL: "https://only.invalid/v1", APIKey: "secret-only"}}
	a.active = "only"

	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider("only")
	session.SetAgentSessionID("only-sid", "test")
	session.AddHistory("user", "keep history")

	snap := &ProviderManageSnapshot{
		ProjectName:    "target",
		ActiveProvider: "only",
		Items:          []ProviderManageItem{{Name: "only", BaseURL: "https://only.invalid/v1", HasAPIKey: true, Active: true}},
	}
	e.SetProviderManageFuncs(
		func() (*ProviderManageSnapshot, error) { return snap, nil },
		func(ProviderEditRequest) (*ProviderManageResult, error) { return nil, nil },
		func(names []string, _ string) (*ProviderManageResult, error) {
			return &ProviderManageResult{
				Providers:      nil,
				ActiveProvider: "",
				Deleted:        names,
				DeletedLocal:   names,
				ActiveChanged:  true,
			}, nil
		},
	)

	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
	selectForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
	tok := optionValueForLabel(t, selectForm.Fields[0], "only")

	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
		ID:     selectForm.ID,
		Values: map[string]string{"providers": tok},
	}), []string{"delete-preview"})
	previewCard := p.repliedCards[len(p.repliedCards)-1]
	if !strings.Contains(previewCard.RenderText(), "no providers will remain") {
		t.Fatalf("expected clear-active warning in preview: %s", previewCard.RenderText())
	}
	previewForm := providerFormFromCard(t, previewCard)

	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-confirm", &CardFormSubmission{
		ID: previewForm.ID,
	}), []string{"delete-confirm"})

	if len(a.providers) != 0 || a.GetActiveProvider() != nil || session.GetActiveProvider() != "" || session.GetAgentSessionID() != "" || len(session.GetHistory(0)) != 1 {
		t.Fatalf("deleting all providers did not cleanly clear selection while preserving history: providers=%d active=%+v sessActive=%q sid=%q",
			len(a.providers), a.GetActiveProvider(), session.GetActiveProvider(), session.GetAgentSessionID())
	}
}

func TestProviderManagePersistenceFailureLeavesRuntimeUntouchedAndDoesNotLeakSecrets(t *testing.T) {
	e, a, p := providerFormEngine(t)
	a.providers = []ProviderConfig{{Name: "existing", BaseURL: "https://existing.invalid/v1", APIKey: "fixture-old-secret"}}
	a.active = "existing"

	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider("existing")
	session.SetAgentSessionID("keep-sid", "test")
	session.AddHistory("user", "keep history")
	live := newControllableSession("keep-sid")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live}

	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	snap := &ProviderManageSnapshot{
		ProjectName:    "target",
		ActiveProvider: "existing",
		Items:          []ProviderManageItem{{Name: "existing", BaseURL: "https://existing.invalid/v1", HasAPIKey: true, Active: true}},
	}

	editFail := true
	deleteFail := true
	editCalls, deleteCalls := 0, 0
	e.SetProviderManageFuncs(
		func() (*ProviderManageSnapshot, error) { return snap, nil },
		func(req ProviderEditRequest) (*ProviderManageResult, error) {
			editCalls++
			if editFail {
				return nil, errors.New("disk write failed fixture-fail-secret")
			}
			return &ProviderManageResult{
				Providers:      []ProviderConfig{{Name: "existing", BaseURL: req.BaseURL, APIKey: req.APIKey}},
				ActiveProvider: "existing",
				EditedName:     "existing",
			}, nil
		},
		func(names []string, _ string) (*ProviderManageResult, error) {
			deleteCalls++
			if deleteFail {
				return nil, errors.New("disk write failed fixture-delete-secret")
			}
			return &ProviderManageResult{
				Providers:      nil,
				ActiveProvider: "",
				Deleted:        names,
				ActiveChanged:  true,
			}, nil
		},
	)

	// 1. Edit save failure must not mutate runtime, retire session, or leak secret; form stays retryable.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
	selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
	tok := optionValueForLabel(t, selForm.Fields[0], "existing")
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
		ID:     selForm.ID,
		Values: map[string]string{"provider": tok},
	}), []string{"edit-select"})
	editForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

	p.clearSent()
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
		ID: editForm.ID,
		Values: map[string]string{
			"base_url": "https://new.invalid/v1",
			"api_key":  "fixture-fail-secret",
		},
	}), []string{"edit-submit"})

	if editCalls != 1 || a.providers[0].BaseURL != "https://existing.invalid/v1" || a.providers[0].APIKey != "fixture-old-secret" ||
		session.GetAgentSessionID() != "keep-sid" || live.closeFinished.Load() {
		t.Fatal("failed edit mutated runtime or retired live session")
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "unchanged") {
		t.Fatalf("expected atomic failure feedback, got %v", p.getSent())
	}
	if strings.Contains(logs.String()+strings.Join(p.getSent(), "\n"), "fixture-fail-secret") {
		t.Fatal("failed edit leaked secret into logs or reply")
	}

	// Retry same form after disk recovers -> succeeds!
	editFail = false
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
		ID: editForm.ID,
		Values: map[string]string{
			"base_url": "https://new.invalid/v1",
			"api_key":  "fixture-recovered-secret",
		},
	}), []string{"edit-submit"})
	if editCalls != 2 || a.providers[0].BaseURL != "https://new.invalid/v1" || a.providers[0].APIKey != "fixture-recovered-secret" {
		t.Fatal("same edit form could not retry after transient save failure")
	}

	// 2. Delete save failure must not mutate runtime or leak secret.
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
	delSelForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
	delTok := optionValueForLabel(t, delSelForm.Fields[0], "existing")
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
		ID:     delSelForm.ID,
		Values: map[string]string{"providers": delTok},
	}), []string{"delete-preview"})
	delConfirmForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

	p.clearSent()
	e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-confirm", &CardFormSubmission{
		ID: delConfirmForm.ID,
	}), []string{"delete-confirm"})

	if deleteCalls != 1 || len(a.providers) != 1 || a.active != "existing" {
		t.Fatal("failed batch delete mutated runtime")
	}
	if strings.Contains(logs.String()+strings.Join(p.getSent(), "\n"), "fixture-delete-secret") {
		t.Fatal("failed delete leaked secret into logs or reply")
	}
}

func TestProviderManageSecurityStaleCardsTTLCancelAndAuthorization(t *testing.T) {
	newSetup := func(t *testing.T) (*Engine, *stubProviderAgent, *providerFormPlatform, *int, *int) {
		t.Helper()
		e, a, p := providerFormEngine(t)
		a.providers = []ProviderConfig{
			{Name: "one", BaseURL: "https://one.invalid/v1", APIKey: "key-one"},
			{Name: "two", BaseURL: "https://two.invalid/v1", APIKey: "key-two"},
		}
		a.active = "one"
		snap := &ProviderManageSnapshot{
			ProjectName:    "target",
			ActiveProvider: "one",
			Items: []ProviderManageItem{
				{Name: "one", BaseURL: "https://one.invalid/v1", HasAPIKey: true, Active: true},
				{Name: "two", BaseURL: "https://two.invalid/v1", HasAPIKey: true},
			},
		}
		editCalls, deleteCalls := 0, 0
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return snap, nil },
			func(req ProviderEditRequest) (*ProviderManageResult, error) {
				editCalls++
				return &ProviderManageResult{Providers: a.providers, ActiveProvider: a.active, EditedName: req.Name}, nil
			},
			func(names []string, _ string) (*ProviderManageResult, error) {
				deleteCalls++
				return &ProviderManageResult{Providers: a.providers[1:], ActiveProvider: "two", Deleted: names, ActiveChanged: true}, nil
			},
		)
		return e, a, p, &editCalls, &deleteCalls
	}

	// Authorization / capability rejections on open.
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{
			name: "empty user",
			run: func(t *testing.T) {
				e, _, p, _, _ := newSetup(t)
				e.cmdProviderManage(p, providerManageTestMsg("", "/provider manage edit", nil), []string{"edit"})
				if len(p.repliedCards) != 0 || len(e.providerManageForms) != 0 {
					t.Fatal("empty user opened manage form")
				}
			},
		},
		{
			name: "empty session",
			run: func(t *testing.T) {
				e, _, p, _, _ := newSetup(t)
				msg := providerManageTestMsg("owner", "/provider manage edit", nil)
				msg.SessionKey = ""
				e.cmdProviderManage(p, msg, []string{"edit"})
				if len(p.repliedCards) != 0 || len(e.providerManageForms) != 0 {
					t.Fatal("empty session opened manage form")
				}
			},
		},
		{
			name: "non-admin",
			run: func(t *testing.T) {
				e, _, p, _, _ := newSetup(t)
				e.cmdProviderManage(p, providerManageTestMsg("guest", "/provider manage edit", nil), []string{"edit"})
				if len(p.repliedCards) != 0 || len(e.providerManageForms) != 0 {
					t.Fatal("non-admin opened manage form")
				}
			},
		},
		{
			name: "disabled command",
			run: func(t *testing.T) {
				e, _, p, _, _ := newSetup(t)
				e.SetDisabledCommands([]string{"provider"})
				e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
				if len(p.repliedCards) != 0 || len(e.providerManageForms) != 0 {
					t.Fatal("disabled provider command opened manage form")
				}
			},
		},
		{
			name: "unsupported platform",
			run: func(t *testing.T) {
				e, _, p := providerMenuEngine(t)
				e.SetProviderManageFuncs(
					func() (*ProviderManageSnapshot, error) { return &ProviderManageSnapshot{}, nil },
					func(ProviderEditRequest) (*ProviderManageResult, error) { return nil, nil },
					func([]string, string) (*ProviderManageResult, error) { return nil, nil },
				)
				e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
				if len(p.repliedCards) != 0 || len(e.providerManageForms) != 0 || len(p.getSent()) == 0 {
					t.Fatal("unsupported platform did not reject gracefully")
				}
			},
		},
		{
			name: "callbacks unwired",
			run: func(t *testing.T) {
				e, _, p := providerFormEngine(t)
				e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage", nil), nil)
				if len(p.repliedCards) != 0 || len(p.getSent()) == 0 {
					t.Fatal("unwired callbacks did not report unavailable")
				}
			},
		},
	} {
		t.Run(tc.name, tc.run)
	}

	// Submission security & stale-card scenarios.
	for _, scenario := range []string{
		"other-user", "other-chat", "revoked-admin", "disabled",
		"expired", "missing-id", "stale-old-step", "cross-step",
		"superseded", "cancel", "replay",
	} {
		t.Run("submit/"+scenario, func(t *testing.T) {
			e, _, p, editCalls, deleteCalls := newSetup(t)
			e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
			selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
			tok := optionValueForLabel(t, selForm.Fields[0], "one")

			e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
				ID:     selForm.ID,
				Values: map[string]string{"provider": tok},
			}), []string{"edit-select"})
			editForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

			msg := providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
				ID:     editForm.ID,
				Values: map[string]string{"base_url": "https://changed.invalid/v1", "api_key": ""},
			})
			action := "edit-submit"

			switch scenario {
			case "other-user":
				e.SetAdminFrom("owner,other")
				msg.UserID = "other"
			case "other-chat":
				msg.SessionKey = "test:other-chat:owner"
			case "revoked-admin":
				e.SetAdminFrom("other")
			case "disabled":
				e.SetDisabledCommands([]string{"provider"})
			case "expired":
				scope := providerImportScope{platform: "test", session: msg.SessionKey, user: msg.UserID}
				st := e.providerManageForms[scope]
				st.expires = time.Now().Add(-time.Second)
				e.providerManageForms[scope] = st
			case "missing-id":
				msg.Form.ID = ""
			case "stale-old-step":
				// Attempt to reuse step-1 select card after step-2 edit form opened.
				msg.Form.ID = selForm.ID
				msg.Form.Values = map[string]string{"provider": tok}
				action = "edit-select"
			case "cross-step":
				// Attempt delete-confirm using an edit-form ID.
				action = "delete-confirm"
			case "superseded":
				// Opening batch delete invalidates the earlier edit form.
				e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
			case "cancel":
				e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage cancel", &CardFormSubmission{ID: editForm.ID}), []string{"cancel"})
			case "replay":
				e.cmdProviderManage(p, msg, []string{"edit-submit"})
			}

			beforeEdit := *editCalls
			beforeDelete := *deleteCalls
			beforeCards := len(p.repliedCards)
			p.clearSent()

			e.cmdProviderManage(p, msg, []string{action})

			if *editCalls != beforeEdit || *deleteCalls != beforeDelete || len(p.repliedCards) != beforeCards {
				t.Fatalf("scenario %s allowed stale/unauthorized action (edit=%d->%d delete=%d->%d cards=%d->%d)",
					scenario, beforeEdit, *editCalls, beforeDelete, *deleteCalls, beforeCards, len(p.repliedCards))
			}
			if len(p.getSent()) == 0 {
				t.Fatalf("scenario %s produced no rejection feedback", scenario)
			}
		})
	}

	// Stale snapshot when target provider disappears between open and select/preview.
	t.Run("stale-snapshot-disappeared", func(t *testing.T) {
		e, _, p := providerFormEngine(t)
		currentSnap := &ProviderManageSnapshot{
			ProjectName: "target",
			Items:       []ProviderManageItem{{Name: "vanished", BaseURL: "https://v.invalid/v1", HasAPIKey: true}},
		}
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return currentSnap, nil },
			func(ProviderEditRequest) (*ProviderManageResult, error) { t.Fatal("unexpected edit"); return nil, nil },
			func([]string, string) (*ProviderManageResult, error) { t.Fatal("unexpected delete"); return nil, nil },
		)

		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
		delForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		tok := optionValueForLabel(t, delForm.Fields[0], "vanished")

		// Provider disappears externally before user submits preview.
		currentSnap = &ProviderManageSnapshot{ProjectName: "target", Items: nil}
		p.clearSent()
		beforeCards := len(p.repliedCards)
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
			ID:     delForm.ID,
			Values: map[string]string{"providers": tok},
		}), []string{"delete-preview"})

		if len(p.repliedCards) != beforeCards || !strings.Contains(strings.Join(p.getSent(), "\n"), "changed") {
			t.Fatalf("expected stale snapshot rejection, got cards=%d->%d sent=%v", beforeCards, len(p.repliedCards), p.getSent())
		}
	})
}

func TestProviderManageConcurrentSubmitExecutesOnce(t *testing.T) {
	t.Run("concurrent-edit-submit", func(t *testing.T) {
		e, a, p := providerFormEngine(t)
		snap := &ProviderManageSnapshot{
			ProjectName:    "target",
			ActiveProvider: "existing",
			Items:          []ProviderManageItem{{Name: "existing", BaseURL: "https://existing.invalid/v1", HasAPIKey: true, Active: true}},
		}
		var calls atomic.Int32
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return snap, nil },
			func(req ProviderEditRequest) (*ProviderManageResult, error) {
				calls.Add(1)
				return &ProviderManageResult{Providers: a.providers, ActiveProvider: a.active, EditedName: req.Name}, nil
			},
			func([]string, string) (*ProviderManageResult, error) { return nil, nil },
		)

		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
		selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		tok := optionValueForLabel(t, selForm.Fields[0], "existing")
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
			ID:     selForm.ID,
			Values: map[string]string{"provider": tok},
		}), []string{"edit-select"})
		editForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

		scope := providerImportScope{platform: "test", session: "test:chat:owner", user: "owner"}
		cb := e.providerManageCallbacksSnapshot()
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.applyProviderManageEdit(scope, &CardFormSubmission{
					ID:     editForm.ID,
					Values: map[string]string{"base_url": "https://concurrent.invalid/v1", "api_key": ""},
				}, cb)
			}()
		}
		wg.Wait()
		if calls.Load() != 1 {
			t.Fatalf("concurrent edit-submit persisted %d times, want 1", calls.Load())
		}
	})

	t.Run("concurrent-delete-confirm", func(t *testing.T) {
		e, _, p := providerFormEngine(t)
		snap := &ProviderManageSnapshot{
			ProjectName:    "target",
			ActiveProvider: "existing",
			Items:          []ProviderManageItem{{Name: "existing", BaseURL: "https://existing.invalid/v1", HasAPIKey: true, Active: true}},
		}
		var calls atomic.Int32
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return snap, nil },
			func(ProviderEditRequest) (*ProviderManageResult, error) { return nil, nil },
			func(names []string, _ string) (*ProviderManageResult, error) {
				calls.Add(1)
				return &ProviderManageResult{Providers: nil, ActiveProvider: "", Deleted: names, ActiveChanged: true}, nil
			},
		)

		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
		selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		tok := optionValueForLabel(t, selForm.Fields[0], "existing")
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
			ID:     selForm.ID,
			Values: map[string]string{"providers": tok},
		}), []string{"delete-preview"})
		confirmForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

		scope := providerImportScope{platform: "test", session: "test:chat:owner", user: "owner"}
		cb := e.providerManageCallbacksSnapshot()
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.applyProviderManageDelete(scope, &CardFormSubmission{ID: confirmForm.ID}, cb)
			}()
		}
		wg.Wait()
		if calls.Load() != 1 {
			t.Fatalf("concurrent delete-confirm persisted %d times, want 1", calls.Load())
		}
	})
}

func TestProviderManageEditValidationAndNonActivePreservesLiveSession(t *testing.T) {
	// URL & optional key validation boundaries.
	for _, tc := range []struct {
		name   string
		values map[string]string
		want   MsgKey
	}{
		{"empty url", map[string]string{"base_url": "", "api_key": ""}, MsgProviderFormURLInvalid},
		{"file scheme", map[string]string{"base_url": "file:///etc/passwd"}, MsgProviderFormURLInvalid},
		{"userinfo in url", map[string]string{"base_url": "https://u:p@example.com/v1"}, MsgProviderFormURLInvalid},
		{"query in url", map[string]string{"base_url": "https://example.com/v1?k=1"}, MsgProviderFormURLInvalid},
		{"fragment in url", map[string]string{"base_url": "https://example.com/v1#x"}, MsgProviderFormURLInvalid},
		{"space in key", map[string]string{"base_url": "https://example.com/v1", "api_key": "sk bad"}, MsgProviderFormKeyInvalid},
		{"newline in key", map[string]string{"base_url": "https://example.com/v1", "api_key": "sk\nbad"}, MsgProviderFormKeyInvalid},
		{"oversized key", map[string]string{"base_url": "https://example.com/v1", "api_key": strings.Repeat("k", 1001)}, MsgProviderFormKeyInvalid},
		{"valid blank key", map[string]string{"base_url": " https://example.com/v1 ", "api_key": "  "}, ""},
		{"valid new key", map[string]string{"base_url": "https://example.com/v1", "api_key": " sk-valid "}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, got := validateProviderManageEdit(tc.values)
			if got != tc.want {
				t.Fatalf("validateProviderManageEdit(%+v) = %q, want %q", tc.values, got, tc.want)
			}
		})
	}

	// Editing/deleting an UNUSED provider updates runtime list without disturbing active live process.
	e, a, _ := providerFormEngine(t)
	a.providers = []ProviderConfig{
		{Name: "active", BaseURL: "https://active.invalid/v1", APIKey: "k1"},
		{Name: "unused", BaseURL: "https://unused.invalid/v1", APIKey: "k2"},
	}
	a.active = "active"

	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetActiveProvider("active")
	session.SetAgentSessionID("keep-live-sid", "test")
	live := newControllableSession("keep-live-sid")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live}

	e.publishManagedProviders(&ProviderManageResult{
		Providers:      []ProviderConfig{{Name: "active", BaseURL: "https://active.invalid/v1", APIKey: "k1"}},
		ActiveProvider: "active",
		Deleted:        []string{"unused"},
	}, []string{"unused"})

	if len(a.providers) != 1 || a.active != "active" || session.GetAgentSessionID() != "keep-live-sid" || live.closeFinished.Load() {
		t.Fatal("deleting an unused provider unnecessarily retired an unrelated active live session")
	}
}

func TestProviderManageTranslationsAndCommandMatcher(t *testing.T) {
	langs := []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish}
	if len(providerManageMessages) == 0 {
		t.Fatal("providerManageMessages is empty")
	}
	for key, translations := range providerManageMessages {
		for _, lang := range langs {
			if strings.TrimSpace(translations[lang]) == "" {
				t.Fatalf("missing %s translation for %s", lang, key)
			}
		}
	}

	e, _, _ := providerFormEngine(t)
	for _, lang := range langs {
		e.i18n.SetLang(lang)
		if got := e.providerManageT(MsgProviderManageMenuTitle); got == "" || got == string(MsgProviderManageMenuTitle) {
			t.Fatalf("providerManageT failed for lang %s: %q", lang, got)
		}
	}

	for _, tc := range []struct {
		cmd  string
		want bool
	}{
		{"/provider manage", true},
		{"/provider manage edit", true},
		{"/provider manage edit-select", true},
		{"/provider manage edit-submit", true},
		{"/provider manage delete", true},
		{"/provider manage delete-preview", true},
		{"/provider manage delete-confirm", true},
		{"/provider manage cancel", true},
		{"/pro manage edit", true},
		{"/provider new", false},
		{"/provider list", false},
		{"/help manage", false},
		{"plain text", false},
	} {
		if got := isProviderManageCommand(tc.cmd); got != tc.want {
			t.Fatalf("isProviderManageCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestProviderManageScopedWorkspaceRetirementPreservesUnaffectedWorkspace(t *testing.T) {
	setupTwoWorkspaces := func(t *testing.T) (
		e *Engine,
		mainAgent, ws1Agent, ws2Agent *stubProviderAgent,
		mainSess, ws1Sess, ws2Sess *Session,
		mainLive, ws1Live, ws2Live *controllableAgentSession,
		mainRetry, ws1Retry, ws2Retry *autoRetryRun,
	) {
		t.Helper()
		e, mainAgent, _ = providerFormEngine(t)
		initial := []ProviderConfig{
			{Name: "prov-a", BaseURL: "https://a.invalid/v1", APIKey: "key-a"},
			{Name: "prov-b", BaseURL: "https://b.invalid/v1", APIKey: "key-b"},
		}
		mainAgent.providers = append([]ProviderConfig(nil), initial...)
		mainAgent.active = "prov-b"

		e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
		ws1Dir := t.TempDir()
		ws2Dir := t.TempDir()
		ws1 := e.workspacePool.GetOrCreate(ws1Dir)
		ws2 := e.workspacePool.GetOrCreate(ws2Dir)

		ws1Agent = &stubProviderAgent{providers: append([]ProviderConfig(nil), initial...), active: "prov-a"}
		ws2Agent = &stubProviderAgent{providers: append([]ProviderConfig(nil), initial...), active: "prov-b"}
		ws1.agent = ws1Agent
		ws2.agent = ws2Agent
		ws1.sessions = NewSessionManager(filepath.Join(t.TempDir(), "ws1.json"))
		ws2.sessions = NewSessionManager(filepath.Join(t.TempDir(), "ws2.json"))

		// Deliberately share the same userKey across main, ws1, and ws2 to verify exact manager/workspace scoping.
		const userKey = "test:chat:owner"
		mainSess = e.sessions.GetOrCreateActive(userKey)
		mainSess.SetActiveProvider("prov-b")
		mainSess.SetAgentSessionID("sid-main", "test")
		mainSess.AddHistory("user", "main history")

		ws1Sess = ws1.sessions.GetOrCreateActive(userKey)
		ws1Sess.SetActiveProvider("prov-a")
		ws1Sess.SetAgentSessionID("sid-ws1", "test")
		ws1Sess.AddHistory("user", "ws1 history")

		ws2Sess = ws2.sessions.GetOrCreateActive(userKey)
		ws2Sess.SetActiveProvider("prov-b")
		ws2Sess.SetAgentSessionID("sid-ws2", "test")
		ws2Sess.AddHistory("user", "ws2 history")

		mainLive = newControllableSession("sid-main")
		ws1Live = newControllableSession("sid-ws1")
		ws2Live = newControllableSession("sid-ws2")

		e.interactiveStates[userKey] = &interactiveState{agentSession: mainLive, agent: mainAgent, busySession: mainSess}
		e.interactiveStates[ws1.workspace+":"+userKey] = &interactiveState{agentSession: ws1Live, agent: ws1Agent, workspaceDir: ws1.workspace, busySession: ws1Sess}
		e.interactiveStates[ws2.workspace+":"+userKey] = &interactiveState{agentSession: ws2Live, agent: ws2Agent, workspaceDir: ws2.workspace, busySession: ws2Sess}

		mainRetry = e.beginAutoRetry(userKey, mainSess, e.sessions)
		ws1Retry = e.beginAutoRetry(ws1.workspace+":"+userKey, ws1Sess, ws1.sessions)
		ws2Retry = e.beginAutoRetry(ws2.workspace+":"+userKey, ws2Sess, ws2.sessions)
		return
	}

	t.Run("edit prov-a retires only ws1 and preserves ws2 and main", func(t *testing.T) {
		e, mainAgent, ws1Agent, ws2Agent, mainSess, ws1Sess, ws2Sess, mainLive, ws1Live, ws2Live, mainRetry, ws1Retry, ws2Retry := setupTwoWorkspaces(t)

		reconnected := e.publishManagedProviders(&ProviderManageResult{
			Providers: []ProviderConfig{
				{Name: "prov-a", BaseURL: "https://a-new.invalid/v2", APIKey: "key-a-new"},
				{Name: "prov-b", BaseURL: "https://b.invalid/v1", APIKey: "key-b"},
			},
			ActiveProvider: "prov-b",
			EditedName:     "prov-a",
		}, []string{"prov-a"})

		if !reconnected {
			t.Fatal("expected reconnected=true when ws1 uses edited prov-a")
		}
		if ws1Agent.GetActiveProvider() == nil || ws1Agent.GetActiveProvider().BaseURL != "https://a-new.invalid/v2" ||
			!ws1Live.closeFinished.Load() || ws1Retry.ctx.Err() == nil || ws1Sess.GetAgentSessionID() != "" || len(ws1Sess.GetHistory(0)) != 1 {
			t.Fatal("affected ws1 session was not retired or lost history")
		}
		if ws2Agent.active != "prov-b" || len(ws2Agent.providers) != 2 ||
			ws2Live.closeFinished.Load() || ws2Retry.ctx.Err() != nil || ws2Sess.GetAgentSessionID() != "sid-ws2" || ws2Sess.GetActiveProvider() != "prov-b" {
			t.Fatal("unaffected ws2 session/process/retry was disturbed")
		}
		if mainAgent.active != "prov-b" || mainLive.closeFinished.Load() || mainRetry.ctx.Err() != nil || mainSess.GetAgentSessionID() != "sid-main" {
			t.Fatal("unaffected main session/process/retry was disturbed")
		}
	})

	t.Run("delete prov-a retires only ws1 and preserves ws2 and main", func(t *testing.T) {
		e, mainAgent, ws1Agent, ws2Agent, mainSess, ws1Sess, ws2Sess, mainLive, ws1Live, ws2Live, mainRetry, ws1Retry, ws2Retry := setupTwoWorkspaces(t)

		e.publishManagedProviders(&ProviderManageResult{
			Providers:      []ProviderConfig{{Name: "prov-b", BaseURL: "https://b.invalid/v1", APIKey: "key-b"}},
			ActiveProvider: "prov-b",
			Deleted:        []string{"prov-a"},
		}, []string{"prov-a"})

		if ws1Agent.active != "prov-b" || !ws1Live.closeFinished.Load() || ws1Retry.ctx.Err() == nil ||
			ws1Sess.GetActiveProvider() != "prov-b" || ws1Sess.GetAgentSessionID() != "" || len(ws1Sess.GetHistory(0)) != 1 {
			t.Fatal("affected ws1 session was not switched/retired cleanly")
		}
		if ws2Agent.active != "prov-b" || len(ws2Agent.providers) != 1 ||
			ws2Live.closeFinished.Load() || ws2Retry.ctx.Err() != nil || ws2Sess.GetAgentSessionID() != "sid-ws2" || ws2Sess.GetActiveProvider() != "prov-b" {
			t.Fatal("unaffected ws2 session/process/retry was disturbed by deleting prov-a")
		}
		if mainAgent.active != "prov-b" || mainLive.closeFinished.Load() || mainRetry.ctx.Err() != nil || mainSess.GetAgentSessionID() != "sid-main" {
			t.Fatal("unaffected main session/process/retry was disturbed by deleting prov-a")
		}
	})
}

func TestProviderManageCASRevisionMismatchAndUnsupportedOverride(t *testing.T) {
	t.Run("CAS mismatch on edit and delete invalidates stale form without mutating runtime", func(t *testing.T) {
		e, a, p := providerFormEngine(t)
		a.providers = []ProviderConfig{{Name: "one", BaseURL: "https://one.invalid/v1", APIKey: "key-one"}}
		a.active = "one"

		snap := &ProviderManageSnapshot{
			ProjectName:    "target",
			ActiveProvider: "one",
			Revision:       "rev-stale",
			Items:          []ProviderManageItem{{Name: "one", BaseURL: "https://one.invalid/v1", HasAPIKey: true, Active: true}},
		}
		var sawEditRev, sawDelRev string
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return snap, nil },
			func(req ProviderEditRequest) (*ProviderManageResult, error) {
				sawEditRev = req.ExpectedRevision
				return nil, ErrProviderManageStale
			},
			func(_ []string, expectedRev string) (*ProviderManageResult, error) {
				sawDelRev = expectedRev
				return nil, ErrProviderManageStale
			},
		)

		// Edit CAS failure
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
		selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		tok := optionValueForLabel(t, selForm.Fields[0], "one")
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
			ID:     selForm.ID,
			Values: map[string]string{"provider": tok},
		}), []string{"edit-select"})
		editForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

		p.clearSent()
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
			ID:     editForm.ID,
			Values: map[string]string{"base_url": "https://new.invalid/v1", "api_key": ""},
		}), []string{"edit-submit"})
		if sawEditRev != "rev-stale" || a.providers[0].BaseURL != "https://one.invalid/v1" || len(e.providerManageForms) != 0 {
			t.Fatalf("CAS mismatch on edit did not invalidate form or keep runtime intact: rev=%q forms=%d", sawEditRev, len(e.providerManageForms))
		}
		if !strings.Contains(strings.Join(p.getSent(), "\n"), "changed") {
			t.Fatalf("expected stale config feedback on edit CAS mismatch, got %v", p.getSent())
		}

		// Delete CAS failure
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete", nil), []string{"delete"})
		delSel := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		delTok := optionValueForLabel(t, delSel.Fields[0], "one")
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-preview", &CardFormSubmission{
			ID:     delSel.ID,
			Values: map[string]string{"providers": delTok},
		}), []string{"delete-preview"})
		delConfirm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

		p.clearSent()
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage delete-confirm", &CardFormSubmission{
			ID: delConfirm.ID,
		}), []string{"delete-confirm"})
		if sawDelRev != "rev-stale" || len(a.providers) != 1 || len(e.providerManageForms) != 0 {
			t.Fatalf("CAS mismatch on delete did not invalidate form or keep runtime intact: rev=%q forms=%d", sawDelRev, len(e.providerManageForms))
		}
		if !strings.Contains(strings.Join(p.getSent(), "\n"), "changed") {
			t.Fatalf("expected stale config feedback on delete CAS mismatch, got %v", p.getSent())
		}
	})

	t.Run("unsupported env override surfaces dedicated error without leaking secret or mutating runtime", func(t *testing.T) {
		e, a, p := providerFormEngine(t)
		a.providers = []ProviderConfig{{Name: "bedrock", BaseURL: "https://bedrock.invalid/v1", APIKey: "old-key"}}
		a.active = "bedrock"
		snap := &ProviderManageSnapshot{
			ProjectName:    "target",
			ActiveProvider: "bedrock",
			Revision:       "rev-cloud",
			Items:          []ProviderManageItem{{Name: "bedrock", BaseURL: "https://bedrock.invalid/v1", HasAPIKey: true, Active: true}},
		}
		e.SetProviderManageFuncs(
			func() (*ProviderManageSnapshot, error) { return snap, nil },
			func(ProviderEditRequest) (*ProviderManageResult, error) {
				return nil, ErrProviderManageUnsupportedOverride
			},
			func([]string, string) (*ProviderManageResult, error) { return nil, nil },
		)

		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit", nil), []string{"edit"})
		selForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])
		tok := optionValueForLabel(t, selForm.Fields[0], "bedrock")
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-select", &CardFormSubmission{
			ID:     selForm.ID,
			Values: map[string]string{"provider": tok},
		}), []string{"edit-select"})
		editForm := providerFormFromCard(t, p.repliedCards[len(p.repliedCards)-1])

		p.clearSent()
		e.cmdProviderManage(p, providerManageTestMsg("owner", "/provider manage edit-submit", &CardFormSubmission{
			ID:     editForm.ID,
			Values: map[string]string{"base_url": "https://other.invalid/v1", "api_key": "secret-should-not-leak"},
		}), []string{"edit-submit"})

		reply := strings.Join(p.getSent(), "\n")
		if a.providers[0].BaseURL != "https://bedrock.invalid/v1" || !strings.Contains(reply, "custom environment or cloud overrides") || strings.Contains(reply, "secret-should-not-leak") {
			t.Fatalf("unsupported override feedback/protection failed: reply=%q provider=%+v", reply, a.providers[0])
		}
	})
}
