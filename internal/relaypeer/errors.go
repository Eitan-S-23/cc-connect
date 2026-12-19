package relaypeer

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrOffline      = errors.New("relay: peer offline")
	ErrDisconnected = errors.New("relay: disconnected")
	ErrCallLimit    = errors.New("relay: request limit reached")
)

type Error struct {
	Kind       string
	Stage      string
	Status     int
	RetryAfter time.Duration
	Temporary  bool
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("relay: %s (%s, HTTP %d)", e.Kind, e.Stage, e.Status)
	}
	return "relay: " + strings.ReplaceAll(e.Kind, "_", " ") + " (" + e.Stage + ")"
}

func transportError(err error, response *http.Response, proxy bool) *Error {
	e := &Error{Kind: "tcp", Stage: "connect", Temporary: true}
	var dns *net.DNSError
	var certificate *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	switch {
	case errors.As(err, &dns):
		e.Kind = "dns"
	case errors.As(err, &certificate), errors.As(err, &unknown), errors.As(err, &host):
		e.Kind, e.Stage, e.Temporary = "tls", "tls", false
	case strings.Contains(strings.ToLower(err.Error()), "tls"):
		e.Kind, e.Stage = "tls", "tls"
	case proxy && strings.Contains(strings.ToLower(err.Error()), "proxy"):
		e.Kind, e.Stage = "proxy_connect", "proxy"
	}
	if response == nil {
		return e
	}
	e.Status, e.Stage, e.Kind = response.StatusCode, "upgrade", "upgrade_rejected"
	switch e.Status {
	case 401, 403:
		e.Kind, e.Temporary = "login_required", false
	case 429:
		e.Kind = "rate_limited"
	case 502, 503, 504:
		e.Kind = "unavailable"
	case 200:
		e.Kind, e.Temporary = "login_or_non_websocket", false
	default:
		e.Temporary = e.Status >= 500
	}
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		e.RetryAfter = time.Duration(min(seconds, 3600)) * time.Second
	} else if at, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
		e.RetryAfter = min(max(time.Until(at), 0), time.Hour)
	}
	return e
}

func stateError(state string) error { return &Error{Kind: state, Stage: "pairing"} }
