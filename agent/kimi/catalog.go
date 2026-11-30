package kimi

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogSettings() (string, map[string]string) {
	a.mu.RLock()
	model := core.GetProviderModel(a.providers, a.activeIdx, a.model)
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	env = append(env, a.sessionEnv...)
	a.mu.RUnlock()

	key := core.ModelCatalogEnv(env, "KIMI_API_KEY")
	baseURL := core.ModelCatalogEnv(env, "KIMI_BASE_URL")
	if baseURL == "" && key != "" {
		baseURL = core.ModelCatalogEnv(env, "KIMI_CODE_BASE_URL")
	}
	if baseURL == "" || key == "" {
		profileURL, profileKey := kimiProfileProvider(env, model)
		if baseURL == "" {
			baseURL = profileURL
		}
		if key == "" && baseURL == profileURL {
			key = profileKey
		}
	}
	if baseURL == "" || key == "" {
		return "", nil
	}
	return strings.TrimRight(baseURL, "/") + "/models", map[string]string{"Authorization": "Bearer " + key}
}

func kimiProfileProvider(env []string, model string) (string, string) {
	dir := core.ModelCatalogEnv(env, "KIMI_SHARE_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", ""
		}
		dir = filepath.Join(home, ".kimi")
	}
	var config struct {
		DefaultModel string `toml:"default_model"`
		Models       map[string]struct {
			Provider string `toml:"provider"`
		} `toml:"models"`
		Providers map[string]struct {
			Type    string `toml:"type"`
			BaseURL string `toml:"base_url"`
			APIKey  string `toml:"api_key"`
		} `toml:"providers"`
	}
	if _, err := toml.DecodeFile(filepath.Join(dir, "config.toml"), &config); err != nil {
		return "", ""
	}
	if model == "" {
		model = config.DefaultModel
	}
	provider := config.Providers[config.Models[model].Provider]
	switch provider.Type {
	case "kimi", "openai_legacy", "openai_responses":
		return provider.BaseURL, provider.APIKey
	default:
		return "", ""
	}
}

func (a *Agent) ModelCatalogKey() string {
	url, headers := a.catalogSettings()
	return core.ModelCatalogKey(url, headers)
}

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	url, headers := a.catalogSettings()
	if url == "" {
		return nil, &core.ModelRefreshError{Reason: "unsupported"}
	}
	return core.FetchModelCatalogAt(ctx, url, headers)
}
