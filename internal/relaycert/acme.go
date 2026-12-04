package relaycert

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"
)

type httpSolver struct {
	mu     sync.Mutex
	tokens map[string]string
}

func (s *httpSolver) Present(_ context.Context, c acme.Challenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[c.Identifier.Value+"|"+c.HTTP01ResourcePath()] = c.KeyAuthorization
	return nil
}
func (s *httpSolver) CleanUp(_ context.Context, c acme.Challenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, c.Identifier.Value+"|"+c.HTTP01ResourcePath())
	return nil
}
func (s *httpSolver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	s.mu.Lock()
	value := s.tokens[host+"|"+r.URL.Path]
	s.mu.Unlock()
	if r.Method != "GET" || r.URL.RawQuery != "" || value == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(value))
}

type acmeIssuer struct {
	cfg    Config
	dir    string
	solver *httpSolver
	client *http.Client
}
type accountBundle struct {
	Account acme.Account
	Key     []byte
}

func keyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), nil
}
func (i *acmeIssuer) issue(ctx context.Context) (bundle, error) {
	client := i.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	api := &acme.Client{Directory: i.cfg.Directory, HTTPClient: client, UserAgent: "cc-connect-relay/1", PollTimeout: 2 * time.Minute}
	ca := &acmez.Client{Client: api, ChallengeSolvers: map[string]acmez.Solver{acme.ChallengeTypeHTTP01: i.solver}}
	profile := ""
	if net.ParseIP(i.cfg.Identifier) != nil {
		profile = "shortlived"
	}
	// Check advertised profile before account registration or issuance. No fallback
	// to a long-lived IP profile and no home-grown ACME signing implementation.
	directory, err := api.GetDirectory(ctx)
	if err != nil {
		return bundle{}, err
	}
	if profile != "" {
		if _, ok := directory.Meta.Profiles[profile]; !ok {
			return bundle{}, errors.New("relay: CA does not advertise the required shortlived IP profile")
		}
	}
	hash := sha256.Sum256([]byte(i.cfg.Directory))
	name := "account-" + hex.EncodeToString(hash[:8]) + ".json"
	var saved accountBundle
	b, err := os.ReadFile(filepath.Join(i.dir, name))
	if err == nil {
		if err = json.Unmarshal(b, &saved); err != nil {
			return bundle{}, err
		}
		block, _ := pem.Decode(saved.Key)
		if block == nil {
			return bundle{}, errors.New("relay: invalid account key")
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return bundle{}, err
		}
		signer, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return bundle{}, errors.New("relay: unsupported account key")
		}
		saved.Account.PrivateKey = signer
	} else if os.IsNotExist(err) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return bundle{}, err
		}
		saved.Key, err = keyPEM(key)
		if err != nil {
			return bundle{}, err
		}
		saved.Account = acme.Account{Contact: []string{"mailto:" + i.cfg.Email}, TermsOfServiceAgreed: i.cfg.AgreeTerms, PrivateKey: key}
		// Persist the account key before network creation; a crash can safely repeat
		// newAccount with this same key and recover the same account.
		b, _ = json.Marshal(saved)
		if err = atomicWrite(i.dir, name, b); err != nil {
			return bundle{}, err
		}
	} else {
		return bundle{}, err
	}
	if saved.Account.Location == "" {
		saved.Account, err = ca.NewAccount(ctx, saved.Account)
		if err != nil {
			return bundle{}, err
		}
		b, _ = json.Marshal(saved)
		if err = atomicWrite(i.dir, name, b); err != nil {
			return bundle{}, err
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return bundle{}, err
	}
	csr, err := acmez.NewCSR(key, []string{i.cfg.Identifier})
	if err != nil {
		return bundle{}, err
	}
	params, err := acmez.OrderParametersFromCSR(saved.Account, csr)
	if err != nil {
		return bundle{}, err
	}
	params.Profile = profile
	certs, err := ca.ObtainCertificate(ctx, params)
	if err != nil {
		return bundle{}, err
	}
	if len(certs) == 0 {
		return bundle{}, errors.New("relay: CA returned no certificate")
	}
	keyBytes, err := keyPEM(key)
	return bundle{certs[0].ChainPEM, keyBytes}, err
}
