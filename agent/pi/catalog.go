package pi

import (
	"context"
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

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	out, err := a.catalogCommand().Output(ctx, "--list-models")
	if err != nil {
		return nil, err
	}
	var models []core.ModelOption
	var inTable bool
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		if fields[0] == "provider" && fields[1] == "model" {
			inTable = true
			continue
		}
		if inTable && (fields[4] == "yes" || fields[4] == "no") && (fields[5] == "yes" || fields[5] == "no") {
			models = append(models, core.ModelOption{Name: fields[0] + "/" + fields[1]})
		}
	}
	return models, nil
}
