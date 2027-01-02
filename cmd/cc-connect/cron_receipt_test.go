//go:build !windows

package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestCronCLIRequestIDAndUnicodeList(t *testing.T) {
	t.Setenv("CC_CONNECT_BIN", "")
	t.Setenv("CC_PROJECT", "")
	t.Setenv("CC_SESSION_KEY", "")
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir("run", 0700))
	listener, err := net.Listen("unix", "run/api.sock")
	require.NoError(t, err)
	id := make(chan string, 1)
	mixed := strings.Repeat("周报🗞a", 20)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cron/add":
			var q map[string]string
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
			}
			id <- q["request_id"]
			_, _ = io.WriteString(w, `{"id":"j","cron_expr":"0 9 * * *","prompt":"report"}`)
		case "/cron/list":
			_ = json.NewEncoder(w).Encode([]map[string]string{
				{"prompt": mixed}, {"exec": strings.Repeat("x", 65)}, {"prompt": mixed, "description": "简报🚀"},
			})
		default:
			t.Errorf("unexpected endpoint %q", r.URL.Path)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() { require.NoError(t, server.Close()) }()

	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { require.NoError(t, r.Close()) }()
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	runCronAdd([]string{"--data-dir", ".", "--cron", "0 9 * * *", "--prompt", "report", "--request-id", "ticket-42"})
	runCronList([]string{"--data-dir", "."})
	require.NoError(t, w.Close())
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	require.True(t, utf8.Valid(raw))
	require.Contains(t, string(raw), truncate(mixed, 60))
	require.Contains(t, string(raw), truncate("🖥 "+strings.Repeat("x", 65), 60))
	require.Contains(t, string(raw), "简报🚀")
	require.Equal(t, "ticket-42", <-id)
}
