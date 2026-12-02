package core

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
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
