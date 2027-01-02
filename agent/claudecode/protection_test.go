package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

func TestProtectionRejectsUnsupportedClaudeRoutes(t *testing.T) {
	a := &Agent{workDir: t.TempDir(), cmd: "claude", activeIdx: -1, mode: "default", routerURL: "https://example.invalid"}
	a.SetCredentialProtectionCheck(func() bool { return true })
	_, err := a.StartSession(t.Context(), "")
	require.ErrorIs(t, err, credentialguard.ErrRuntime)
	r := core.ProtectionRequest{Scope: "test", DataDir: t.TempDir(), Provider: core.ProviderConfig{APIKey: "fixture"}}
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrRuntime)
	a.routerURL = ""
	r.Provider.Env = map[string]string{"CLOUD_PROFILE": "dummy"}
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrEndpoint)
	r.Provider.Env = nil
	a.pluginDirs = []string{"extra"}
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrRuntime)
}

func TestProtectionClaudeSpawnAndRevoke(t *testing.T) {
	if os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("requires bubblewrap")
	}
	bin := filepath.Join(t.TempDir(), "claude-fixture")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -e
if [ "$1" = "--version" ]; then
  test -z "$ANTHROPIC_AUTH_TOKEN"
  exit 0
fi
test -z "$EXTRA_PRIVATE"
test -z "$ANTHROPIC_API_KEY"
test -n "$ANTHROPIC_AUTH_TOKEN"
test "$ANTHROPIC_AUTH_TOKEN" != "fixture-credential"
test "$CLAUDE_CONFIG_DIR" = /run/cc-home
case "$ANTHROPIC_BASE_URL" in http://127.0.0.1:*) ;; *) exit 5 ;; esac
echo ok > ready
cat >/dev/null
`), 0700))
	t.Setenv("EXTRA_PRIVATE", "inherited")
	a := &Agent{workDir: t.TempDir(), cmd: bin, activeIdx: -1, mode: "default", configEnv: []string{"EXTRA_PRIVATE=static"}}
	r := core.ProtectionRequest{Scope: "test", DataDir: t.TempDir(), Provider: core.ProviderConfig{APIKey: "fixture-credential"}}
	s, err := a.StartProtectedSession(t.Context(), "", r)
	require.NoError(t, err)
	cs := s.(*claudeSession)
	require.Nil(t, cs.ccHooks)
	require.Empty(t, cs.promptFilePath)
	content, err := cs.userContent("review", "m", []core.ImageAttachment{{Data: []byte("image")}}, []core.FileAttachment{{FileName: "file.txt", Data: []byte("file")}})
	require.NoError(t, err)
	require.Len(t, content, 2)
	require.Contains(t, content[1]["text"], credentialguard.Home)
	require.NoDirExists(t, filepath.Join(a.workDir, ".cc-connect"))
	require.NotContains(t, strings.Join(cs.cmd.Env, " "), r.Provider.APIKey)
	require.NotContains(t, strings.Join(cs.cmd.Args, " "), r.Provider.APIKey)
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(a.workDir, "ready")); return err == nil }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, s.Close())
}

func TestProtectionDisablesAmbientCredentialProbes(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "daily-fixture")
	p := core.ProviderConfig{Name: "third-party", BaseURL: "https://example.invalid"}
	a := &Agent{providers: []core.ProviderConfig{p}, activeIdx: 0}
	a.SetCredentialProtectionCheck(func() bool { return true })
	url, headers := a.modelAPISettings()
	require.Empty(t, url)
	require.Empty(t, headers)
	_, err := a.RefreshModels(t.Context())
	require.ErrorIs(t, err, credentialguard.ErrRuntime)
	_, err = a.GetUsage(t.Context())
	require.ErrorIs(t, err, credentialguard.ErrRuntime)
	p.APIKey = "dedicated-fixture"
	_, ok := a.ProviderQuotaCredentials(p)
	require.False(t, ok)
	require.NotEmpty(t, a.AvailableModels(t.Context()))
	require.Equal(t, defaultClaudeReasoningEfforts, a.AvailableReasoningEfforts())
	a.SetCredentialProtectionCheck(func() bool { return false })
	_, headers = a.modelAPISettings()
	require.NotEmpty(t, headers)
}
