package core

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type retryUpdateTransport func(*http.Request) (*http.Response, error)

func (f retryUpdateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type truncatedUpdateBody struct{ sent bool }

func (b *truncatedUpdateBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "partial"), nil
	}
	return 0, io.ErrUnexpectedEOF
}
func (*truncatedUpdateBody) Close() error { return nil }

func TestUpdateInterruptedDownloadRetriesWholeTrustedRequest(t *testing.T) {
	calls := 0
	u := &releaseUpdater{repository: "owner/repo", apiBase: "https://api.example.invalid/repos/", token: "test-value", client: &http.Client{}}
	u.client.Transport = retryUpdateTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.example.invalid/repos/owner/repo/releases/assets/1" {
			t.Fatal("retry moved to a different origin")
		}
		var body io.ReadCloser = io.NopCloser(strings.NewReader("complete"))
		if calls < 3 {
			body = &truncatedUpdateBody{}
		}
		return &http.Response{StatusCode: 200, Body: body, Header: http.Header{}}, nil
	})
	data, err := u.downloadContext(context.Background(), "https://api.example.invalid/repos/owner/repo/releases/assets/1", 100, time.Second*3, "application/octet-stream")
	if err != nil || string(data) != "complete" || calls != 3 {
		t.Fatalf("complete bounded download: data=%q calls=%d err=%v", data, calls, err)
	}
}

func TestUpdatePermanentHTTPFailureDoesNotRetry(t *testing.T) {
	calls := 0
	u := &releaseUpdater{client: &http.Client{Transport: retryUpdateTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("denied")), Header: http.Header{}}, nil
	})}}
	if _, err := u.download("https://example.invalid/asset", 100, time.Second); err == nil || calls != 1 {
		t.Fatalf("permanent failure retried: %d %v", calls, err)
	}
}
