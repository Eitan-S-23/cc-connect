package core

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func providerTransferEngine(t *testing.T) (*Engine, *stubProviderAgent, *stubMediaPlatform) {
	t.Helper()
	p := &stubMediaPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	a := &stubProviderAgent{providers: []ProviderConfig{{Name: "existing", APIKey: "existing-key"}}, active: "existing"}
	e := NewEngine("target", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	e.SetAdminFrom("owner")
	t.Cleanup(e.cancel)
	return e, a, p
}

func transferMessage(user, content string, data []byte) *Message {
	msg := &Message{SessionKey: "test:chat:" + user, Platform: "test", UserID: user, ReplyCtx: "ctx", Content: content}
	if data != nil {
		msg.Files = []FileAttachment{{FileName: ProviderBundleFileName, Data: data}}
	}
	return msg
}

func TestProviderTransferAuthorizationAndDisabledCommands(t *testing.T) {
	for _, tc := range []struct {
		name, user, content  string
		disabled, attachment bool
	}{
		{name: "export requires admin", user: "guest", content: "/provider export"},
		{name: "abbreviated export requires admin", user: "guest", content: "/pro e"},
		{name: "forward requires admin", user: "guest", attachment: true},
		{name: "disabled export", user: "owner", content: "/provider export", disabled: true},
		{name: "disabled import", user: "owner", attachment: true, disabled: true},
		{name: "force requires admin", user: "guest", content: "/provider import --force"},
		{name: "disabled force", user: "owner", content: "/provider import --force", disabled: true},
		{name: "force attachment requires admin", user: "guest", content: "/provider import --force", attachment: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, p := providerTransferEngine(t)
			called := false
			e.SetProviderTransferFuncs(func() ([]byte, int, error) { called = true; return nil, 1, nil }, func([][]byte) (*ProviderImportResult, error) { called = true; return &ProviderImportResult{}, nil })
			if tc.disabled {
				e.SetDisabledCommands([]string{"provider"})
			}
			msg := transferMessage(tc.user, tc.content, nil)
			if tc.attachment {
				msg.Files = []FileAttachment{{FileName: ProviderBundleFileName, Data: []byte("invalid")}}
			}
			e.ReceiveMessage(p, msg)
			if called || len(p.files) > 0 {
				t.Fatal("unauthorized transfer reached callbacks")
			}
			if len(p.getSent()) != 1 {
				t.Fatal("missing authorization feedback")
			}
		})
	}
}

func TestProviderTransferFailureDoesNotPublishOrLeakSecrets(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) {
		return nil, errors.New("disk error fixture-private-key")
	})
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	e.ReceiveMessage(p, transferMessage("owner", "fixture-private-key", []byte("malformed fixture-private-key")))
	if len(a.providers) != 1 || a.active != "existing" {
		t.Fatal("failed import changed runtime")
	}
	if len(p.getSent()) != 1 || !strings.Contains(p.getSent()[0], "No providers were imported") {
		t.Fatal("failed import reported success")
	}
	if strings.Contains(strings.Join(p.getSent(), "\n")+logs.String(), "fixture-private-key") {
		t.Fatal("transfer exposed secret in log or error")
	}
}

func TestProviderTransferPublishesToWorkspacesWithoutChangingSelection(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	ws := e.workspacePool.GetOrCreate(t.TempDir())
	other := &stubProviderAgent{providers: []ProviderConfig{{Name: "existing"}}, active: "existing"}
	ws.agent = other
	result := &ProviderImportResult{Added: []string{"added"}, Providers: []ProviderConfig{{Name: "inserted-global"}, {Name: "existing"}, {Name: "added"}}}
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) { return result, nil })
	e.ReceiveMessage(p, transferMessage("owner", "<forwarded_messages>file</forwarded_messages>", []byte("bundle")))
	if a.active != "existing" || other.active != "existing" || len(other.providers) != 3 {
		t.Fatal("runtime publication changed selections or missed workspace")
	}
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "1 added, 0 skipped") {
		t.Fatal("missing import report")
	}
}

