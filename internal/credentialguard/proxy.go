// Package credentialguard isolates one local agent process and brokers its
// inference requests. It does not implement a general-purpose HTTP proxy.
package credentialguard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

type Protocol int

const (
	Responses Protocol = iota + 1
	Messages
)

type Endpoint struct {
	Protocol Protocol
	BaseURL  string
	Key      string
	// Bearer selects Authorization rather than x-api-key for Messages.
	Bearer bool
}

var (
	ErrEndpoint    = errors.New("credential protection needs a supported HTTPS API-key provider")
	ErrUnavailable = errors.New("credential protection requires Linux and a working bubblewrap installation")
	ErrWorkspace   = errors.New("credential protection requires a separate project directory")
	ErrRuntime     = errors.New("credential protection does not support this agent configuration")
)

func (e Endpoint) target() (*url.URL, error) {
	if e.Protocol != Responses && e.Protocol != Messages || strings.TrimSpace(e.Key) == "" || strings.ContainsAny(e.Key, "\x00\r\n") {
		return nil, ErrEndpoint
	}
	dest, err := url.Parse(e.BaseURL)
	if err != nil || dest.Scheme != "https" || dest.Hostname() == "" || dest.User != nil || dest.RawQuery != "" || dest.ForceQuery || dest.Fragment != "" || dest.RawPath != "" || strings.ContainsAny(dest.Path, "\\\x00\r\n") {
		return nil, ErrEndpoint
	}
	dest.Path = strings.TrimSuffix(dest.Path, "/")
	if dest.Path != "" && path.Clean(dest.Path) != dest.Path {
		return nil, ErrEndpoint
	}
	return dest, nil
}

// Proxy belongs to one process. Neither the real credential nor the temporary
// token appears in a URL, CLI argument, access log or diagnostic.
type Proxy struct {
	server    *http.Server
	transport http.RoundTripper
	token     string
	endpoint  Endpoint
	dest      url.URL
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
}

func Open(ctx context.Context, e Endpoint) (*Proxy, error) {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		IdleConnTimeout:       90 * time.Second,
		MaxConnsPerHost:       12,
		MaxIdleConnsPerHost:   2,
	}
	return open(ctx, e, tr)
}

func open(parent context.Context, e Endpoint, tr http.RoundTripper) (*Proxy, error) {
	dest, err := e.target()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithCancel(parent)
	p := &Proxy{transport: tr, endpoint: e, dest: *dest, token: rand.Text(), ctx: ctx, cancel: cancel}
	p.server = &http.Server{Addr: ln.Addr().String(), Handler: p,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10,
		ErrorLog:    log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() { _ = p.server.Serve(ln) }()
	context.AfterFunc(ctx, p.Close)
	return p, nil
}

func (p *Proxy) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.cancel()
		_ = p.server.Close()
		if pool, ok := p.transport.(interface{ CloseIdleConnections() }); ok {
			pool.CloseIdleConnections()
		}
	})
}

func (p *Proxy) URL() string {
	addr := "http://" + p.server.Addr
	if p.endpoint.Protocol == Responses {
		return addr + "/v1"
	}
	return addr
}

func (p *Proxy) allowedPath(r *http.Request) (string, bool) {
	if r.Method != http.MethodPost || r.URL.IsAbs() || r.Host != p.server.Addr || r.URL.RawPath != "" || r.URL.Fragment != "" ||
		r.Header.Get("Upgrade") != "" || r.URL.ForceQuery {
		return "", false
	}
	if p.endpoint.Protocol == Responses {
		if r.URL.RawQuery != "" || (r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/responses/compact") {
			return "", false
		}
		return strings.TrimPrefix(r.URL.Path, "/v1"), true
	}
	if r.URL.RawQuery != "" && r.URL.RawQuery != "beta=true" {
		return "", false
	}
	if r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/messages/count_tokens" {
		return "", false
	}
	if strings.HasSuffix(p.dest.Path, "/v1") {
		return strings.TrimPrefix(r.URL.Path, "/v1"), true
	}
	return r.URL.Path, true
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	suffix, ok := p.allowedPath(r)
	auth := r.Header.Values("Authorization")
	if !ok || p.ctx.Err() != nil || len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+p.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	dest := p.dest
	dest.Path += suffix
	dest.RawQuery = r.URL.RawQuery
	// Build from scratch. Never forward cookies, caller auth, proxy settings,
	// forwarding headers, arbitrary query parameters or an alternate host.
	out, err := http.NewRequestWithContext(r.Context(), http.MethodPost, dest.String(), r.Body)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	out.ContentLength = r.ContentLength
	out.Header.Set("Content-Type", "application/json")
	for _, h := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta", "OpenAI-Beta", "Session-Id", "X-Client-Request-Id", "X-Codex-Turn-State", "X-Codex-Turn-Metadata"} {
		if value := r.Header.Get(h); value != "" {
			out.Header.Set(h, value)
		}
	}
	if p.endpoint.Protocol == Messages && !p.endpoint.Bearer {
		out.Header.Set("X-Api-Key", p.endpoint.Key)
	} else {
		out.Header.Set("Authorization", "Bearer "+p.endpoint.Key)
	}
	// RoundTrip can return a response while its writer is still checking
	// r.Body for EOF. A normal HTTP/1 flush drains and closes that same body,
	// which aborts the outbound request and can truncate a fast SSE response.
	// HTTP/2 already supports concurrent request reads and response writes.
	stream := http.NewResponseController(w)
	if r.ProtoMajor == 1 {
		if err := stream.EnableFullDuplex(); err != nil {
			http.Error(w, "streaming unavailable", http.StatusBadGateway)
			return
		}
	}
	// RoundTrip never follows redirects. Do not relay a Location header to
	// the CLI either, even when the destination is on the same host.
	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 || resp.StatusCode < 200 {
		http.Error(w, "unexpected upstream status", http.StatusBadGateway)
		return
	}
	for _, h := range []string{"Content-Type", "Retry-After", "X-Request-Id", "Request-Id", "X-Codex-Turn-State", "OpenAI-Processing-Ms"} {
		if value := resp.Header.Get(h); value != "" {
			w.Header().Set(h, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	// Flush incrementally, including the very first SSE event. Cancel upstream
	// immediately when the subprocess or its loopback connection disappears.
	if err := stream.Flush(); err != nil {
		return
	}
	buf := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err = w.Write(buf[:n]); err != nil {
				return
			}
			if err := stream.Flush(); err != nil {
				return
			}
		}
		if readErr != nil {
			// Headers are already committed. Follow net/http's reverse proxy
			// convention so a broken upstream stream cannot look complete.
			if readErr != io.EOF {
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
}
