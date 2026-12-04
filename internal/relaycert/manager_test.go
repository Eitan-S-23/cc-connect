package relaycert

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeBundle(t *testing.T, host string, start, end time.Time, serial int64) bundle {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: host}, NotBefore: start, NotAfter: end, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		cert.IPAddresses = []net.IP{ip}
	} else {
		cert.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, err := keyPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	return bundle{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), k}
}
func TestLifecycleRenewalFailureHotReloadExpiryAndRestart(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := t.TempDir()
	cfg := Config{Identifier: "203.0.113.9", Directory: LetsEncryptStaging, AgreeTerms: true, Email: "test@example.com"}
	m, err := Open(dir, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.now = func() time.Time { return now }
	first := makeBundle(t, cfg.Identifier, now.Add(-time.Hour), now.Add(159*time.Hour), 1)
	m.issue = func(context.Context) (bundle, error) { return first, nil }
	m.check(context.Background())
	c, err := m.GetCertificate(nil)
	if err != nil || c.Leaf.SerialNumber.Int64() != 1 {
		t.Fatal(err, c)
	}
	if delta := m.Status().RenewAt.Sub(now); delta < 100*time.Hour || delta > 110*time.Hour {
		t.Fatal("not based on actual validity", delta)
	}
	now = m.Status().RenewAt.Add(time.Minute)
	m.issue = func(context.Context) (bundle, error) { return bundle{}, errors.New("CA unavailable") }
	m.check(context.Background())
	if m.Status().State != "renewal_failed" || m.Status().NextAttempt.IsZero() {
		t.Fatal(m.Status())
	}
	if _, err = m.GetCertificate(nil); err != nil {
		t.Fatal("discarded still-valid cert", err)
	}
	next := makeBundle(t, cfg.Identifier, now.Add(-time.Minute), now.Add(160*time.Hour), 2)
	m.issue = func(context.Context) (bundle, error) { return next, nil }
	now = m.Status().NextAttempt
	m.check(context.Background())
	c, err = m.GetCertificate(nil)
	if err != nil || c.Leaf.SerialNumber.Int64() != 2 {
		t.Fatal("not hot loaded", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "current.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved bundle
	if err = json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dir, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	restored.now = func() time.Time { return now }
	if err = restored.install(saved, false); err != nil {
		t.Fatal(err)
	}
	c, err = restored.GetCertificate(nil)
	if err != nil || c.Leaf.SerialNumber.Int64() != 2 {
		t.Fatal(err)
	}
	now = c.Leaf.NotAfter
	if _, err = restored.GetCertificate(nil); err == nil {
		t.Fatal("expired TLS accepted")
	}
	stat, err := os.Stat(filepath.Join(dir, "current.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports synthetic Unix permission bits. Certificate storage uses
	// the data directory's inherited DACL there; deployment must restrict that
	// directory as documented. The lifecycle assertions above run on both OSes.
	if runtime.GOOS != "windows" && stat.Mode().Perm()&0077 != 0 {
		t.Fatalf("unprotected private key: %v", stat.Mode().Perm())
	}
}
func TestImportedCertificateHotReloadAndWrongIdentity(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	b := makeBundle(t, "example.com", now.Add(-time.Hour), now.Add(time.Hour), 1)
	if err := os.WriteFile(certPath, b.Certificate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, b.Key, 0600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(t.TempDir(), Config{Identifier: "example.com", CertFile: certPath, KeyFile: keyPath}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.reload(); err != nil {
		t.Fatal(err)
	}
	b = makeBundle(t, "wrong.example.com", now.Add(-time.Hour), now.Add(time.Hour), 2)
	if err := os.WriteFile(certPath, b.Certificate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, b.Key, 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.reload(); err == nil {
		t.Fatal("wrong identity loaded")
	}
	c, _ := m.GetCertificate(nil)
	if c.Leaf.SerialNumber.Int64() != 1 {
		t.Fatal("bad reload discarded valid cert")
	}
	b = makeBundle(t, "example.com", now.Add(-time.Hour), now.Add(2*time.Hour), 3)
	if err := os.WriteFile(certPath, b.Certificate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, b.Key, 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.reload(); err != nil {
		t.Fatal(err)
	}
	c, _ = m.GetCertificate(nil)
	if c.Leaf.SerialNumber.Int64() != 3 {
		t.Fatal("not hot loaded")
	}
}
func TestHTTP01PortConflictDoesNotReplaceListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	m, err := Open(t.TempDir(), Config{Identifier: "203.0.113.8", Directory: LetsEncryptStaging, Email: "test@example.com", AgreeTerms: true, ChallengeListen: l.Addr().String(), ChallengeProxy: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Start(context.Background()); err == nil {
		m.Close()
		t.Fatal("stole occupied port")
	}
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}

// mockCA speaks the actual ACME HTTP protocol to the pinned acmez dependency.
// Validation fetches our HTTP-01 token; the order must carry both ip and
// shortlived and the finalized CSR must contain the requested IP SAN.
type mockCA struct {
	mu                 sync.Mutex
	t                  *testing.T
	server             *httptest.Server
	challengeURL, host string
	valid              bool
	chain              []byte
	orders, accounts   int
	profiles           bool
	root               *ecdsa.PrivateKey
}

func newMockCA(t *testing.T, challengeURL, host string) *mockCA {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	m := &mockCA{t: t, challengeURL: challengeURL, host: host, profiles: true, root: key}
	m.server = httptest.NewTLSServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.server.Close)
	return m
}
func (m *mockCA) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	base := m.server.URL
	w.Header().Set("Replay-Nonce", fmt.Sprintf("nonce-%d", time.Now().UnixNano()))
	w.Header().Set("Content-Type", "application/json")
	var payload map[string]any
	if r.Method == "POST" {
		var j struct{ Payload string }
		if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
			m.t.Error(err)
		}
		b, _ := base64.RawURLEncoding.DecodeString(j.Payload)
		if len(b) > 0 {
			_ = json.Unmarshal(b, &payload)
		}
	}
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	order := func(status string) map[string]any {
		return map[string]any{"status": status, "identifiers": []map[string]string{{"type": "ip", "value": m.host}}, "authorizations": []string{base + "/authz"}, "finalize": base + "/finalize", "certificate": base + "/cert"}
	}
	switch r.URL.Path {
	case "/dir":
		profiles := map[string]string{}
		if m.profiles {
			profiles["shortlived"] = "https://example.com/profile"
		}
		write(map[string]any{"newNonce": base + "/nonce", "newAccount": base + "/account", "newOrder": base + "/neworder", "meta": map[string]any{"profiles": profiles}})
	case "/nonce":
		w.WriteHeader(200)
	case "/account":
		m.accounts++
		w.Header().Set("Location", base+"/account/1")
		w.WriteHeader(201)
		write(map[string]any{"status": "valid", "orders": base + "/orders"})
	case "/neworder":
		m.orders++
		m.valid = false
		m.chain = nil
		if payload["profile"] != "shortlived" {
			m.t.Error("missing IP shortlived profile", payload)
		}
		ids, _ := payload["identifiers"].([]any)
		if len(ids) != 1 {
			m.t.Error("bad identifiers", payload)
		} else {
			v, _ := ids[0].(map[string]any)
			if v["type"] != "ip" || v["value"] != m.host {
				m.t.Error("wrong IP identifier", payload)
			}
		}
		w.Header().Set("Location", base+"/order")
		w.WriteHeader(201)
		write(order("pending"))
	case "/authz":
		status := "pending"
		if m.valid {
			status = "valid"
		}
		write(map[string]any{"status": status, "identifier": map[string]string{"type": "ip", "value": m.host}, "challenges": []map[string]string{{"type": "http-01", "url": base + "/challenge", "token": "isolated-test-token", "status": status}}})
	case "/challenge":
		req, _ := http.NewRequest("GET", m.challengeURL+"/.well-known/acme-challenge/isolated-test-token", nil)
		req.Host = m.host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			m.t.Error(err)
			http.Error(w, "challenge unreachable", 500)
			return
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.HasPrefix(string(b), "isolated-test-token.") {
			m.t.Error("HTTP-01 invalid", string(b))
		}
		m.valid = true
		write(map[string]string{"type": "http-01", "status": "valid", "url": base + "/challenge", "token": "isolated-test-token"})
	case "/order":
		status := "pending"
		if m.valid {
			status = "ready"
		}
		if m.chain != nil {
			status = "valid"
		}
		write(order(status))
	case "/finalize":
		csr64, _ := payload["csr"].(string)
		der, _ := base64.RawURLEncoding.DecodeString(csr64)
		csr, err := x509.ParseCertificateRequest(der)
		if err != nil {
			m.t.Error(err)
			http.Error(w, "bad csr", 400)
			return
		}
		if err = csr.CheckSignature(); err != nil {
			m.t.Error(err)
		}
		if len(csr.IPAddresses) != 1 || csr.IPAddresses[0].String() != m.host {
			m.t.Error("CSR SAN mismatch")
		}
		now := time.Now()
		cert := &x509.Certificate{SerialNumber: big.NewInt(int64(m.orders)), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(160 * time.Hour), IPAddresses: csr.IPAddresses, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err = x509.CreateCertificate(rand.Reader, cert, cert, csr.PublicKey, m.root)
		if err != nil {
			m.t.Error(err)
		}
		m.chain = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		write(order("valid"))
	case "/cert":
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		_, _ = w.Write(m.chain)
	default:
		http.NotFound(w, r)
	}
}
func TestACMEIPProfileHTTP01AccountRecoveryAndRenewal(t *testing.T) {
	solver := &httpSolver{tokens: map[string]string{}}
	challenge := httptest.NewServer(solver)
	defer challenge.Close()
	ca := newMockCA(t, challenge.URL, "203.0.113.5")
	i := &acmeIssuer{cfg: Config{Identifier: ca.host, Directory: ca.server.URL + "/dir", AgreeTerms: true, Email: "test@example.com"}, dir: t.TempDir(), solver: solver, client: ca.server.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for n := 0; n < 2; n++ {
		b, err := i.issue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c, err := tls.X509KeyPair(b.Certificate, b.Key)
		if err != nil {
			t.Fatal(err)
		}
		leaf, _ := x509.ParseCertificate(c.Certificate[0])
		if err = leaf.VerifyHostname(ca.host); err != nil {
			t.Fatal(err)
		}
	}
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if ca.accounts != 1 || ca.orders != 2 {
		t.Fatal("account not reused", ca.accounts, ca.orders)
	}
	solver.mu.Lock()
	defer solver.mu.Unlock()
	if len(solver.tokens) != 0 {
		t.Fatal("challenge not cleaned up")
	}
}
func TestACMERefusesMissingIPProfileBeforeAccountCreation(t *testing.T) {
	ca := newMockCA(t, "", "203.0.113.4")
	ca.profiles = false
	i := &acmeIssuer{cfg: Config{Identifier: ca.host, Directory: ca.server.URL + "/dir"}, dir: t.TempDir(), solver: &httpSolver{tokens: map[string]string{}}, client: ca.server.Client()}
	if _, err := i.issue(context.Background()); err == nil {
		t.Fatal("missing profile accepted")
	}
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if ca.accounts != 0 || ca.orders != 0 {
		t.Fatal("sent order without supported profile")
	}
}
func TestCandidateDoesNotClaimReachable(t *testing.T) {
	c, err := Discover(context.Background(), "https://[2001:db8::9]:9443", false)
	if err != nil || c.Reachability != "unverified" {
		t.Fatal(c, err)
	}
	if _, err = Discover(context.Background(), "http://example.com", false); err == nil {
		t.Fatal("plaintext candidate")
	}
}

func TestTLSListenerUsesHotReloadedCertificateAndRejectsExpiry(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cfg := Config{Identifier: "example.com"}
	m, err := Open(t.TempDir(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Advance the clock only while no handshake is running.
	var clockMu sync.Mutex
	m.now = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now }
	first := makeBundle(t, cfg.Identifier, now.Add(-time.Hour), now.Add(time.Hour), 1)
	second := makeBundle(t, cfg.Identifier, now.Add(-time.Hour), now.Add(2*time.Hour), 2)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(first.Certificate)
	roots.AppendCertsFromPEM(second.Certificate)
	if err = m.install(first, true); err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: m.GetCertificate})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), ReadHeaderTimeout: time.Second}
	defer func() { _ = srv.Close() }()
	go func() { _ = srv.Serve(listener) }()
	dial := func() (*tls.Conn, error) {
		return tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", listener.Addr().String(), &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Identifier, RootCAs: roots})
	}
	conn, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	if conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64() != 1 {
		t.Fatal("wrong initial certificate")
	}
	_ = conn.Close()
	if err = m.install(second, true); err != nil {
		t.Fatal(err)
	}
	conn, err = dial()
	if err != nil {
		t.Fatal(err)
	}
	if conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64() != 2 {
		t.Fatal("listener did not hot reload")
	}
	_ = conn.Close()
	clockMu.Lock()
	now = now.Add(3 * time.Hour)
	clockMu.Unlock()
	conn, err = dial()
	if err == nil {
		_ = conn.Close()
		t.Fatal("expired certificate handshake succeeded")
	}
}
