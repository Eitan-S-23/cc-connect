package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const defaultNativeProbeTimeout = 15 * time.Second

var nativeProbeTimeout = defaultNativeProbeTimeout

type nativeModelCache struct {
	mu        sync.Mutex
	key       string
	names     map[string]bool
	routes    map[string]string
	checked   time.Time
	pending   chan struct{}
	routeGate chan struct{}
}

func nativeModelKey(command core.ModelCatalogCommand) string {
	file, err := exec.LookPath(command.Command)
	if err != nil {
		return command.Key()
	}
	info, err := os.Stat(file)
	if err != nil {
		return command.Key()
	}
	return fmt.Sprintf("%s:%s:%d:%d", command.Key(), file, info.Size(), info.ModTime().UnixNano())
}

func (a *Agent) invalidateNativeModels() {
	a.nativeModels.mu.Lock()
	a.nativeModels.checked = time.Time{}
	a.nativeModels.routes = nil
	a.nativeModels.mu.Unlock()
}

func (a *Agent) nativeModelNames(ctx context.Context, command core.ModelCatalogCommand) (string, map[string]bool, error) {
	cache := &a.nativeModels
	key := nativeModelKey(command)
	for {
		cache.mu.Lock()
		if cache.key == key && len(cache.names) > 0 && time.Since(cache.checked) < 15*time.Minute {
			names := cache.names
			cache.mu.Unlock()
			return key, names, nil
		}
		if cache.pending != nil {
			done := cache.pending
			cache.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return key, nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		cache.pending = done
		cache.mu.Unlock()
		queryCtx, cancel := context.WithTimeout(ctx, nativeProbeTimeout)
		// `models` in the API backend reports the installed CLI's native
		// catalog without requiring personal OAuth or querying Provider /models.
		out, err := command.Output(queryCtx, "--settings", `{"modelProvider":"gemini"}`, "models")
		cancel()
		names := map[string]bool{}
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if match := agyModelLine.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
					names[match[1]] = true
				}
			}
			if len(names) == 0 {
				err = &core.ModelRefreshError{Reason: "invalid_native_catalog"}
			}
		}
		cache.mu.Lock()
		if err == nil {
			cache.key, cache.names, cache.routes, cache.checked = key, names, map[string]string{}, time.Now()
		} else if cache.key == key && len(cache.names) > 0 {
			// Retain the last good native catalog on a transient refresh failure.
			names, err = cache.names, nil
			cache.checked = time.Now().Add(-15*time.Minute + 30*time.Second)
			slog.Warn("antigravity: native catalog refresh failed; retaining the last verified catalog")
		}
		cache.pending = nil
		close(done)
		cache.mu.Unlock()
		if err != nil {
			return key, nil, fmt.Errorf("antigravity: native model catalog unavailable; refresh models or select an explicit model route: %w", err)
		}
		return key, names, nil
	}
}

func (a *Agent) routeModel(ctx context.Context, model string, command core.ModelCatalogCommand) (string, error) {
	if model == "" || strings.Contains(model, "://") || catalogEnv(core.MergeEnv(os.Environ(), command.Env), "GOOGLE_GEMINI_BASE_URL") == "" {
		return model, nil
	}
	key, names, err := a.nativeModelNames(ctx, command)
	if err != nil {
		return "", err
	}
	if names[model] {
		return model, nil
	}
	cache := &a.nativeModels
	cache.mu.Lock()
	if routed, ok := cache.routes[model]; cache.key == key && ok {
		cache.mu.Unlock()
		return routed, nil
	}
	if cache.routeGate == nil {
		cache.routeGate = make(chan struct{}, 1)
	}
	gate := cache.routeGate
	cache.mu.Unlock()
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-gate }()
	cache.mu.Lock()
	if routed, ok := cache.routes[model]; cache.key == key && ok {
		cache.mu.Unlock()
		return routed, nil
	}
	cache.mu.Unlock()
	// The catalog contains effort-suffixed IDs; base aliases and configured
	// native names must also be checked before treating a name as custom.
	queryCtx, cancel := context.WithTimeout(ctx, nativeProbeTimeout)
	defer cancel()
	out, queryErr := command.OutputWithExit(queryCtx, "--settings", `{"modelProvider":"gemini"}`, "--model", model, "--output-format", "json", "-p", "/effort")
	if queryCtx.Err() != nil {
		return "", fmt.Errorf("antigravity: native model probe failed: %w", queryCtx.Err())
	}
	var result effortResult
	if json.Unmarshal(out, &result) != nil || !result.local() {
		return "", &core.ModelRefreshError{Reason: "native_model_unverified"}
	}
	routed := model
	if queryErr != nil {
		if result.Status != "ERROR" || !strings.HasPrefix(result.Error, "invalid model selection (") || !strings.Contains(result.Error, "is not recognized as a known model or custom model in settings") {
			return "", &core.ModelRefreshError{Reason: "native_model_unverified"}
		}
		routed = "gemini-api://" + model
	} else if result.Status != "SUCCESS" {
		return "", &core.ModelRefreshError{Reason: "native_model_unverified"}
	}
	cache.mu.Lock()
	if cache.key == key {
		if cache.routes == nil {
			cache.routes = map[string]string{}
		}
		cache.routes[model] = routed
	}
	cache.mu.Unlock()
	return routed, nil
}
