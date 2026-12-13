package codex

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

var routeID = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

const defaultThreadProvider = "cc_connect_responses"

func supportsThreadRoute(backend, server string, p core.ProviderConfig) bool {
	return (backend != "app_server" || appServerListenURL(server) == "") && p.BaseURL != "" && p.APIKey != "" && len(p.CodexHTTPHeaders) == 0 && (p.CodexWireAPI == "" || p.CodexWireAPI == "responses")
}

func (a *Agent) ValidateThreadProvider(thread string, p core.ProviderConfig) error {
	a.mu.RLock()
	home, dir, backend, server := a.codexHome, a.workDir, a.backend, a.appServerURL
	a.mu.RUnlock()
	if supportsThreadRoute(backend, server, p) {
		_, _, err := threadProviderRoute(home, dir, thread, p.BaseURL, nil)
		return err
	}
	return validateOriginalProvider(home, dir, thread, p)
}

func validateOriginalProvider(home, dir, thread string, p core.ProviderConfig) error {
	if thread == "" {
		return nil
	}
	id, err := originalThreadProvider(home, dir, thread)
	if err != nil {
		return err
	}
	name, _, _, _ := providerCodexConfig(p)
	if name == "" {
		name = "openai"
	}
	if name != id {
		return fmt.Errorf("codex: provider cannot resume this thread")
	}
	return nil
}

func originalThreadProvider(home, dir, thread string) (string, error) {
	if !routeID.MatchString(thread) {
		return "", fmt.Errorf("codex: invalid thread ID")
	}
	file, err := os.Open(findSessionFile(thread, home))
	if err != nil {
		return "", fmt.Errorf("codex: cannot read original thread metadata")
	}
	var meta struct {
		Type    string
		Payload struct {
			ID, Cwd       string
			ModelProvider string `json:"model_provider"`
		}
	}
	decodeErr := json.NewDecoder(io.LimitReader(file, 4<<20)).Decode(&meta)
	if closeErr := file.Close(); decodeErr != nil || closeErr != nil || meta.Type != "session_meta" || meta.Payload.ID != thread || !routeID.MatchString(meta.Payload.ModelProvider) {
		return "", fmt.Errorf("codex: original thread metadata unavailable")
	}
	if dir != "" && meta.Payload.Cwd != "" {
		abs, err := filepath.Abs(dir)
		rel, relErr := filepath.Rel(abs, meta.Payload.Cwd)
		if err != nil || relErr != nil || rel != "." {
			return "", fmt.Errorf("codex: thread belongs to another workspace")
		}
	}
	return meta.Payload.ModelProvider, nil
}

// A provider change must not rewrite the rollout, shared auth.json or the
// provider table used by other bots. Only route simple Responses endpoints.
func threadProviderRoute(home, dir, thread, endpoint string, args []string) (string, []string, error) {
	id := defaultThreadProvider
	if thread != "" {
		var err error
		id, err = originalThreadProvider(home, dir, thread)
		if err != nil {
			return "", nil, err
		}
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") || strings.EqualFold(id, "openai") {
		return "", nil, fmt.Errorf("codex: incompatible provider for this thread; select the original provider or start a new chat")
	}
	var cfg struct {
		Providers map[string]map[string]any `toml:"model_providers"`
	}
	_, err = toml.DecodeFile(filepath.Join(resolveCodexHomeDir(home), "config.toml"), &cfg)
	if err != nil && !os.IsNotExist(err) {
		return "", nil, fmt.Errorf("codex: cannot verify provider configuration")
	}
	for key := range cfg.Providers[id] {
		switch key {
		case "name", "base_url", "env_key", "wire_api", "request_max_retries", "stream_max_retries", "stream_idle_timeout_ms", "supports_websockets", "requires_openai_auth":
		default:
			return "", nil, fmt.Errorf("codex: cannot reuse a provider with additional settings across endpoints")
		}
	}
	if cfg.Providers[id]["requires_openai_auth"] == true {
		return "", nil, fmt.Errorf("codex: account-based providers cannot be rerouted")
	}
	out := append([]string(nil), args...)
	for _, kv := range []string{fmt.Sprintf("name=%q", id), fmt.Sprintf("base_url=%q", endpoint), `env_key="CC_CODEX_ROUTE_KEY"`, `wire_api="responses"`, "supports_websockets=false"} {
		out = append(out, "-c", "model_providers."+id+"."+kv)
	}
	return id, out, nil
}
