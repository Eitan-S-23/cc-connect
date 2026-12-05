package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateAuthenticationPersistsAndExplicitAnonymousClears(t *testing.T) {
	dir := t.TempDir()
	if err := saveUpdateAuth(dir, updateAuthToken, "fixture-github-secret"); err != nil {
		t.Fatal(err)
	}
	mode, token, err := loadUpdateAuth(dir)
	if err != nil || mode != updateAuthToken || token != "fixture-github-secret" {
		t.Fatal("saved token did not survive reload")
	}
	if err := saveUpdateAuth(dir, updateAuthAnonymous, ""); err != nil {
		t.Fatal(err)
	}
	mode, token, err = loadUpdateAuth(dir)
	if err != nil || mode != updateAuthAnonymous || token != "" {
		t.Fatal("anonymous mode retained a credential")
	}
	bytes, _ := os.ReadFile(updateAuthPath(dir))
	if strings.Contains(string(bytes), "fixture-github-secret") {
		t.Fatal("clear retained secret")
	}
	if err := os.WriteFile(updateAuthPath(dir), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadUpdateAuth(dir); err == nil {
		t.Fatal("corrupt authentication silently downgraded to anonymous")
	}
}

func TestUpdateTokenOnlyReachesRepositoryAPIAndNeverRedirects(t *testing.T) {
	const token = "fixture-github-secret"
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/repos/owner/repo/releases":
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("API credential missing")
			}
			http.Redirect(w, r, "/cdn/download", http.StatusFound)
		case "/repos/owner/other/releases", "/cdn/download", "/mirror":
			if r.Header.Get("Authorization") != "" {
				t.Error("credential forwarded outside release API")
			}
		default:
			t.Error("unexpected path", r.URL.Path)
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer server.Close()
	u := &releaseUpdater{repository: "owner/repo", apiBase: server.URL + "/repos/", client: server.Client(), token: token}
	for _, path := range []string{"/repos/owner/repo/releases", "/mirror", "/repos/owner/other/releases"} {
		if _, err := u.download(server.URL+path, 4096, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if requests != 4 {
		t.Fatalf("requests=%d", requests)
	}
}

func TestUpdateTokenAssetUsesAuthenticatedAPI(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/releases/assets/41" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Accept") != "application/octet-stream" {
			t.Error("asset did not use authenticated API")
		}
		_, _ = w.Write([]byte("asset"))
	}))
	defer s.Close()
	u := &releaseUpdater{repository: "owner/repo", apiBase: s.URL + "/repos/", client: s.Client(), token: "fixture"}
	data, err := u.downloadAsset(ReleaseAsset{ID: 41}, "https://unrelated.invalid/file", 100, time.Second)
	if err != nil || string(data) != "asset" {
		t.Fatal(err)
	}
}

func TestUpdateTokenErrorsAreClassifiedAndSanitized(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429, 503} {
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "9")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<html>fixture-secret</html>"))
		}))
		u := &releaseUpdater{repository: "owner/repo", apiBase: s.URL + "/repos/", client: s.Client(), token: "fixture-secret"}
		err := u.validateToken(context.Background(), "fixture-secret")
		var typed *updateHTTPError
		if !errors.As(err, &typed) || typed.Status != status || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatal("missing sanitized typed error", err)
		}
		s.Close()
	}
}

func TestUpgradeAuthFormActorReplayAndCredentialIsolation(t *testing.T) {
	f := newLiveFixture(t)
	p := &peerSetupPlatform{stubCardPlatform: stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	f.b.platforms = []Platform{p}
	f.b.SetDataDir(t.TempDir())
	f.b.updateTokenValidator = func(context.Context, string) error { return nil }
	base := Message{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin", ReplyCtx: liveTestContext{key: "test:b-chat:admin", private: true}}
	base.Content = "/upgrade auth token"
	f.b.ReceiveMessage(p, &base)
	form := providerFormFromCard(t, p.lastCard(t))
	if !form.Fields[0].Secret || form.Fields[0].DefaultValue != "" {
		t.Fatal("credential field is not secret")
	}
	base.Content, base.Form = "/upgrade auth submit", &CardFormSubmission{ID: form.ID, Values: map[string]string{"token": "fixture-secret"}}
	other := base
	other.UserID = "other"
	f.b.SetAdminFrom("admin,other")
	f.b.ReceiveMessage(p, &other)
	if _, err := os.Stat(updateAuthPath(f.b.dataDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("other actor saved credential")
	}
	f.b.ReceiveMessage(p, &base)
	mode, token, err := loadUpdateAuth(f.b.dataDir)
	if err != nil || mode != updateAuthToken || token != "fixture-secret" {
		t.Fatal("form did not persist")
	}
	for _, card := range p.repliedCards {
		if strings.Contains(card.RenderText(), "fixture-secret") {
			t.Fatal("credential in card")
		}
	}
	if strings.Contains(strings.Join(p.getSent(), "\n"), "fixture-secret") {
		t.Fatal("credential in response")
	}
	base.Form.Values["token"] = "replayed-secret"
	f.b.ReceiveMessage(p, &base)
	_, token, _ = loadUpdateAuth(f.b.dataDir)
	if token != "fixture-secret" {
		t.Fatal("form replay changed credential")
	}
}

func TestUpdateAuthFailedSavePreservesPreviousSelection(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "credentials"), []byte("not-directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveUpdateAuth(dir, updateAuthToken, "secret"); err == nil {
		t.Fatal("invalid storage accepted")
	}
	u := newReleaseUpdater()
	u.client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	if err := u.validateToken(context.Background(), "with\nnewline"); err == nil {
		t.Fatal("invalid token accepted")
	}
}
