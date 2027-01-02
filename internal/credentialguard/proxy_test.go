package credentialguard

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testPost(t *testing.T, p *Proxy, uri string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, p.URL()+uri, strings.NewReader(`{"model":"fixture","stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("X-Api-Key", "ignored")
	req.Header.Set("Cookie", "ignored")
	req.Header.Set("X-Forwarded-Host", "ignored")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	return req
}

func TestInferenceProxyStreamingAndHeaderIsolation(t *testing.T) {
	for _, row := range []struct {
		name                   string
		kind                   Protocol
		bearer                 bool
		base, suffix, expected string
	}{
		{"responses", Responses, false, "/prefix/v1", "/responses", "/prefix/v1/responses"},
		{"messages", Messages, false, "", "/v1/messages?beta=true", "/v1/messages?beta=true"},
		{"tokens", Messages, true, "/prefix/v1", "/v1/messages/count_tokens", "/prefix/v1/messages/count_tokens"},
	} {
		t.Run(row.name, func(t *testing.T) {
			release := make(chan struct{})
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.RequestURI() != row.expected || r.Header.Get("Cookie") != "" || r.Header.Get("X-Forwarded-Host") != "" {
					t.Error("unexpected upstream request")
				}
				if row.kind == Messages && !row.bearer {
					if r.Header.Get("X-Api-Key") != "test-key" || r.Header.Get("Authorization") != "" {
						t.Error("unexpected Messages authentication")
					}
				} else if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-Api-Key") != "" {
					t.Error("unexpected bearer authentication")
				}
				data, err := io.ReadAll(r.Body)
				if err != nil || !strings.Contains(string(data), "fixture") {
					t.Error("missing request")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Set-Cookie", "ignored")
				w.Header().Set("Authorization", "ignored")
				_, _ = io.WriteString(w, "data: one\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, "data: two\n\n")
			}))
			defer upstream.Close()
			p, err := open(t.Context(), Endpoint{Protocol: row.kind, Key: "test-key", BaseURL: upstream.URL + row.base, Bearer: row.bearer}, upstream.Client().Transport)
			require.NoError(t, err)
			defer p.Close()
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(testPost(t, p, row.suffix))
			require.NoError(t, err)
			defer func() { require.NoError(t, resp.Body.Close()) }()
			require.Equal(t, 200, resp.StatusCode)
			require.Empty(t, resp.Header.Get("Set-Cookie"))
			require.Empty(t, resp.Header.Get("Authorization"))
			r := bufio.NewReader(resp.Body)
			line, err := r.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "data: one\n", line)
			close(release)
			rest, err := io.ReadAll(r)
			require.NoError(t, err)
			require.Contains(t, string(rest), "two")
		})
	}
}

// A transport may return response headers before its request writer finishes
// the final EOF check. Hold that check until the CLI has read the first event.
type earlyStreamTransport struct {
	body   chan io.ReadCloser
	stream io.ReadCloser
}

func (tr earlyStreamTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := io.CopyN(io.Discard, req.Body, req.ContentLength); err != nil {
		_ = req.Body.Close()
		return nil, err
	}
	tr.body <- req.Body
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: tr.stream}, nil
}

func TestInferenceProxyFirstFlushPreservesUploadAndStreamTail(t *testing.T) {
	for _, tc := range []string{"complete", "interrupted"} {
		t.Run(tc, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer func() { require.NoError(t, reader.Close()) }()
			defer func() { require.NoError(t, writer.Close()) }()
			stream := io.MultiReader(strings.NewReader("data: first\n\n"), reader)
			tr := earlyStreamTransport{body: make(chan io.ReadCloser, 1), stream: io.NopCloser(stream)}
			p, err := open(t.Context(), Endpoint{Protocol: Responses, Key: "fixture", BaseURL: "https://example.invalid"}, tr)
			require.NoError(t, err)
			defer p.Close()
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(testPost(t, p, "/responses"))
			require.NoError(t, err)
			defer func() { require.NoError(t, resp.Body.Close()) }()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			cli := bufio.NewReader(resp.Body)
			line, err := cli.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "data: first\n", line)
			body := <-tr.body
			_, err = body.Read(make([]byte, 1))
			require.NoError(t, body.Close())
			if tc == "interrupted" {
				require.NoError(t, writer.CloseWithError(io.ErrUnexpectedEOF))
				_, err = io.ReadAll(cli)
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				return
			}
			require.ErrorIs(t, err, io.EOF)
			_, err = io.WriteString(writer, "data: last\n\n")
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			rest, err := io.ReadAll(cli)
			require.NoError(t, err)
			require.Equal(t, "\ndata: last\n\n", string(rest))
		})
	}
}

func TestInferenceProxyRejectsRedirectsAndWrongSession(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	e := Endpoint{Protocol: Responses, Key: "key-a", BaseURL: upstream.URL}
	p, err := open(t.Context(), e, upstream.Client().Transport)
	require.NoError(t, err)
	defer p.Close()
	q, err := open(t.Context(), e, upstream.Client().Transport)
	require.NoError(t, err)
	defer q.Close()
	require.NotEqual(t, p.token, q.token)
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Authorization") },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+q.token) },
		func(r *http.Request) { r.Header.Add("Authorization", "other") },
		func(r *http.Request) { r.Method = http.MethodGet },
		func(r *http.Request) { r.URL.Path = "/v1/other" },
		func(r *http.Request) { r.URL.Path = "/v1/messages" },
		func(r *http.Request) { r.URL.RawQuery = "redirect=other" },
		func(r *http.Request) { r.URL.RawPath = "/v1/%72esponses" },
		func(r *http.Request) { r.Header.Set("Upgrade", "websocket") },
		func(r *http.Request) { r.Host = "untrusted.example" },
	} {
		req := testPost(t, p, "/responses")
		mutate(req)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, 403, resp.StatusCode)
	}
	require.Zero(t, hits.Load())
	resp, err := http.DefaultClient.Do(testPost(t, p, "/responses"))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 502, resp.StatusCode)
	require.Empty(t, resp.Header.Get("Location"))
	require.EqualValues(t, 1, hits.Load())
	p.Close()
	_, err = http.DefaultClient.Do(testPost(t, p, "/responses"))
	require.Error(t, err)
}

func TestInferenceProxyRequiresVerifiedHTTPS(t *testing.T) {
	for _, base := range []string{"", "http://localhost", "https://name:pass@example.org", "https://example.org?a=b", "https://example.org/path#fragment", "https://example.org/a/../b"} {
		_, err := Open(t.Context(), Endpoint{Protocol: Responses, BaseURL: base, Key: "fixture"})
		require.ErrorIs(t, err, ErrEndpoint)
	}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS server received a request") }))
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, err := Open(ctx, Endpoint{Protocol: Responses, BaseURL: s.URL, Key: "fixture"})
	require.NoError(t, err)
	defer p.Close()
	resp, err := http.DefaultClient.Do(testPost(t, p, "/responses"))
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, 502, resp.StatusCode)
}
