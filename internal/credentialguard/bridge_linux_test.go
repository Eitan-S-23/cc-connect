//go:build linux

package credentialguard

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
