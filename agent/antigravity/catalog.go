package antigravity

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) catalogCommandLocked() core.ModelCatalogCommand {
	return a.catalogCommandForLocked(a.activeIdx)
}

func (a *Agent) catalogCommandForLocked(providerIdx int) core.ModelCatalogCommand {
	return core.ModelCatalogCommand{Command: a.cmd, Arguments: a.cliExtraArgs, WorkDir: a.workDir, Env: a.commandEnvForLocked(providerIdx)}
}

func (a *Agent) ModelCatalogKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.catalogCommandLocked().Key()
}

var agyModelLine = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9._/-]*)(?:\t+| {2,})([^\r\n]+)$`)

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	a.invalidateNativeModels()
	a.mu.RLock()
	command := a.catalogCommandLocked()
	a.mu.RUnlock()
	env := core.MergeEnv(os.Environ(), command.Env)
	if base := catalogEnv(env, "GOOGLE_GEMINI_BASE_URL"); base != "" {
		key := catalogEnv(env, "GEMINI_API_KEY")
		if key == "" {
			key = catalogEnv(env, "GOOGLE_API_KEY")
		}
		return fetchProviderModels(ctx, base, key)
	}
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
	routed, err := a.routeModel(ctx, model, command)
	if err != nil {
		return err
	}
	levels, err := queryEffortLevels(ctx, command, routed)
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

type effortResult struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Error    string `json:"error"`
	NumTurns *int   `json:"num_turns"`
}

func (r effortResult) local() bool { return r.NumTurns != nil && *r.NumTurns == 0 }

func queryEffortLevels(ctx context.Context, command core.ModelCatalogCommand, model string) ([]string, error) {
	// Agy normally lists supported levels when the highest level is rejected.
	// Do not spend a separate invocation reading the current level first.
	const highest = "max"
	result, err := probeEffort(ctx, command, model, highest)
	if err != nil {
		if levels, ok := rejectedEffortLevels(result, highest); ok {
			return levels, nil
		}
		return nil, err
	}
	// If max is valid, verify the remaining choices concurrently within the
	// same command deadline. Each probe is a local slash command, not a turn.
	type choice struct {
		level  string
		result effortResult
		err    error
	}
	lower := effortNames[:len(effortNames)-1]
	choices := make(chan choice, len(lower))
	for _, level := range lower {
		go func() {
			result, err := probeEffort(ctx, command, model, level)
			choices <- choice{level, result, err}
		}()
	}
	verified := []string{highest}
	var reports [][]string
	for range lower {
		got := <-choices
		if got.err == nil {
			verified = append(verified, got.level)
		} else if levels, ok := rejectedEffortLevels(got.result, got.level); ok {
			reports = append(reports, levels)
		} else if err == nil {
			err = got.err
		}
	}
	if err != nil {
		return nil, err
	}
	for _, levels := range reports {
		if len(levels) != len(verified) {
			return nil, &core.ModelRefreshError{Reason: "invalid_response"}
		}
		for _, level := range verified {
			if !slices.Contains(levels, level) {
				return nil, &core.ModelRefreshError{Reason: "invalid_response"}
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(effortNames), func(level string) bool { return !slices.Contains(verified, level) }), nil
}

func probeEffort(ctx context.Context, command core.ModelCatalogCommand, model, candidate string) (effortResult, error) {
	args := []string{"--output-format", "json"}
	if model != "" {
		args = append(args, "--model", model)
	}
	out, err := command.OutputWithExit(ctx, append(args, "--effort", candidate, "-p", "/effort")...)
	var result effortResult
	if json.Unmarshal(out, &result) != nil || !result.local() {
		if err != nil {
			return effortResult{}, err
		}
		return effortResult{}, &core.ModelRefreshError{Reason: "invalid_response"}
	}
	if err != nil {
		return result, err
	}
	if result.Status != "SUCCESS" || canonicalEffort(result.Response) != candidate {
		return effortResult{}, &core.ModelRefreshError{Reason: "invalid_response"}
	}
	return result, nil
}

func rejectedEffortLevels(result effortResult, candidate string) ([]string, bool) {
	if !result.local() || result.Status != "ERROR" || !strings.HasPrefix(result.Error, "invalid model selection (") {
		return nil, false
	}
	_, text, ok := strings.Cut(result.Error, ` has no "`+candidate+`" effort (available:`)
	if !ok || !strings.HasSuffix(text, ")") {
		return nil, false
	}
	var levels []string
	for _, field := range strings.Split(strings.TrimSuffix(text, ")"), ",") {
		level := canonicalEffort(field)
		if level == "" || level == candidate || slices.Contains(levels, level) {
			return nil, false
		}
		levels = append(levels, level)
	}
	return levels, len(levels) > 0
}

type effortVerification struct{ model, key, effort string }

func (a *Agent) turnEffort(ctx context.Context, model string) string {
	a.mu.RLock()
	idx := a.activeIdx
	a.mu.RUnlock()
	return a.turnEffortFor(ctx, model, idx)
}

// turnEffortFor 按会话启动时固定的 provider 下标计算本轮推理强度，
// 避免其他会话切换 active provider 后影响本会话的校验与路由。
func (a *Agent) turnEffortFor(ctx context.Context, model string, providerIdx int) string {
	a.mu.RLock()
	effort := a.effort
	if effort == "" || model != a.effectiveModelForLocked(providerIdx) {
		a.mu.RUnlock()
		return ""
	}
	command := a.catalogCommandForLocked(providerIdx)
	verification := effortVerification{model: model, key: command.Key(), effort: effort}
	if a.effortModel == model && a.effortKey == verification.key {
		ok := slices.Contains(a.effortLevels, effort)
		a.mu.RUnlock()
		if ok {
			return effort
		}
		return ""
	}
	if a.effortVerified == verification {
		a.mu.RUnlock()
		return effort
	}
	a.mu.RUnlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	routed, err := a.routeModel(ctx, model, command)
	if err != nil {
		slog.Warn("antigravity: cannot verify reasoning model route", "error", err)
		return ""
	}
	if _, err := probeEffort(ctx, command, routed, effort); err != nil {
		slog.Warn("antigravity: could not verify saved reasoning effort; using CLI default", "error", err)
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.effort != effort || a.effectiveModelForLocked(providerIdx) != model || a.catalogCommandForLocked(providerIdx).Key() != verification.key {
		return ""
	}
	a.effortVerified = verification
	return effort
}
