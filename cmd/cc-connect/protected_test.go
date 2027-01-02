package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

func TestProtectedCLIRejectsRoutingAndAdminFlags(t *testing.T) {
	for _, args := range [][]string{{"send", "--project", "other"}, {"send", "--data-dir", "/tmp"}, {"send", "-s", "other"}, {"send", "--at-all"}, {"send", "--tts", "text"}, {"cron", "add", "--exec", "ignored"}, {"cron", "run", "id"}, {"upgrade", "confirm"}} {
		require.False(t, validProtectedCommand(args))
	}
	require.True(t, validProtectedCommand([]string{"send", "--file", "a.html"}))
	require.True(t, validProtectedCommand([]string{"cron", "list"}))
}

func TestProtectedCLIRealAttachmentRoundTrip(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("opt in to Bubblewrap")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CC_SESSION_KEY", "ambient-unused")
	t.Setenv("CC_PROJECT", "ambient-unused")
	t.Setenv("CC_DATA_DIR", "ambient-unused")
	got := make(chan core.SendRequest, 3)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req core.SendRequest
		if r.URL.Path != "/send" || r.Host != "unix" || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		got <- req
	})
	for _, protocol := range []credentialguard.Protocol{credentialguard.Messages, credentialguard.Responses} {
		cfg := credentialguard.Config{Endpoint: credentialguard.Endpoint{Key: "dummy", Protocol: protocol, BaseURL: "https://example.invalid"}, Scope: "test", WorkDir: t.TempDir(), DataDir: t.TempDir(), Access: credentialguard.Access{Handler: h, MaxAttachmentBytes: 100}}
		p, err := credentialguard.Prepare(t.Context(), cfg)
		require.NoError(t, err)
		func() {
			defer p.Close()
			ctx, cancel := context.WithCancel(credentialguard.WithProcess(t.Context(), p))
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-ec", `
test -z "$CC_SESSION_KEY$CC_DATA_DIR$CC_PROJECT"
test "$(command -v cc-connect)" = "$CC_CONNECT_BIN"
test ! -e /run/cc-delivery/api.sock
printf '<html>result</html>' > game.html
cc-connect send --file "$PWD/game.html" -m "ready"
if cc-connect send -p other --file "$PWD/game.html"; then exit 1; fi
if cc-connect send --file /usr/bin/true; then exit 1; fi
if cc-connect cron add --exec ignored; then exit 1; fi`)
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			require.NoError(t, credentialguard.Start(ctx, cmd))
			require.NoError(t, cmd.Wait(), out.String())
			require.Contains(t, out.String(), "Message sent successfully.")
			require.Len(t, got, 1)
			req := <-got
			require.Empty(t, req.Project)
			require.Empty(t, req.SessionKey)
			require.Equal(t, "ready", req.Message)
			require.Len(t, req.Files, 1)
			require.Equal(t, filepath.Base("game.html"), req.Files[0].FileName)
			require.Equal(t, "<html>result</html>", string(req.Files[0].Data))
		}()
	}
}
