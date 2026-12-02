package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Only the executable location is substituted. Resolution, download,
// verification and installation use the production updater and file operations.
type fileURLUpdateService struct {
	u      *releaseUpdater
	target string
	backup string
}

func (s *fileURLUpdateService) Check(current string, pre bool) (*ReleaseInfo, error) {
	return s.u.check(current, pre)
}
func (s *fileURLUpdateService) Install(string) error { return errors.New("no indexed update") }
func (s *fileURLUpdateService) InstallURL(current, address string) (string, error) {
	binary, tag, err := s.u.prepareURLUpdate(current, address, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		tx, err := InstallUpdateTransaction(s.target, binary, tag)
		if err != nil {
			return "", err
		}
		s.backup = tx.Backup()
	} else {
		if err := replaceBinaryAt(s.target, binary, os.Rename); err != nil {
			return "", err
		}
		s.backup = s.target + ".old"
	}
	return tag, nil
}

func runURLUpgradeJourney(t *testing.T) {
	oldVersion := CurrentVersion
	CurrentVersion = urlUpdateCurrent
	t.Cleanup(func() { CurrentVersion = oldVersion })
	f := newURLUpdateFixture(t, runtime.GOOS, runtime.GOARCH, nil)
	target := filepath.Join(t.TempDir(), "cc-connect.exe")
	if err := os.WriteFile(target, []byte("original program"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &fileURLUpdateService{u: f.u, target: target}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("url-upgrade", &stubAgent{}, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	if _, ok := e.releaseUpdates().(releaseURLUpdateService); !ok {
		t.Fatal("engine has no built-in URL update service")
	}
	e.updateService = s
	e.SetAdminFrom("owner")
	address := f.server.URL + "/mirror/opaque?token=it's%2Bsigned"
	send := func(id, user, content string) string {
		p.clearSent()
		e.ReceiveMessage(p, &Message{SessionKey: "test:owner", Platform: "test", MessageID: id, UserID: user, Content: content, ReplyCtx: "ctx"})
		return strings.Join(p.getSent(), "\n")
	}
	assertUntouched := func() {
		t.Helper()
		data, err := os.ReadFile(target)
		if err != nil || string(data) != "original program" {
			t.Fatal("rejected update modified the original executable", err)
		}
		select {
		case <-RestartCh:
			t.Fatal("rejected update queued a restart")
		default:
		}
	}

	if text := send("guest", "guest", "/upgrade "+address); !strings.Contains(text, "admin") {
		t.Fatal("non-admin was allowed to update", text)
	}
	e.SetDisabledCommands([]string{"upgrade"})
	if text := send("disabled", "owner", "/update "+address); !strings.Contains(text, "disabled") {
		t.Fatal("disabled upgrade was accepted", text)
	}
	e.SetDisabledCommands(nil)
	if text := send("bad-args", "owner", "/upgrade "+address+" extra"); !strings.Contains(text, "Usage:") {
		t.Fatal("invalid URL arguments were not explained", text)
	}
	e.SetRestartValidator(func() error { return errors.New("supervisor cannot restart safely") })
	if text := send("restart-guard", "owner", "/upgrade "+address); !strings.Contains(text, "supervisor") {
		t.Fatal("restart validation was skipped", text)
	}
	e.SetRestartValidator(nil)
	assertUntouched()
	if f.requests.Load() != 0 {
		t.Fatal("denied update started network access")
	}

	if text := send("check", "owner", "/upgrade"); !strings.Contains(text, "Already up to date") {
		t.Fatal("fixture should reproduce an unindexed release", text)
	}
	assertUntouched()
	f.corrupt.Store(true)
	if text := send("corrupt", "owner", "/upgrade [Download package]("+address+")"); !strings.Contains(text, "SHA-256") {
		t.Fatal("invalid mirror payload was not reported", text)
	}
	assertUntouched()
	f.corrupt.Store(false)
	text := send("install", "owner", "/update <"+address+">")
	if !strings.Contains(text, urlUpdateTag) || !strings.Contains(text, "installed on disk") || strings.Contains(text, "Update active") {
		t.Fatal("URL update did not return the correct installation receipt", text)
	}
	data, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(data, f.binary) {
		t.Fatal("verified URL archive was not installed", err)
	}
	backup, err := os.ReadFile(s.backup)
	if err != nil || string(backup) != "original program" {
		t.Fatal("original executable backup was not preserved", err)
	}
	if f.lists.Load() != 1 || f.mirrors.Load() != 2 || f.official.Load() != 0 {
		t.Fatal("URL upgrade used the release index or ignored the requested mirror")
	}
	select {
	case req := <-RestartCh:
		if req.SessionKey != "test:owner" || req.Platform != "test" || req.TargetVersion != urlUpdateTag {
			t.Fatal("URL upgrade lost restart receipt identity", req)
		}
	default:
		t.Fatal("successful URL upgrade did not queue a restart")
	}
}
