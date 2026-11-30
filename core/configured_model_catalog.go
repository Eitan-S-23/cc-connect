package core

import (
	"context"
	"os"
	"runtime"
	"strings"
)

// ConfiguredModelCatalog is an opt-in catalog for adapters that relay to an
// arbitrary backend without a read-only native model discovery operation.
type ConfiguredModelCatalog struct {
	endpoint string
	keyEnv   string
}

func NewConfiguredModelCatalog(opts map[string]any) ConfiguredModelCatalog {
	endpoint, _ := opts["model_catalog_url"].(string)
	keyEnv, _ := opts["model_catalog_api_key_env"].(string)
	return ConfiguredModelCatalog{endpoint: strings.TrimSpace(endpoint), keyEnv: strings.TrimSpace(keyEnv)}
}

func (c ConfiguredModelCatalog) CopyOptions(opts map[string]any) {
	if c.endpoint != "" {
		opts["model_catalog_url"] = c.endpoint
		opts["model_catalog_api_key_env"] = c.keyEnv
	}
}

func (c ConfiguredModelCatalog) headers() map[string]string {
	if c.keyEnv != "" {
		if key := os.Getenv(c.keyEnv); key != "" {
			return map[string]string{"Authorization": "Bearer " + key}
		}
	}
	return nil
}

func (c ConfiguredModelCatalog) ModelCatalogKey() string {
	return ModelCatalogKey(c.endpoint, c.headers())
}

func (c ConfiguredModelCatalog) RefreshModels(ctx context.Context) ([]ModelOption, error) {
	if c.endpoint == "" {
		return nil, &ModelRefreshError{Reason: "unsupported"}
	}
	headers := c.headers()
	if c.keyEnv != "" && len(headers) == 0 {
		return nil, &ModelRefreshError{Reason: "invalid_endpoint"}
	}
	return FetchModelCatalogAt(ctx, c.endpoint, headers)
}

// ModelCatalogEnv returns the value the spawned CLI would receive, including
// config/provider overrides. Do not fall back through an explicit empty value.
func ModelCatalogEnv(overrides []string, name string) string {
	for i := len(overrides) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(overrides[i], "=")
		if ok && (key == name || (runtime.GOOS == "windows" && strings.EqualFold(key, name))) {
			return value
		}
	}
	return os.Getenv(name)
}
