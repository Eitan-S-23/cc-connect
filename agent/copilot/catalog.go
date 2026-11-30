package copilot

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) ModelCatalogKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	return (core.ModelCatalogCommand{Command: a.cmd, Arguments: a.cliExtraArgs, WorkDir: a.workDir, Env: append(env, a.sessionEnv...)}).Key()
}

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	a.mu.RLock()
	snapshot, provider := a.probeSnapshotLocked(), a.providerConfigLocked()
	a.mu.RUnlock()
	if provider != nil {
		// A BYOK session's model set is not the GitHub account's catalog.
		headers := make(map[string]string)
		switch strings.ToLower(provider.Type) {
		case "openai":
			if provider.APIKey != "" {
				headers["Authorization"] = "Bearer " + provider.APIKey
			}
		case "anthropic":
			if provider.APIKey != "" {
				headers["x-api-key"] = provider.APIKey
			}
			headers["anthropic-version"] = "2023-06-01"
		default:
			return nil, &core.ModelRefreshError{Reason: "unsupported"}
		}
		if provider.BearerToken != "" {
			headers["Authorization"] = "Bearer " + provider.BearerToken
		}
		for k, v := range provider.Headers {
			headers[k] = v
		}
		return core.FetchModelCatalog(ctx, provider.BaseURL, headers)
	}
	probe, err := newProbeSession(ctx, snapshot)
	if err != nil {
		return nil, &core.ModelRefreshError{Reason: "cli"}
	}
	defer probe.close()
	resp, err := probe.call(ctx, "models.list", struct{}{})
	if ctx.Err() != nil {
		return nil, &core.ModelRefreshError{Reason: "timeout"}
	}
	if err != nil || resp == nil || resp.Error != nil {
		return nil, &core.ModelRefreshError{Reason: "cli"}
	}
	var result struct {
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(resp.Result, &result) != nil {
		return nil, &core.ModelRefreshError{Reason: "invalid_response"}
	}
	models := make([]core.ModelOption, 0, len(result.Models))
	for _, model := range result.Models {
		models = append(models, core.ModelOption{Name: model.ID, Desc: model.Name})
	}
	return models, nil
}
