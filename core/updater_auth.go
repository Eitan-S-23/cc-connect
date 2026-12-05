package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const updateAuthAnonymous = "anonymous"
const updateAuthToken = "token"

type updateAuthSettings struct {
	Mode       string `json:"mode"`
	Revision   string `json:"revision"`
	Credential []byte `json:"credential,omitempty"`
}

var updateAuthMu sync.Mutex

func updateAuthPath(dataDir string) string {
	return filepath.Join(dataDir, "credentials", "github-update.json")
}

func loadUpdateAuth(dataDir string) (string, string, error) {
	if dataDir == "" {
		return updateAuthAnonymous, "", nil
	}
	updateAuthMu.Lock()
	defer updateAuthMu.Unlock()
	b, err := os.ReadFile(updateAuthPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return updateAuthAnonymous, "", nil
	}
	if err != nil {
		return "", "", errors.New("cannot read update authentication settings")
	}
	var settings updateAuthSettings
	if len(b) > 16<<10 || json.Unmarshal(b, &settings) != nil {
		return "", "", errors.New("invalid update authentication settings")
	}
	if settings.Mode == updateAuthAnonymous {
		return settings.Mode, "", nil
	}
	if settings.Mode != updateAuthToken {
		return "", "", errors.New("unknown update authentication mode")
	}
	token, err := openUpdateCredential(settings.Credential)
	if err != nil || !validUpdateToken(string(token)) {
		return "", "", errors.New("cannot unlock GitHub update token; configure it again")
	}
	return settings.Mode, string(token), nil
}

func validUpdateToken(token string) bool {
	return token != "" && len(token) <= 1000 && !strings.ContainsFunc(token, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func saveUpdateAuth(dataDir, mode, token string) error {
	return saveUpdateAuthRevision(dataDir, mode, token, nil)
}

func updateAuthRevision(dataDir string) string {
	b, _ := os.ReadFile(updateAuthPath(dataDir))
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func saveUpdateAuthRevision(dataDir, mode, token string, expected *string) error {
	if dataDir == "" || (mode != updateAuthAnonymous && mode != updateAuthToken) {
		return errors.New("update credential storage is unavailable")
	}
	settings := updateAuthSettings{Mode: mode, Revision: rand.Text()}
	if mode == updateAuthToken {
		if !validUpdateToken(token) {
			return errors.New("invalid GitHub token")
		}
		var err error
		settings.Credential, err = sealUpdateCredential([]byte(token))
		if err != nil {
			return errors.New("cannot protect GitHub update token")
		}
	}
	updateAuthMu.Lock()
	defer updateAuthMu.Unlock()
	if expected != nil && updateAuthRevision(dataDir) != *expected {
		return errors.New("update authentication changed; reopen settings")
	}
	target := updateAuthPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return errors.New("cannot create update credential directory")
	}
	if err := protectUpdateCredentialPath(filepath.Dir(target), true); err != nil {
		return errors.New("cannot restrict update credential directory")
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return errors.New("cannot encode update authentication settings")
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".update-auth-*")
	if err != nil {
		return errors.New("cannot create update credential file")
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = protectUpdateCredentialPath(f.Name(), false); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.New("cannot save update authentication settings")
	}
	if err = os.Rename(f.Name(), target); err != nil {
		return errors.New("cannot replace update authentication settings")
	}
	return nil
}

// A client is bound to one daemon's data directory, not to a project or chat.
type ReleaseUpdateClient struct{ DataDir string }

func (c ReleaseUpdateClient) updater() (*releaseUpdater, error) {
	u := newReleaseUpdater()
	_, token, err := loadUpdateAuth(c.DataDir)
	if err != nil {
		return nil, err
	}
	u.token = token
	return u, nil
}

func (c ReleaseUpdateClient) Check(current string, pre bool) (*ReleaseInfo, error) {
	u, err := c.updater()
	if err != nil {
		return nil, err
	}
	return u.check(current, pre)
}

func (c ReleaseUpdateClient) Install(tag string) error {
	u, err := c.updater()
	if err != nil {
		return err
	}
	return selfUpdateWithClient(u, tag)
}

func (c ReleaseUpdateClient) InstallURL(current, address string) (string, error) {
	u, err := c.updater()
	if err != nil {
		return "", err
	}
	return installURLWithClient(u, current, address)
}

type updateHTTPError struct {
	Status     int
	Kind       string
	RetryAfter time.Duration
}

func (e *updateHTTPError) Error() string {
	return fmt.Sprintf("GitHub update: %s (HTTP %d)", e.Kind, e.Status)
}

func updateResponseError(response *http.Response) error {
	kind := "request_failed"
	switch response.StatusCode {
	case 401:
		kind = "token_invalid"
	case 403:
		kind = "access_denied"
		if response.Header.Get("X-RateLimit-Remaining") == "0" || response.Header.Get("Retry-After") != "" {
			kind = "rate_limited"
		}
	case 404:
		kind = "release_not_found_or_inaccessible"
	case 429:
		kind = "rate_limited"
	case 502, 503, 504:
		kind = "service_unavailable"
	}
	var wait time.Duration
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		wait = time.Duration(min(seconds, 3600)) * time.Second
	} else if at, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
		wait = time.Until(at)
		if wait < 0 {
			wait = 0
		}
		if wait > time.Hour {
			wait = time.Hour
		}
	}
	return &updateHTTPError{Status: response.StatusCode, Kind: kind, RetryAfter: wait}
}

func (u *releaseUpdater) trustedAPI(address *url.URL) bool {
	base, err := url.Parse(u.apiBase)
	return err == nil && address.Scheme == "https" && address.User == nil &&
		strings.EqualFold(address.Host, base.Host) && address.Scheme == base.Scheme &&
		strings.HasPrefix(address.Path, strings.TrimSuffix(base.Path, "/")+"/"+u.repository+"/")
}

func (u *releaseUpdater) validateToken(ctx context.Context, token string) error {
	if !validUpdateToken(token) {
		return errors.New("invalid GitHub token")
	}
	copy := *u
	copy.token = token
	_, err := copy.downloadContext(ctx, copy.apiBase+copy.repository+"/releases?per_page=1", 4<<20, 15*time.Second, "application/vnd.github+json")
	return err
}

func (e *Engine) updateErrorText(err error) string {
	var failure *updateHTTPError
	if errors.As(err, &failure) {
		return e.i18n.T(MsgKey("upgrade_error_" + failure.Kind))
	}
	return e.i18n.T(MsgUpgradeAuthFailed)
}

func (e *Engine) upgradeOperationError(err error) string {
	var failure *updateHTTPError
	if errors.As(err, &failure) {
		return e.updateErrorText(err)
	}
	return e.i18n.Tf(MsgError, err)
}
