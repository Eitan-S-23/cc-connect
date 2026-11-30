package antigravity

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogCommandLocked() core.ModelCatalogCommand {
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	return core.ModelCatalogCommand{Command: a.cmd, Arguments: a.cliExtraArgs, WorkDir: a.workDir, Env: append(env, a.sessionEnv...)}
}

func (a *Agent) ModelCatalogKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.catalogCommandLocked().Key()
}

var agyModelLine = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9._/-]*)[\t ]{2,}([^\r\n]+)$`)

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	a.mu.RLock()
	command := a.catalogCommandLocked()
	a.mu.RUnlock()
	out, err := command.Output(ctx, "models")
	if err != nil {
		return nil, err
	}
	var models []core.ModelOption
	for _, line := range strings.Split(string(out), "\n") {
		if m := agyModelLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			models = append(models, core.ModelOption{Name: m[1], Desc: strings.TrimSpace(m[2])})
		}
	}
	if len(models) == 0 {
		return nil, &core.ModelRefreshError{Reason: "invalid_response"}
	}
	return models, nil
}

var effortNames = []string{"low", "medium", "high", "xhigh", "max"}

func canonicalEffort(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if slices.Contains(effortNames, effort) {
		return effort
	}
	return ""
}

func (a *Agent) SetReasoningEffort(effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.effort = canonicalEffort(effort)
}

func (a *Agent) GetReasoningEffort() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.effort
}

func (a *Agent) ReasoningEffortAppliesPerTurn() bool { return true }

func (a *Agent) AvailableReasoningEfforts() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.effortModel == a.effectiveModelLocked() && a.effortKey == a.catalogCommandLocked().Key() {
		return slices.Clone(a.effortLevels)
	}
	return nil
}

func (a *Agent) RefreshReasoningEfforts(ctx context.Context) error {
	a.mu.RLock()
	model, command := a.effectiveModelLocked(), a.catalogCommandLocked()
	a.mu.RUnlock()
	args := []string{"--output-format", "json"}
	if model != "" {
		args = append(args, "--model", model)
	}
	out, err := command.Output(ctx, append(args, "-p", "/effort")...)
	if err != nil {
		return err
	}
	levels, err := parseEffortReport(out)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := command.Key()
	if model != a.effectiveModelLocked() || key != a.catalogCommandLocked().Key() {
		return &core.ModelRefreshError{Reason: "provider_changed"}
	}
	a.effortModel, a.effortKey, a.effortLevels = model, key, levels
	return nil
}

var availableEffortLine = regexp.MustCompile(`(?im)\bavailable(?:\s+efforts?|\s+levels?|\s+tiers?)*\s*:\s*([a-z ,/|\t-]+)`)

func parseEffortReport(out []byte) ([]string, error) {
	var result struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	text := strings.TrimSpace(string(out))
	if json.Unmarshal(out, &result) == nil {
		if result.Status != "" && !strings.EqualFold(result.Status, "success") {
			return nil, &core.ModelRefreshError{Reason: "cli"}
		}
		text = result.Response
	}
	if m := availableEffortLine.FindStringSubmatch(text); m != nil {
		var levels []string
		for _, field := range strings.FieldsFunc(m[1], func(r rune) bool { return strings.ContainsRune(", /|\t", r) }) {
			if effort := canonicalEffort(field); effort != "" && !slices.Contains(levels, effort) {
				levels = append(levels, effort)
			}
		}
		if len(levels) > 0 {
			return levels, nil
		}
	}
	if text = strings.ToLower(text); strings.Contains(text, "not adjustable") || strings.Contains(text, "isn't adjustable") || strings.Contains(text, "fixed reasoning") {
		return nil, nil
	}
	return nil, &core.ModelRefreshError{Reason: "invalid_response"}
}

func (a *Agent) turnEffort(ctx context.Context, model string) string {
	a.mu.RLock()
	effort, sameModel := a.effort, model == a.effectiveModelLocked()
	cached := a.effortModel == model && a.effortKey == a.catalogCommandLocked().Key()
	a.mu.RUnlock()
	if effort == "" || !sameModel {
		return ""
	}
	if !cached {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := a.RefreshReasoningEfforts(ctx); err != nil {
			slog.Warn("antigravity: could not verify saved reasoning effort; using CLI default", "error", err)
			return ""
		}
	}
	if a.GetModel() == model && slices.Contains(a.AvailableReasoningEfforts(), effort) {
		return effort
	}
	return ""
}
