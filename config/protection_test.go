package config

import (
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
	"github.com/stretchr/testify/require"
)

func TestProtectionCatalog(t *testing.T) {
	base := filepath.ToSlash(t.TempDir())
	var cfg Config
	_, err := toml.Decode(`
[[projects]]
name="p"
protect_hide=[".env.local","sub/keys"]
[[projects.protect_directories]]
name="docs"
path='`+base+`'
[projects.agent]
type="fixture"
[projects.agent.options]
codex_home="private"
env={CLAUDE_CONFIG_DIR="other", OTHER="not-a-root"}
`, &cfg)
	require.NoError(t, err)
	p := cfg.Projects[0]
	require.Len(t, p.ProtectDirectories, 1)
	require.False(t, p.ProtectDirectories[0].Writable)
	require.ElementsMatch(t, []string{"other", "private"}, cfg.ProtectedRoots())
	p.ProtectDirectories[0].Path = filepath.FromSlash(base)
	require.NoError(t, validateProtection("p", p))
	p.ProtectDirectories = append(p.ProtectDirectories, credentialguard.Directory{Name: "docs", Path: t.TempDir()})
	require.Error(t, validateProtection("p", p))
	p.ProtectDirectories = nil
	p.ProtectHide = []string{"../secret"}
	require.Error(t, validateProtection("p", p))
}