func TestProviderTransferAttachmentRecognition(t *testing.T) {
	data := []byte(`{"format":"cc-connect-providers","version":1,"providers":[]}`)
	for _, tc := range []struct {
		name   string
		data   []byte
		quoted bool
		want   int
	}{
		{name: ProviderBundleFileName, data: []byte("malformed"), want: 1},
		{name: "cc-connect-providers (1).json", data: data, want: 1},
		{name: "renamed.json", data: data, want: 1},
		{name: ProviderBundleFileName, data: data, quoted: true, want: 0},
		{name: "ordinary.json", data: []byte(`{"name":"report"}`), want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := &Message{Files: []FileAttachment{{FileName: tc.name, Data: tc.data, FromQuote: tc.quoted}}}
			if got := len(providerTransferFiles(msg)); got != tc.want {
				t.Fatalf("recognized=%d want=%d", got, tc.want)
			}
		})
	}
}

func runProviderTransferJourney(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	bundle := []byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":"migrated","api_key":"fixture-key"}]}`)
	imported := false
	e.SetProviderTransferFuncs(func() ([]byte, int, error) { return bundle, 1, nil }, func(data [][]byte) (*ProviderImportResult, error) {
		if len(data) != 1 || !bytes.Equal(data[0], bundle) {
			t.Fatal("forward changed bundle bytes")
		}
		result := &ProviderImportResult{Providers: []ProviderConfig{{Name: "existing"}, {Name: "migrated", APIKey: "fixture-key"}}}
		if imported {
			result.SkippedName = []string{"migrated"}
		} else {
			result.Added = []string{"migrated"}
			imported = true
		}
		return result, nil
	})
	e.ReceiveMessage(p, transferMessage("owner", "/provider export", nil))
	if len(p.files) != 1 || !bytes.Equal(p.files[0].Data, bundle) {
		t.Fatal("export did not deliver portable attachment")
	}
	p.clearSent()
	e.ReceiveMessage(p, &Message{SessionKey: "test:chat:owner", Platform: "test", UserID: "owner", ReplyCtx: "ctx", Files: []FileAttachment{p.files[0]}})
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "1 added, 0 skipped") {
		t.Fatal("forward did not import")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "/provider list", nil))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "migrated") {
		t.Fatal("imported provider is not listed")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "<forwarded_messages>\nforwarded file\n</forwarded_messages>", bundle))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "0 added, 1 skipped") || !strings.Contains(strings.Join(p.getSent(), "\n"), "name already exists") {
		t.Fatal("repeat forward did not report duplicate")
	}
	if a.active != "existing" {
		t.Fatal("import changed active provider")
	}
}

func forceTransferResult() *ProviderImportResult {
	return &ProviderImportResult{Providers: []ProviderConfig{{Name: "new", APIKey: "new-key"}}, ActiveProvider: "new"}
}

func TestProviderForceImportScopeExpiryAndSingleUse(t *testing.T) {
	e, _, p := providerTransferEngine(t)
	e.SetAdminFrom("owner,other")
	normalCalls, forceCalls := 0, 0
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) {
		normalCalls++
		return forceTransferResult(), nil
	})
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) {
		forceCalls++
		return forceTransferResult(), nil
	})
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	for _, msg := range []*Message{
		{SessionKey: "test:chat:owner", Platform: "test", UserID: "other", Files: []FileAttachment{{FileName: ProviderBundleFileName, Data: []byte("bundle")}}},
		{SessionKey: "test:other-chat:owner", Platform: "test", UserID: "owner", Files: []FileAttachment{{FileName: ProviderBundleFileName, Data: []byte("bundle")}}},
	} {
		e.ReceiveMessage(p, msg)
	}
	if forceCalls != 0 || normalCalls != 2 {
		t.Fatal("another user or conversation consumed force authorization")
	}
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("bundle")))
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("bundle")))
	if forceCalls != 1 || normalCalls != 3 {
		t.Fatal("force authorization was not consumed exactly once")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	e.providerTransferMu.Lock()
	e.providerForceImports[providerImportScope{"test", "test:chat:owner", "owner"}] = time.Now().Add(-time.Second)
	e.providerTransferMu.Unlock()
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("bundle")))
	if forceCalls != 1 || normalCalls != 3 || !strings.Contains(strings.Join(p.getSent(), "\n"), "expired") {
		t.Fatal("expired force request imported data or lacked feedback")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --cancel", nil))
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("bundle")))
	if forceCalls != 1 || normalCalls != 4 {
		t.Fatal("cancelled force request remained armed")
	}
}

