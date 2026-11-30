package gemini

import (
	"context"
	"encoding/json"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogCommand() core.ModelCatalogCommand {
	a.mu.RLock()
	defer a.mu.RUnlock()
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	return core.ModelCatalogCommand{Command: a.cmd, Arguments: a.cliExtraArgs, WorkDir: a.workDir, Env: append(env, a.sessionEnv...)}
}

func (a *Agent) ModelCatalogKey() string { return a.catalogCommand().Key() }

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	out, err := a.catalogCommand().Output(ctx, "--list-models", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	var entries []struct {
		ID          string `json:"modelId"`
		DisplayName string `json:"displayName"`
	}
	if json.Unmarshal(out, &entries) != nil {
		return nil, &core.ModelRefreshError{Reason: "invalid_response"}
	}
	models := make([]core.ModelOption, 0, len(entries))
	for _, entry := range entries {
		models = append(models, core.ModelOption{Name: entry.ID, Desc: entry.DisplayName})
	}
	return models, nil
}
