package codex

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/BurntSushi/toml"
)

func relayProjectConfigPresent(workDir string) bool {
	if workDir == "" {
		return true
	}
	dir, err := filepath.Abs(workDir)
	if err != nil {
		return true
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".codex", "config.toml")); !errors.Is(err, os.ErrNotExist) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// Copy provider/authentication inputs only. Daily MCP servers, plugins, profiles,
// permission rules and history must not run in the task's fresh adapter.
func (a *Agent) prepareRelayHome(original string) error {
	if a.workDir == "" {
		return errors.New("codex: relay requires an explicit workspace")
	}
	workspace, err := filepath.EvalSymlinks(a.workDir)
	if err != nil {
		return fmt.Errorf("codex: resolve relay workspace: %w", err)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	dir := filepath.Join(".cc-connect", "relay-codex", rand.Text())
	if err = root.MkdirAll(dir, 0700); err != nil {
		_ = root.Close()
		return err
	}
	failed := true
	defer func() {
		if failed {
			_ = root.RemoveAll(dir)
			_ = root.Close()
		}
	}()
	source, err := resolveCodexHomeForConfig(original)
	if err != nil {
		return err
	}
	var old map[string]any
	if _, err = toml.DecodeFile(filepath.Join(source, "config.toml"), &old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("codex: cannot parse provider configuration for isolated relay")
	}
	config := map[string]any{"cli_auth_credentials_store": "file", "disable_response_storage": true, "features": map[string]any{"apps": false, "multi_agent": false}}
	config["sandbox_workspace_write"] = map[string]any{"writable_roots": []string{}, "network_access": false, "exclude_tmpdir_env_var": true, "exclude_slash_tmp": true}
	if runtime.GOOS == "windows" {
		windowsConfig, configErr := relayWindowsSandboxConfig(old)
		if configErr != nil {
			return configErr
		}
		config["windows"] = windowsConfig
	}
	for _, key := range []string{"model_provider", "model_providers", "openai_base_url", "model"} {
		if value, ok := old[key]; ok {
			config[key] = value
		}
	}
	var encoded bytes.Buffer
	if err = toml.NewEncoder(&encoded).Encode(config); err != nil {
		return err
	}
	if err = root.WriteFile(filepath.Join(dir, "config.toml"), encoded.Bytes(), 0600); err != nil {
		return err
	}
	if auth, err := os.ReadFile(filepath.Join(source, "auth.json")); err == nil {
		if err = root.WriteFile(filepath.Join(dir, "auth.json"), auth, 0600); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("codex: cannot read authentication for isolated relay")
	}
	a.codexHome = filepath.Join(workspace, dir)
	a.relayRoot, a.relayDirectory = root, dir
	failed = false
	return nil
}

func relayWindowsSandboxConfig(original map[string]any) (map[string]any, error) {
	sandbox := "unelevated"
	windows, _ := original["windows"].(map[string]any)
	allowedModes, hasAllowedModes := windows["allowed_sandbox_implementations"]
	allowUnelevated, allowElevated := false, false
	if hasAllowedModes {
		values, ok := allowedModes.([]any)
		if !ok {
			return nil, errors.New("codex: invalid Windows sandbox allowlist for isolated relay")
		}
		for _, item := range values {
			value, ok := item.(string)
			if !ok {
				return nil, errors.New("codex: invalid Windows sandbox allowlist for isolated relay")
			}
			switch value {
			case "unelevated":
				allowUnelevated = true
			case "elevated":
				allowElevated = true
			}
		}
	}
	if configured, ok := windows["sandbox"]; ok {
		value, ok := configured.(string)
		if !ok || value != "elevated" && value != "unelevated" {
			return nil, errors.New("codex: unsupported Windows sandbox selection for isolated relay")
		}
		sandbox = value
	} else if hasAllowedModes {
		switch {
		case allowUnelevated:
		case allowElevated:
			sandbox = "elevated"
		default:
			return nil, errors.New("codex: no supported Windows sandbox backend is allowed for isolated relay")
		}
	}
	if hasAllowedModes && (sandbox == "unelevated" && !allowUnelevated || sandbox == "elevated" && !allowElevated) {
		return nil, errors.New("codex: configured Windows sandbox is not allowed for isolated relay")
	}
	result := map[string]any{"sandbox": sandbox}
	if hasAllowedModes {
		result["allowed_sandbox_implementations"] = allowedModes
	}
	return result, nil
}