func TestProviderForceImportExplicitFlagsCannotComeFromForwardOrQuote(t *testing.T) {
	e, _, p := providerTransferEngine(t)
	normalCalls, forceCalls := 0, 0
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) { normalCalls++; return forceTransferResult(), nil })
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { forceCalls++; return forceTransferResult(), nil })
	e.ReceiveMessage(p, transferMessage("owner", "<forwarded_messages>/provider import --force</forwarded_messages>", []byte("bundle")))
	quoted := transferMessage("owner", "", []byte("bundle"))
	quoted.ExtraContent = "/provider import --force"
	e.ReceiveMessage(p, quoted)
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --forceful", []byte("bundle")))
	if forceCalls != 0 || normalCalls != 2 {
		t.Fatal("forwarded text, quote, or unknown flag enabled force")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/pro i --force", []byte("bundle")))
	if forceCalls != 1 {
		t.Fatal("explicit force flag with an attachment was not honored")
	}
}

func TestProviderForceImportFailurePreservesRuntimeAndConsumesAuthorization(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	normalCalls := 0
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) {
		normalCalls++
		return &ProviderImportResult{Providers: a.providers}, nil
	})
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { return nil, errors.New("private-key fixture") })
	session := e.sessions.GetOrCreateActive("test:chat:owner")
	session.SetAgentSessionID("old-session", "test")
	session.SetActiveProvider("existing")
	session.AddHistory("user", "keep history")
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("invalid")))
	replies := strings.Join(p.getSent(), "\n")
	if !strings.Contains(replies, "original providers are unchanged") || strings.Contains(replies, "private-key") {
		t.Fatal("failed force import lacked safe feedback")
	}
	if len(a.providers) != 1 || a.active != "existing" || session.GetAgentSessionID() != "old-session" || len(session.GetHistory(0)) != 1 {
		t.Fatal("failed force import modified runtime/session")
	}
	e.ReceiveMessage(p, transferMessage("owner", "", []byte("bundle")))
	if normalCalls != 1 {
		t.Fatal("failed force request stayed armed")
	}
}

func TestProviderForceImportRefreshesWorkspacesSessionsAndOldProcesses(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	ws := e.workspacePool.GetOrCreate(t.TempDir())
	other := &stubProviderAgent{providers: []ProviderConfig{{Name: "retained", APIKey: "old-key"}}, active: "retained"}
	ws.agent, ws.sessions = other, NewSessionManager(filepath.Join(t.TempDir(), "sessions.json"))
	for _, sm := range []*SessionManager{e.sessions, ws.sessions} {
		s := sm.GetOrCreateActive("test:chat:owner")
		s.SetActiveProvider("removed")
		s.SetAgentSessionID("old-session", "test")
		s.AddHistory("user", "keep history")
	}
	retainedSession := ws.sessions.GetOrCreateActive("test:other:owner")
	retainedSession.SetActiveProvider("retained")
	live := newControllableSession("old-session")
	e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live}
	retry := e.beginAutoRetry("force", e.sessions.GetOrCreateActive("test:chat:owner"), e.sessions)
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) { t.Fatal("unexpected ordinary import"); return nil, nil })
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) {
		return &ProviderImportResult{Providers: []ProviderConfig{{Name: "new", APIKey: "new-key"}, {Name: "retained", APIKey: "changed-key"}}, ActiveProvider: "new"}, nil
	})
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", []byte("bundle")))
	if a.active != "new" || other.active != "retained" || len(other.providers) != 2 || other.GetActiveProvider().APIKey != "changed-key" {
		t.Fatal("replacement did not refresh agents and retain valid selections")
	}
	for _, sm := range []*SessionManager{e.sessions, ws.sessions} {
		s := sm.GetOrCreateActive("test:chat:owner")
		want := "new"
		if s.GetActiveProvider() != want || s.GetAgentSessionID() != "" || len(s.GetHistory(0)) != 1 {
			t.Fatal("session resumed stale provider/process or lost history")
		}
		reloaded := NewSessionManager(sm.StorePath()).GetOrCreateActive("test:chat:owner")
		if reloaded.GetActiveProvider() != want || reloaded.GetAgentSessionID() != "" {
			t.Fatal("replacement selection did not survive restart")
		}
	}
	if retainedSession.GetActiveProvider() != "retained" || !live.closeFinished.Load() || retry.ctx.Err() == nil {
		t.Fatal("replacement failed to retire old process/retry or changed a valid session selection")
	}
}

