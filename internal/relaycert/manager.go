// Package relaycert manages an explicitly enabled HTTPS endpoint. It never
// changes firewalls, publishes cloud ports, or assumes a candidate is reachable.
package relaycert

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const LetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"
const LetsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"

type Config struct {
	Identifier      string `json:"identifier"`
	Directory       string `json:"directory,omitempty"` // Empty means imported certificate.
	Email           string `json:"email,omitempty"`
	AgreeTerms      bool   `json:"agree_terms,omitempty"`
	ChallengeListen string `json:"challenge_listen,omitempty"`
	ChallengeProxy  bool   `json:"challenge_proxy,omitempty"` // Explicit external TCP 80 -> local listener route.
	CertFile        string `json:"cert_file,omitempty"`
	KeyFile         string `json:"key_file,omitempty"`
}
type Status struct {
	Mode        string    `json:"mode"`
	State       string    `json:"state"`
	Identifier  string    `json:"identifier"`
	NotAfter    time.Time `json:"not_after,omitempty"`
	RenewAt     time.Time `json:"renew_at,omitempty"`
	NextAttempt time.Time `json:"next_attempt,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	Failures    int       `json:"failures"`
	// This process can observe its listener; public reachability needs a probe
	// from another network. A successful ACME challenge proves only TCP 80.
	Reachability string `json:"reachability"`
}
type bundle struct{ Certificate, Key []byte }
type issuer func(context.Context) (bundle, error)
type Manager struct {
	mu        sync.Mutex
	operation sync.Mutex
	cfg       Config
	dir       string
	cert      *tls.Certificate
	status    Status
	issue     issuer
	now       func() time.Time
	cancel    context.CancelFunc
	done      chan struct{}
	challenge *http.Server
	notify    func(Status)
}

func Open(dir string, cfg Config, notify func(Status)) (*Manager, error) {
	if cfg.Identifier == "" {
		return nil, errors.New("relay: certificate identifier required")
	}
	if ip := net.ParseIP(cfg.Identifier); ip == nil {
		u, err := url.Parse("https://" + cfg.Identifier)
		if err != nil || u.Hostname() != cfg.Identifier || u.Port() != "" || u.Path != "" {
			return nil, errors.New("relay: invalid certificate identifier")
		}
	}
	if cfg.Directory != "" {
		u, err := url.Parse(cfg.Directory)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" {
			return nil, errors.New("relay: ACME directory requires HTTPS")
		}
		if !cfg.AgreeTerms || cfg.Email == "" {
			return nil, errors.New("relay: explicit ACME terms agreement and contact email required")
		}
		if ip := net.ParseIP(cfg.Identifier); ip != nil && !publicIP(ip) {
			return nil, errors.New("relay: ACME requires a public IP")
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, dir: dir, now: time.Now, notify: notify}
	m.status = Status{Mode: "certificate", Identifier: cfg.Identifier, State: "awaiting_certificate", Reachability: "unverified"}
	if cfg.Directory != "" {
		m.status.Mode = "acme"
		if b, err := os.ReadFile(filepath.Join(dir, "status.json")); err == nil {
			var old Status
			if json.Unmarshal(b, &old) == nil && old.Identifier == cfg.Identifier {
				m.status = old
			}
		}
	}
	return m, nil
}
func (m *Manager) Start(ctx context.Context) error {
	m.operation.Lock()
	defer m.operation.Unlock()
	if m.cancel != nil {
		return errors.New("relay: certificate manager already started")
	}
	if m.cfg.Directory != "" {
		addr := m.cfg.ChallengeListen
		if addr == "" {
			addr = ":80"
		}
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return errors.New("relay: invalid HTTP-01 listener")
		}
		if port != "80" && !m.cfg.ChallengeProxy {
			return errors.New("relay: HTTP-01 requires external TCP 80; non-80 backend needs explicit challenge_proxy")
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("relay: HTTP-01 port unavailable; configure an existing proxy route, do not replace another service: %w", err)
		}
		solver := &httpSolver{tokens: map[string]string{}}
		m.challenge = &http.Server{Handler: solver, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
		go func() { _ = m.challenge.Serve(listener) }()
		m.issue = (&acmeIssuer{cfg: m.cfg, dir: m.dir, solver: solver}).issue
		if b, err := os.ReadFile(filepath.Join(m.dir, "current.json")); err == nil {
			var value bundle
			if json.Unmarshal(b, &value) == nil {
				_ = m.install(value, false)
			}
		}
	} else {
		if err := m.reload(); err != nil {
			return err
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.done = make(chan struct{})
	m.mu.Unlock()
	go func() {
		defer close(m.done)
		m.check(runCtx)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
				m.check(runCtx)
			}
		}
	}()
	return nil
}
func (m *Manager) Close() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	challenge := m.challenge
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		if challenge != nil {
			_ = challenge.Close()
		}
		<-done
	}
}
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status
	if !s.NotAfter.IsZero() && !m.now().Before(s.NotAfter) {
		s.State = "expired"
	}
	return s
}
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cert == nil || m.now().Before(m.cert.Leaf.NotBefore) || !m.now().Before(m.cert.Leaf.NotAfter) {
		return nil, errors.New("relay: valid certificate unavailable; TLS endpoint closed")
	}
	return m.cert, nil
}
func (m *Manager) install(b bundle, persist bool) error {
	cert, err := tls.X509KeyPair(b.Certificate, b.Key)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return err
	}
	if err = leaf.VerifyHostname(m.cfg.Identifier); err != nil {
		return err
	}
	if m.now().Before(leaf.NotBefore) || !m.now().Before(leaf.NotAfter) {
		return errors.New("relay: certificate is expired or not yet valid")
	}
	cert.Leaf = leaf
	if persist {
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		if err = atomicWrite(m.dir, "current.json", data); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cert = &cert
	m.status.State = "ready"
	m.status.LastError = ""
	m.status.Failures = 0
	m.status.NextAttempt = time.Time{}
	m.status.NotAfter = leaf.NotAfter
	m.status.RenewAt = leaf.NotBefore.Add(leaf.NotAfter.Sub(leaf.NotBefore) * 2 / 3)
	return nil
}
func (m *Manager) reload() error {
	cert, err := os.ReadFile(m.cfg.CertFile)
	if err != nil {
		return err
	}
	key, err := os.ReadFile(m.cfg.KeyFile)
	if err != nil {
		return err
	}
	return m.install(bundle{cert, key}, false)
}
func (m *Manager) check(ctx context.Context) {
	m.operation.Lock()
	defer m.operation.Unlock()
	before := m.Status()
	now := m.now()
	if now.Before(before.NextAttempt) {
		return
	}
	if m.cfg.Directory != "" && before.State == "ready" && now.Before(before.RenewAt) {
		return
	}
	var err error
	if m.cfg.Directory == "" {
		err = m.reload()
	} else {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Minute)
		b, issueErr := m.issue(attempt)
		cancel()
		err = issueErr
		if err == nil {
			err = m.install(b, true)
		}
	}
	if err != nil {
		m.mu.Lock()
		m.status.Failures++
		m.status.State = "renewal_failed"
		m.status.LastError = "Certificate operation failed. Check TCP 80 challenge routing, CA availability, address ownership and certificate storage. " + err.Error()
		delay := time.Minute * time.Duration(1<<min(m.status.Failures-1, 6))
		m.status.NextAttempt = now.Add(delay)
		m.mu.Unlock()
	}
	after := m.Status()
	b, _ := json.Marshal(after)
	if saveErr := atomicWrite(m.dir, "status.json", b); saveErr != nil {
		m.mu.Lock()
		m.status.LastError = "certificate status persistence failed: " + saveErr.Error()
		m.mu.Unlock()
		after = m.Status()
	}
	if m.notify != nil && (err != nil || before.State != after.State || !before.NotAfter.Equal(after.NotAfter)) {
		m.notify(after)
	}
}
