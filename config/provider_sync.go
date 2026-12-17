package config

import (
	"errors"
	"strings"

	"github.com/chenhg5/cc-connect/internal/providersync"
)

// PrepareProviderSync derives a one-use credential proof from the original
// provider under the same revision lock used by ordinary edits. No old key is
// returned to the caller or sent to a peer.
func PrepareProviderSync(projectName string, req ProviderEditRequest, salt string) (providersync.Query, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return providersync.Query{}, err
	}
	project := findProjectConfig(cfg, projectName)
	if project == nil {
		return providersync.Query{}, errors.New("provider sync project missing")
	}
	providers, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return providersync.Query{}, err
	}
	revision, err := projectProviderManageRevision(cfg, project, providers)
	if err != nil || req.ExpectedRevision == "" || req.ExpectedRevision != revision {
		return providersync.Query{}, ErrProviderManageRevisionMismatch
	}
	for _, p := range providers {
		if p.Name != req.Name {
			continue
		}
		key, ok := managedSyncKey(p, project.Agent.Type)
		if !ok {
			return providersync.Query{}, ErrProviderManageUnsupportedOverride
		}
		q := providersync.Query{Salt: salt, URL: effectiveManagedProviderURL(p, project.Agent.Type), NewURL: req.BaseURL, ChangeKey: req.APIKey != ""}
		q.Digest = providersync.Digest(q.Salt, q.URL, key)
		return q, validateSyncQuery(q)
	}
	return providersync.Query{}, ErrProviderManageRevisionMismatch
}

// InspectProviderSync returns only providers whose old effective URL and key
// both match. Different names, models and global references do not affect matching.
func InspectProviderSync(projectName string, q providersync.Query) (*providersync.Match, error) {
	if err := validateSyncQuery(q); err != nil {
		return nil, err
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	return inspectProviderSync(cfg, projectName, q)
}

func inspectProviderSync(cfg *Config, projectName string, q providersync.Query) (*providersync.Match, error) {
	project := findProjectConfig(cfg, projectName)
	if q.Mode == providersync.Edit && project != nil && !strings.EqualFold(strings.TrimSpace(project.Agent.Type), q.AgentType) {
		return &providersync.Match{Project: projectName}, nil
	}
	if project == nil {
		return nil, errors.New("provider sync project missing")
	}
	providers, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, err
	}
	revision, err := projectProviderManageRevision(cfg, project, providers)
	if err != nil {
		return nil, err
	}
	match := &providersync.Match{Project: projectName, Revision: revision}
	for _, p := range providers {
		key, ok := managedSyncKey(p, project.Agent.Type)
		if !ok || !q.Matches(effectiveManagedProviderURL(p, project.Agent.Type), key) {
			continue
		}
		match.Names = append(match.Names, p.Name)
		newKey := ""
		if q.ChangeKey {
			newKey = "preview-key"
		}
		copy := cloneProviderConfig(p)
		if applyManagedProviderEdit(&copy, project.Agent.Type, q.NewURL, newKey) != nil {
			match.Problem = "unsupported"
		}
	}
	return match, nil
}

// ApplyProviderSync validates the complete preview and original credentials
// inside configMu, then saves every matched provider in this project once.
func ApplyProviderSync(projectName string, q providersync.Query, expected providersync.Match, newKey string) (*ProviderManageResult, error) {
	if err := validateSyncQuery(q); err != nil {
		return nil, err
	}
	if q.ChangeKey != (newKey != "") || newKey != "" && validateManagedProviderKey(newKey) != nil {
		return nil, errors.New("invalid provider sync key")
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	actual, err := inspectProviderSync(cfg, projectName, q)
	if err != nil {
		return nil, err
	}
	if expected.Project != projectName || expected.Revision == "" || actual.Revision != expected.Revision || len(expected.Names) == 0 || strings.Join(expected.Names, "\x00") != strings.Join(actual.Names, "\x00") {
		return nil, ErrProviderManageRevisionMismatch
	}
	if actual.Problem != "" {
		return nil, ErrProviderManageUnsupportedOverride
	}
	project := findProjectConfig(cfg, projectName)
	var result *ProviderManageResult
	for _, name := range actual.Names {
		result, err = editManagedProvider(cfg, project, name, q.NewURL, newKey)
		if err != nil {
			return nil, err
		}
	}
	if err := saveConfig(cfg); err != nil {
		return nil, err
	}
	return result, nil
}

func validateSyncQuery(q providersync.Query) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if err := validateManagedProviderURL(q.URL); err != nil {
		return err
	}
	return validateManagedProviderURL(q.NewURL)
}

// Ambiguous multi-key or header/cloud authentication is not treated as a
// comparable URL/key pair. Unresolved or absent credentials never match.
func managedSyncKey(p ProviderConfig, agentType string) (string, bool) {
	if p.Codex != nil && hasCodexAuthHeader(p.Codex.HTTPHeaders) || hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_CUSTOM_HEADERS", "GOOGLE_APPLICATION_CREDENTIALS") || hasEnabledEnvFlag(p.Env, "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA") {
		return "", false
	}
	var names []string
	switch strings.ToLower(agentType) {
	case "claudecode", "opencode":
		names = []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY"}
	case "codex":
		names = []string{"OPENAI_API_KEY"}
		if p.Codex != nil && p.Codex.EnvKey != "" {
			names = append(names, p.Codex.EnvKey)
		}
	case "gemini", "antigravity":
		names = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}
	case "iflow":
		names = []string{"IFLOW_API_KEY", "IFLOW_apiKey"}
	case "cursor":
		names = []string{"CURSOR_API_KEY"}
	case "kimi":
		names = []string{"KIMI_API_KEY"}
	}
	key := ""
	for _, name := range names {
		if value := lookupEnvFold(p.Env, name); value != "" {
			if key != "" && key != value {
				return "", false
			}
			key = value
		}
	}
	if key == "" {
		key = p.APIKey
	}
	return key, key != "" && !strings.Contains(key, "${")
}