// 回归：provider 导入替换时，thread-aware 适配器必须保留可校验的会话线程，
// 不再静默清空线程 ID 导致下一轮换新会话；校验失败时才清空 ID 并保留历史。
func TestProviderReplacePreservesThreadForThreadAwareAdapter(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reject     bool
		wantThread string
	}{
		{"validated keeps thread", false, "old-session"},
		{"rejected clears thread", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &stubThreadProviderAgent{stubProviderAgent: stubProviderAgent{
				providers: []ProviderConfig{{Name: "removed", APIKey: "old-key"}},
				active:    "removed",
			}}
			if tc.reject {
				a.validate = func(string, ProviderConfig) error { return errors.New("thread incompatible") }
			}
			e := NewEngine("target", a, []Platform{&stubPlatformEngine{n: "test"}}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
			t.Cleanup(e.cancel)
			session := e.sessions.GetOrCreateActive("test:chat:owner")
			session.SetActiveProvider("removed")
			session.SetAgentSessionID("old-session", "claudecode")
			session.AddHistory("user", "keep history")
			live := newControllableSession("old-session")
			e.interactiveStates["test:chat:owner"] = &interactiveState{agentSession: live, agent: a, busySession: session}

			e.publishReplacedProviders(&ProviderImportResult{
				Providers:      []ProviderConfig{{Name: "new", APIKey: "new-key"}, {Name: "retained", APIKey: "changed-key"}},
				ActiveProvider: "new",
			})

			if a.active != "new" || !live.closeFinished.Load() {
				t.Fatal("replacement did not refresh agent or retire the old credential process")
			}
			if session.GetActiveProvider() != "new" || session.GetAgentSessionID() != tc.wantThread || len(session.GetHistory(0)) != 1 {
				t.Fatalf("replacement provider=%q sid=%q history=%d, want provider=new sid=%q history=1",
					session.GetActiveProvider(), session.GetAgentSessionID(), len(session.GetHistory(0)), tc.wantThread)
			}
		})
	}
}

func TestProviderForceImportConcurrentForwardsConsumeOnce(t *testing.T) {
	e, _, p := providerTransferEngine(t)
	normalCalls, forceCalls := 0, 0
	e.SetProviderTransferFuncs(nil, func([][]byte) (*ProviderImportResult, error) { normalCalls++; return forceTransferResult(), nil })
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { forceCalls++; return forceTransferResult(), nil })
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.cmdProviderImport(p, transferMessage("owner", "", []byte("bundle")))
		}()
	}
	wg.Wait()
	if forceCalls != 1 || normalCalls != 1 {
		t.Fatal("simultaneous forwards reused force authorization")
	}
}

func runProviderForceTransferJourney(t *testing.T) {
	e, a, p := providerTransferEngine(t)
	bundle := []byte(`{"format":"cc-connect-providers","version":1,"providers":[{"name":"new","api_key":"new-key"}]}`)
	e.SetProviderTransferFuncs(func() ([]byte, int, error) { return bundle, 1, nil }, func([][]byte) (*ProviderImportResult, error) {
		return &ProviderImportResult{Providers: a.providers, SkippedName: []string{"new"}}, nil
	})
	e.SetProviderReplaceFunc(func([][]byte) (*ProviderImportResult, error) { return forceTransferResult(), nil })
	e.ReceiveMessage(p, transferMessage("owner", "/provider export", nil))
	if len(p.files) != 1 {
		t.Fatal("export was not delivered")
	}
	e.ReceiveMessage(p, transferMessage("owner", "/provider import --force", nil))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "5 minutes") {
		t.Fatal("missing force scope and expiry feedback")
	}
	p.clearSent()
	e.ReceiveMessage(p, &Message{SessionKey: "test:chat:owner", Platform: "test", UserID: "owner", Files: p.files})
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "exactly 1 providers") {
		t.Fatal("forward did not report replacement")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "/provider list", nil))
	reply := strings.Join(p.getSent(), "\n")
	if !strings.Contains(reply, "new") || strings.Contains(reply, "existing") {
		t.Fatal("old providers remained in the user-visible list")
	}
	p.clearSent()
	e.ReceiveMessage(p, transferMessage("owner", "", bundle))
	if !strings.Contains(strings.Join(p.getSent(), "\n"), "0 added, 1 skipped") {
		t.Fatal("next forward did not return to ordinary import")
	}
}
