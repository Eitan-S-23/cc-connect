package qoder

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogCommand() core.ModelCatalogCommand {
	a.mu.Lock()
	defer a.mu.Unlock()
	return core.ModelCatalogCommand{
		Command: a.cmd, Arguments: a.cliExtraArgs, WorkDir: a.workDir,
		Env: append(append([]string(nil), a.configEnv...), a.sessionEnv...),
	}
}

func (a *Agent) ModelCatalogKey() string { return a.catalogCommand().Key() }

var qoderModelLine = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9._:/-]*)(?:\s+-\s+|[\t ]{2,})(.+)$`)

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	out, err := a.catalogCommand().Output(ctx, "--list-models")
	if err != nil {
		return nil, err
	}
	var models []core.ModelOption
	var entries []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(out, &entries) == nil {
		for _, entry := range entries {
			if entry.ID != "" {
				models = append(models, core.ModelOption{Name: entry.ID, Desc: entry.Name})
			}
		}
		return models, nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if m := qoderModelLine.FindStringSubmatch(line); m != nil && !strings.EqualFold(m[1], "id") && !strings.EqualFold(m[1], "model") {
			models = append(models, core.ModelOption{Name: m[1], Desc: m[2]})
		}
	}
	return models, nil
}
