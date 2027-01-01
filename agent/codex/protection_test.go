package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

func protectionFixture(t *testing.T) (*Agent, core.ProtectionRequest) {
	t.Helper()
	a := &Agent{workDir: t.TempDir(), codexHome: t.TempDir(), model: "fixture", backend: "app_server", activeIdx: -1, mode: "yolo", configEnv: []string{"EXTRA_PRIVATE=fixture"}}
	a.SetCredentialProtectionCheck(func() bool { return true })
	r := core.ProtectionRequest{Scope: "test", DataDir: t.TempDir(), Provider: core.ProviderConfig{Name: "fixture", BaseURL: "https://example.invalid/v1", APIKey: "dummy-test-key"}}
	return a, r
}

func TestProtectionBlocksDailyAuthFallback(t *testing.T) {
	a, r := protectionFixture(t)
	_, err := a.StartSession(t.Context(), "")
	require.ErrorIs(t, err, credentialguard.ErrRuntime)
	require.NoError(t, os.WriteFile(filepath.Join(a.codexHome, "auth.json"), []byte("old-test-account"), 0600))
	clone, err := a.NewRelayExecutionAgent(core.RelayFullAccess)
	require.NoError(t, err)
	defer func() { require.NoError(t, clone.Stop()) }()
	require.NoDirExists(t, filepath.Join(a.workDir, ".cc-connect", "relay-codex"))
	_, err = clone.StartSession(t.Context(), "")
	require.ErrorIs(t, err, credentialguard.ErrRuntime)
	a.permissionProfile = "custom"
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrRuntime)
	a.permissionProfile = ""
	a.appServerURL = "ws://localhost"
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrRuntime)
	a.appServerURL = ""
	r.Provider.CodexHTTPHeaders = map[string]string{"Authorization": "fixture"}
	require.ErrorIs(t, a.CheckCredentialProtection(t.Context(), r), credentialguard.ErrEndpoint)
	require.Equal(t, "yolo", a.GetMode())
}

// The pinned CLI starts a real stdio server. command/exec performs only local
// checks and never asks a provider to generate model output.
func TestProtectionRealCodexProcess(t *testing.T) {
	bin := os.Getenv("CC_TEST_CODEX_BIN")
	if bin == "" || os.Getenv("CC_TEST_CREDENTIAL_GUARD") != "1" {
		t.Skip("requires pinned Codex and bubblewrap")
	}
	a, r := protectionFixture(t)
	a.cmd = bin
	t.Setenv("EXTRA_PRIVATE", "synthetic")
	outside := filepath.Join(a.codexHome, "auth.json")
	require.NoError(t, os.WriteFile(outside, []byte("old-test-account"), 0600))
	require.NoError(t, os.Symlink(outside, filepath.Join(a.workDir, "outside")))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	as, err := a.StartProtectedSession(ctx, "", r)
	require.NoError(t, err)
	defer func() { require.NoError(t, as.Close()) }()
	s := as.(*appServerSession)
	cmd := s.cmd
	require.NotContains(t, strings.Join(cmd.Env, " "), r.Provider.APIKey)
	require.NotContains(t, strings.Join(cmd.Args, " "), r.Provider.APIKey)
	require.NotNil(t, credentialguard.FromContext(s.ctx))
	prompt, images, err := s.stageInputs("review", "m", []core.ImageAttachment{{Data: []byte("image"), MimeType: "image/png"}}, []core.FileAttachment{{FileName: "file.txt", Data: []byte("file")}})
	require.NoError(t, err)
	require.Contains(t, prompt, credentialguard.Home)
	require.Len(t, images, 1)
	require.Equal(t, credentialguard.Home, filepath.Dir(images[0]))
	require.NoDirExists(t, filepath.Join(a.workDir, ".cc-connect"))
	var response struct {
		ExitCode int `json:"exitCode"`
	}
	err = s.request("command/exec", map[string]any{
		"command": []string{"/bin/sh", "-ec", `test "$(cat "$1")" = image && test ! -r outside && test -z "$EXTRA_PRIVATE" && echo ok > inside`, "sh", images[0]},
		"cwd":     a.workDir, "sandboxPolicy": map[string]any{"type": "dangerFullAccess"}, "timeoutMs": 10000,
	}, &response)
	require.NoError(t, err)
	require.Zero(t, response.ExitCode)
	require.FileExists(t, filepath.Join(a.workDir, "inside"))
	original, err := os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, "old-test-account", string(original))
	require.NoFileExists(t, filepath.Join(a.codexHome, "config.toml"))
}

func TestProtectionDisablesAmbientCredentialProbes(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "daily-fixture")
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
	require.Equal(t, defaultCodexReasoningEfforts, a.AvailableReasoningEfforts())
	a.SetCredentialProtectionCheck(func() bool { return false })
	_, headers = a.modelAPISettings()
	require.NotEmpty(t, headers)
}
