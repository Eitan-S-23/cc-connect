//go:build linux

package credentialguard

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeliveryPipesArePrivateSequentialAndRemoved(t *testing.T) {
	p := &Process{Proxy: &Proxy{ctx: t.Context()}}
	p.config.Access.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "unix" || r.URL.Path != "/send" {
			http.Error(w, "invalid", 400)
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read", 400)
			return
		}
		_, _ = w.Write(b)
	})
	require.NoError(t, p.listen())
	defer p.closeBridge()
	for _, name := range []string{"request", "response"} {
		s, err := os.Stat(filepath.Join(p.bridgeDir, name))
		require.NoError(t, err)
		require.NotZero(t, s.Mode()&os.ModeNamedPipe)
		require.Zero(t, s.Mode().Perm()&0077)
	}
	first, err := dialDelivery(p.bridgeDir)
	require.NoError(t, err)
	_, err = dialDelivery(p.bridgeDir)
	require.Error(t, err)
	require.NoError(t, first.Close())
	client := http.Client{Transport: deliveryTransport{dir: p.bridgeDir}, Timeout: 8 * time.Second}
	for _, size := range []int{128, 1 << 20, 1, 4096, 7} {
		want := bytes.Repeat([]byte{byte(size % 251)}, size)
		res, err := client.Post("http://unix/send", "application/octet-stream", bytes.NewReader(want))
		require.NoError(t, err)
		got, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.True(t, bytes.Equal(want, got))
	}
	p.closeBridge()
	require.NoDirExists(t, p.bridgeDir)
}

// The HTTP server interrupts its background Read between commands. That
// interrupt must never cancel the next request's context.
func TestDeliverySequentialContexts(t *testing.T) {
	p := &Process{Proxy: &Proxy{ctx: t.Context()}}
	var applied atomic.Int32
	p.config.Access.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Context().Err() != nil {
			http.Error(w, "cancelled", http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintf(w, "%d:%s:%s", applied.Add(1), r.URL.Path, body)
	})
	require.NoError(t, p.listen())
	defer p.closeBridge()
	c := &http.Client{Transport: deliveryTransport{dir: p.bridgeDir}, Timeout: 5 * time.Second}
	for i := 1; i <= 100; i++ {
		var resp *http.Response
		var err error
		path, body := "/cron/list", ""
		if i%2 != 0 {
			path, body = "/send", fmt.Sprintf("file-%d", i)
			resp, err = c.Post("http://unix"+path, "text/plain", bytes.NewBufferString(body))
		} else {
			resp, err = c.Get("http://unix" + path)
		}
		require.NoError(t, err, "operation %d", i)
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		require.Equal(t, 200, resp.StatusCode, "operation %d", i)
		require.Equal(t, fmt.Sprintf("%d:%s:%s", i, path, body), string(data))
	}
	require.EqualValues(t, 100, applied.Load())
}

func TestDeliveryAfterIdle(t *testing.T) {
	timeout := 75 * time.Millisecond
	delays := []time.Duration{3 * timeout, 5 * timeout}
	if os.Getenv("CC_TEST_DELIVERY_REAL_IDLE") == "1" {
		timeout = 2 * time.Minute
		delays = []time.Duration{125 * time.Second, 245 * time.Second, 605 * time.Second}
	}
	for _, delay := range delays {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("idle_%v_prior_%t", delay, warm), func(t *testing.T) {
				t.Parallel()
				p := &Process{Proxy: &Proxy{ctx: t.Context()}}
				var count atomic.Int32
				p.config.Access.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, err := io.Copy(io.Discard, r.Body); err != nil || r.Context().Err() != nil {
						http.Error(w, "cancelled", http.StatusForbidden)
						return
					}
					_, _ = fmt.Fprint(w, count.Add(1))
				})
				require.NoError(t, p.listenWithTimeout(timeout))
				defer p.closeBridge()
				c := &http.Client{Transport: deliveryTransport{dir: p.bridgeDir}, Timeout: 5 * time.Second}
				send := func(want int) {
					resp, err := c.Post("http://unix/send", "text/plain", bytes.NewBufferString("file"))
					require.NoError(t, err)
					data, err := io.ReadAll(resp.Body)
					require.NoError(t, resp.Body.Close())
					require.NoError(t, err)
					require.Equal(t, 200, resp.StatusCode)
					require.Equal(t, fmt.Sprint(want), string(data))
					require.EqualValues(t, want, count.Load())
				}
				n := 1
				if warm {
					send(n)
					n++
				}
				time.Sleep(delay)
				send(n)
				send(n + 1)
			})
		}
	}
}

func TestDeliveryMismatchedReceiptDoesNotReportBrokenIsolation(t *testing.T) {
	p := &Process{Proxy: &Proxy{ctx: t.Context()}}
	var received atomic.Int32
	p.config.Access.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		w.Header().Set(receiptHeader, "unrelated-receipt")
		w.WriteHeader(http.StatusOK)
	})
	require.NoError(t, p.listen())
	defer p.closeBridge()
	client := &http.Client{Transport: deliveryTransport{dir: p.bridgeDir}, Timeout: 5 * time.Second}
	resp, err := client.Post("http://unix/send", "application/json", http.NoBody)
	if resp != nil {
		require.NoError(t, resp.Body.Close())
	}
	require.EqualValues(t, 1, received.Load())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUnavailable)
	require.ErrorContains(t, err, "outcome unknown")
}
