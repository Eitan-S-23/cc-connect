package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func projectCreationAgySettings(project ProjectConfig, runtimeRoot string) (string, []byte, error) {
	if project.Agent.Type != "antigravity" || !projectCreationAgyHasAPIKey(project.Agent) {
		return "", nil, nil
	}
	dir := filepath.Join(runtimeRoot, "home", ".gemini", "antigravity-cli")
	resolved, err := resolveCreationDirectory(dir)
	if err != nil || resolved != dir {
		return "", nil, projectcreate.ErrDirectory
	}
	target := filepath.Join(dir, "settings.json")
	settings := map[string]json.RawMessage{}
	info, err := os.Lstat(target)
	if err == nil {
		if !info.Mode().IsRegular() {
			return "", nil, projectcreate.ErrDirectory
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return "", nil, fmt.Errorf("read new Agy project settings: %w", err)
		}
		if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
			return "", nil, errors.New("invalid new Agy project settings JSON")
		}
		if value, exists := settings["modelProvider"]; exists {
			var provider string
			if err := json.Unmarshal(value, &provider); err != nil {
				return "", nil, errors.New("invalid new Agy project authentication setting")
			}
			if strings.TrimSpace(provider) != "" {
				return "", nil, nil
			}
		}
	} else if !os.IsNotExist(err) {
		return "", nil, fmt.Errorf("inspect new Agy project settings: %w", err)
	}
	settings["modelProvider"] = json.RawMessage(`"gemini"`)
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", nil, fmt.Errorf("encode new Agy project settings: %w", err)
	}
	return target, append(data, '\n'), nil
}

func projectCreationAgyHasAPIKey(agent AgentConfig) bool {
	key := ""
	if env, ok := agent.Options["env"].(map[string]any); ok {
		key, _ = env["GEMINI_API_KEY"].(string)
	}
	active, _ := agent.Options["provider"].(string)
	for _, provider := range agent.Providers {
		if provider.Name != active {
			continue
		}
		if provider.APIKey != "" {
			key = provider.APIKey
		}
		if value, exists := provider.Env["GEMINI_API_KEY"]; exists {
			key = value
		}
		break
	}
	return strings.TrimSpace(resolveEnvPlaceholders(key)) != ""
}
