package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

func validateProtection(prefix string, p ProjectConfig) error {
	seen := map[string]bool{}
	for i, d := range p.ProtectDirectories {
		if !credentialguard.ValidDirectory(d) || seen[d.Name] {
			return fmt.Errorf("config: %s.protect_directories[%d] requires a unique name and an absolute directory", prefix, i)
		}
		seen[d.Name] = true
	}
	for i, s := range p.ProtectHide {
		if !credentialguard.ValidMask(s) {
			return fmt.Errorf("config: %s.protect_hide[%d] must be a clean relative path", prefix, i)
		}
	}
	return nil
}

// ProtectedRoots returns only agent home paths, never provider environments.
func (c *Config) ProtectedRoots() []string {
	var roots []string
	collect := func(name, value string) {
		switch strings.ToUpper(name) {
		case "CODEX_HOME", "CLAUDE_CONFIG_DIR", "GEMINI_CLI_HOME", "GH_CONFIG_DIR", "OPENCODE_CONFIG_DIR", "CURSOR_CONFIG_DIR", "COPILOT_HOME":
			if value != "" {
				roots = append(roots, value)
			}
		}
	}
	for _, p := range c.Projects {
		for name, v := range p.Agent.Options {
			if s, ok := v.(string); ok {
				collect(name, s)
			}
		}
		switch env := p.Agent.Options["env"].(type) {
		case map[string]string:
			for k, v := range env {
				collect(k, v)
			}
		case map[string]any:
			for k, v := range env {
				if s, ok := v.(string); ok {
					collect(k, s)
				}
			}
		case []string:
			for _, x := range env {
				key, v, _ := strings.Cut(x, "=")
				collect(key, v)
			}
		case []any:
			for _, x := range env {
				if s, ok := x.(string); ok {
					key, v, _ := strings.Cut(s, "=")
					collect(key, v)
				}
			}
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}
