package iflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogSettings() (string, map[string]string) {
	a.mu.RLock()
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	env = append(env, a.sessionEnv...)
	a.mu.RUnlock()
	var settings struct {
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
	}
	if home, err := os.UserHomeDir(); err == nil {
		if data, err := os.ReadFile(filepath.Join(home, ".iflow", "settings.json")); err == nil {
			_ = json.Unmarshal(data, &settings)
		}
	}
	baseURL := core.ModelCatalogEnv(env, "IFLOW_baseUrl")
	if baseURL == "" {
		baseURL = core.ModelCatalogEnv(env, "IFLOW_BASE_URL")
	}
	key := core.ModelCatalogEnv(env, "IFLOW_apiKey")
	if key == "" {
		key = core.ModelCatalogEnv(env, "IFLOW_API_KEY")
	}
	if baseURL == "" {
		baseURL = settings.BaseURL
	} else if baseURL != settings.BaseURL && key == "" {
		// Do not forward a profile's credentials to a different host.
		return "", nil
	}
	if key == "" {
		key = settings.APIKey
	}
	if baseURL == "" || key == "" {
		return "", nil
	}
	return strings.TrimRight(baseURL, "/") + "/models", map[string]string{"Authorization": "Bearer " + key}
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
