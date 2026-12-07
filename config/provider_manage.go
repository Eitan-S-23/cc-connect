package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strings"
	"unicode"
)

var (
	// ErrProviderManageRevisionMismatch indicates the project's provider configuration
	// (including credentials, active selection, fallback order, or referenced global
	// definitions) changed after the management snapshot/preview was taken.
	ErrProviderManageRevisionMismatch = errors.New("provider manage revision mismatch")

	// ErrProviderManageUnsupportedOverride indicates the target provider uses an
	// agent/environment override mechanism that cannot safely apply the requested
	// URL/API key edit without risking silent no-op behavior.
	ErrProviderManageUnsupportedOverride = errors.New("provider manage unsupported env override")
)

// ProviderManageItem describes one effective provider of a project without
// exposing API keys, environment variable values, or header secrets.
type ProviderManageItem struct {
	Name          string
	BaseURL       string
	Model         string
	HasAPIKey     bool
	Active        bool
	Shared        bool     // Resolved from global [[providers]] via provider_refs (not yet overridden locally)
	LocalOverride bool     // Inline project provider shadowing a global [[providers]] definition of the same name
	OtherProjects []string // Other projects referencing the same global provider name
}

// ProviderManageSnapshot is a secret-free snapshot of a project's effective providers.
// Revision is an opaque server-side digest used for CAS validation and must never be
// placed in user-facing cards or logs.
type ProviderManageSnapshot struct {
	ProjectName    string
	AgentType      string
	ActiveProvider string
	Revision       string
	Items          []ProviderManageItem
}

// ProviderEditRequest updates an existing project provider's BaseURL and optionally APIKey.
// Leaving APIKey empty preserves the existing key (including ${ENV} placeholders,
// Codex env_key, and env-based auth overrides).
type ProviderEditRequest struct {
	Name             string
	BaseURL          string
	APIKey           string
	ExpectedRevision string
}

// ProviderManageResult reports the atomically persisted state and the resolved
// effective providers ready for runtime publication.
type ProviderManageResult struct {
	Providers            []ProviderConfig
	ActiveProvider       string
	EditedName           string
	CreatedLocalOverride bool
	Deleted              []string
	DeletedLocal         []string
	UnlinkedShared       []string
	ActiveChanged        bool
}

// InspectProjectProviders returns a secret-free view of the target project's
// effective providers, including active selection, shared/global impact metadata,
// and a stable server-side CAS revision computed under configMu.
func InspectProjectProviders(projectName string) (*ProviderManageSnapshot, error) {
	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	project := findProjectConfig(cfg, projectName)
	if project == nil {
		return nil, fmt.Errorf("target project not found")
	}
	effective, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, err
	}
	revision, err := projectProviderManageRevision(cfg, project, effective)
	if err != nil {
		return nil, err
	}

	inlineByName := make(map[string]ProviderConfig, len(project.Agent.Providers))
	for _, p := range project.Agent.Providers {
		inlineByName[p.Name] = p
	}
	refSet := make(map[string]bool, len(project.Agent.ProviderRefs))
	for _, ref := range project.Agent.ProviderRefs {
		refSet[ref] = true
	}
	globalByName := make(map[string]ProviderConfig, len(cfg.Providers))
	for _, gp := range cfg.Providers {
		globalByName[gp.Name] = gp
	}

	otherProjectsByRef := make(map[string][]string)
	for _, other := range cfg.Projects {
		if other.Name == projectName {
			continue
		}
		seen := make(map[string]bool, len(other.Agent.ProviderRefs))
		for _, ref := range other.Agent.ProviderRefs {
			if seen[ref] {
				continue
			}
			seen[ref] = true
			otherProjectsByRef[ref] = append(otherProjectsByRef[ref], other.Name)
		}
	}
	for ref := range otherProjectsByRef {
		sort.Strings(otherProjectsByRef[ref])
	}

	active, _ := project.Agent.Options["provider"].(string)
	agentType := strings.ToLower(strings.TrimSpace(project.Agent.Type))
	items := make([]ProviderManageItem, 0, len(effective))
	for _, p := range effective {
		rawInline, isInline := inlineByName[p.Name]
		rawGlobal, isGlobal := globalByName[p.Name]
		isRef := refSet[p.Name]

		shared := !isInline && isRef && isGlobal
		localOverride := isInline && (isRef || isGlobal)

		effectiveURL := effectiveManagedProviderURL(p, agentType)
		hasKey := effectiveManagedProviderHasKey(p, agentType)
		if !hasKey && isInline {
			hasKey = rawProviderHasKey(rawInline, agentType)
		} else if !hasKey && isGlobal {
			hasKey = rawProviderHasKey(rawGlobal, agentType)
		}

		var others []string
		if shared || localOverride {
			others = slices.Clone(otherProjectsByRef[p.Name])
		}

		items = append(items, ProviderManageItem{
			Name:          p.Name,
			BaseURL:       effectiveURL,
			Model:         p.Model,
			HasAPIKey:     hasKey,
			Active:        active != "" && p.Name == active,
			Shared:        shared,
			LocalOverride: localOverride,
			OtherProjects: others,
		})
	}

	return &ProviderManageSnapshot{
		ProjectName:    projectName,
		AgentType:      project.Agent.Type,
		ActiveProvider: active,
		Revision:       revision,
		Items:          items,
	}, nil
}

// EditProjectProvider atomically updates an existing provider's URL and optional API key
// for a single project. When req.ExpectedRevision is non-empty, it is verified under
// configMu before any mutation or save. Editing a shared global provider creates a
// project-local inline override and unlinks the project's provider_ref without modifying
// global [[providers]] or other projects. Leaving req.APIKey empty preserves all existing
// authentication settings.
func EditProjectProvider(projectName string, req ProviderEditRequest) (*ProviderManageResult, error) {
	name := strings.TrimSpace(req.Name)
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)
	expectedRev := strings.TrimSpace(req.ExpectedRevision)

	if name == "" {
		return nil, fmt.Errorf("provider name is required")
	}
	if err := validateManagedProviderURL(baseURL); err != nil {
		return nil, err
	}
	if apiKey != "" {
		if err := validateManagedProviderKey(apiKey); err != nil {
			return nil, err
		}
	}

	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	project := findProjectConfig(cfg, projectName)
	if project == nil {
		return nil, fmt.Errorf("target project not found")
	}

	if expectedRev != "" {
		existingEffective, err := effectiveProjectProviders(cfg, projectName)
		if err != nil {
			return nil, err
		}
		currentRev, err := projectProviderManageRevision(cfg, project, existingEffective)
		if err != nil {
			return nil, err
		}
		if expectedRev != currentRev {
			return nil, ErrProviderManageRevisionMismatch
		}
	}

	result, err := editManagedProvider(cfg, project, name, baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	if err := saveConfig(cfg); err != nil {
		return nil, err
	}
	return result, nil
}

// The caller owns configMu and performs the single durable save.
func editManagedProvider(cfg *Config, project *ProjectConfig, name, baseURL, apiKey string) (*ProviderManageResult, error) {
	inlineIdx := -1
	for i := range project.Agent.Providers {
		if project.Agent.Providers[i].Name == name {
			inlineIdx = i
			break
		}
	}

	createdLocalOverride := false
	if inlineIdx >= 0 {
		updated := cloneProviderConfig(project.Agent.Providers[inlineIdx])
		if err := applyManagedProviderEdit(&updated, project.Agent.Type, baseURL, apiKey); err != nil {
			return nil, err
		}
		project.Agent.Providers[inlineIdx] = updated
	} else {
		if !containsString(project.Agent.ProviderRefs, name) {
			return nil, fmt.Errorf("provider %q not found in project", name)
		}
		globalIdx := -1
		for i := range cfg.Providers {
			if cfg.Providers[i].Name == name {
				globalIdx = i
				break
			}
		}
		if globalIdx < 0 {
			return nil, fmt.Errorf("provider %q not found in project", name)
		}
		gp := cfg.Providers[globalIdx]
		if len(gp.AgentTypes) > 0 && !containsString(gp.AgentTypes, project.Agent.Type) {
			return nil, fmt.Errorf("provider %q not found in project", name)
		}

		// Deep-copy the global definition into a project-local inline entry so
		// global [[providers]] and all other projects remain untouched.
		local := cloneProviderConfig(gp).ResolveForAgent(project.Agent.Type)
		local.AgentTypes = nil
		local.Endpoints = nil
		local.AgentModels = nil
		local.AgentModelLists = nil
		if err := applyManagedProviderEdit(&local, project.Agent.Type, baseURL, apiKey); err != nil {
			return nil, err
		}

		project.Agent.Providers = append(project.Agent.Providers, local)
		project.Agent.ProviderRefs = filterStrings(project.Agent.ProviderRefs, map[string]bool{name: true})
		createdLocalOverride = true
	}

	resolved, err := effectiveProjectProviders(cfg, project.Name)
	if err != nil {
		return nil, err
	}

	active, _ := project.Agent.Options["provider"].(string)
	return &ProviderManageResult{
		Providers:            resolved,
		ActiveProvider:       active,
		EditedName:           name,
		CreatedLocalOverride: createdLocalOverride,
	}, nil
}

// DeleteProjectProviders atomically validates and removes one or more providers from
// the target project in a single config save. If an optional expectedRevision is passed
// and non-empty, it is verified under configMu before any mutation or save. Shared global
// providers are only unlinked from this project's provider_refs; global [[providers]]
// and other projects remain intact.
func DeleteProjectProviders(projectName string, names []string, expectedRevision ...string) (*ProviderManageResult, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("at least one provider name is required")
	}
	if len(expectedRevision) > 1 {
		return nil, fmt.Errorf("at most one expected revision may be provided")
	}
	expectedRev := ""
	if len(expectedRevision) == 1 {
		expectedRev = strings.TrimSpace(expectedRevision[0])
	}

	unique := make([]string, 0, len(names))
	targetSet := make(map[string]bool, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
			return nil, fmt.Errorf("provider name is missing or invalid")
		}
		if targetSet[name] {
			continue
		}
		targetSet[name] = true
		unique = append(unique, name)
	}
	if len(unique) == 0 {
		return nil, fmt.Errorf("at least one provider name is required")
	}

	configMu.Lock()
	defer configMu.Unlock()

	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	project := findProjectConfig(cfg, projectName)
	if project == nil {
		return nil, fmt.Errorf("target project not found")
	}

	existing, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, err
	}
	if expectedRev != "" {
		currentRev, err := projectProviderManageRevision(cfg, project, existing)
		if err != nil {
			return nil, err
		}
		if expectedRev != currentRev {
			return nil, ErrProviderManageRevisionMismatch
		}
	}

	effectiveSet := make(map[string]bool, len(existing))
	for _, p := range existing {
		effectiveSet[p.Name] = true
	}
	for _, name := range unique {
		if !effectiveSet[name] {
			return nil, fmt.Errorf("provider %q not found in project", name)
		}
	}

	inlineSet := make(map[string]bool, len(project.Agent.Providers))
	for _, p := range project.Agent.Providers {
		inlineSet[p.Name] = true
	}
	refSet := make(map[string]bool, len(project.Agent.ProviderRefs))
	for _, ref := range project.Agent.ProviderRefs {
		refSet[ref] = true
	}

	var deletedLocal []string
	var unlinkedShared []string
	for _, name := range unique {
		if inlineSet[name] {
			deletedLocal = append(deletedLocal, name)
		} else if refSet[name] {
			unlinkedShared = append(unlinkedShared, name)
		}
	}

	keptProviders := make([]ProviderConfig, 0, len(project.Agent.Providers))
	for _, p := range project.Agent.Providers {
		if !targetSet[p.Name] {
			keptProviders = append(keptProviders, p)
		}
	}
	project.Agent.Providers = keptProviders
	project.Agent.ProviderRefs = filterStrings(project.Agent.ProviderRefs, targetSet)

	remaining, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, err
	}
	remainingSet := make(map[string]bool, len(remaining))
	for _, p := range remaining {
		remainingSet[p.Name] = true
	}

	oldActive, _ := project.Agent.Options["provider"].(string)
	newActive := oldActive
	activeChanged := false
	if oldActive != "" && !remainingSet[oldActive] {
		activeChanged = true
		if len(remaining) > 0 {
			newActive = remaining[0].Name
			if project.Agent.Options == nil {
				project.Agent.Options = make(map[string]any)
			}
			project.Agent.Options["provider"] = newActive
		} else {
			newActive = ""
			if project.Agent.Options != nil {
				delete(project.Agent.Options, "provider")
			}
		}
	}

	if err := saveConfig(cfg); err != nil {
		return nil, err
	}

	return &ProviderManageResult{
		Providers:      remaining,
		ActiveProvider: newActive,
		Deleted:        unique,
		DeletedLocal:   deletedLocal,
		UnlinkedShared: unlinkedShared,
		ActiveChanged:  activeChanged,
	}, nil
}

// projectProviderManageRevision computes a stable SHA-256 digest of the target
// project's provider configuration, active provider option, referenced global
// definitions, and resolved effective providers (including credential values so
// key-only edits or same-name replacements invalidate stale previews). The raw
// payload is hashed immediately and never returned or logged.
func projectProviderManageRevision(cfg *Config, project *ProjectConfig, effective []ProviderConfig) (string, error) {
	relevantNames := make(map[string]bool, len(project.Agent.ProviderRefs)+len(project.Agent.Providers))
	for _, ref := range project.Agent.ProviderRefs {
		relevantNames[ref] = true
	}
	for _, p := range project.Agent.Providers {
		relevantNames[p.Name] = true
	}
	var referencedGlobals []ProviderConfig
	for _, gp := range cfg.Providers {
		if relevantNames[gp.Name] {
			referencedGlobals = append(referencedGlobals, gp)
		}
	}

	active, _ := project.Agent.Options["provider"].(string)
	payload := struct {
		ProjectName        string           `json:"project_name"`
		AgentType          string           `json:"agent_type"`
		ActiveProvider     string           `json:"active_provider"`
		ProviderRefs       []string         `json:"provider_refs"`
		RawProviders       []ProviderConfig `json:"raw_providers"`
		ReferencedGlobals  []ProviderConfig `json:"referenced_globals"`
		EffectiveProviders []ProviderConfig `json:"effective_providers"`
	}{
		ProjectName:        project.Name,
		AgentType:          project.Agent.Type,
		ActiveProvider:     active,
		ProviderRefs:       project.Agent.ProviderRefs,
		RawProviders:       project.Agent.Providers,
		ReferencedGlobals:  referencedGlobals,
		EffectiveProviders: effective,
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("compute provider revision: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// applyManagedProviderEdit updates BaseURL and optional APIKey while reconciling
// per-agent Provider.Env and Codex overrides so saved changes actually take effect
// in the target adapter. Unsupported override configurations are explicitly rejected.
func applyManagedProviderEdit(p *ProviderConfig, rawAgentType, baseURL, apiKey string) error {
	agentType := strings.ToLower(strings.TrimSpace(rawAgentType))

	// Clear any per-agent endpoint override for this agent so BaseURL is authoritative.
	if len(p.Endpoints) > 0 {
		delete(p.Endpoints, rawAgentType)
		if agentType != rawAgentType {
			delete(p.Endpoints, agentType)
		}
		if len(p.Endpoints) == 0 {
			p.Endpoints = nil
		}
	}

	switch agentType {
	case "claudecode":
		if hasEnabledEnvFlag(p.Env, "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY") ||
			hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL", "ANTHROPIC_FOUNDRY_API_KEY") {
			return ErrProviderManageUnsupportedOverride
		}
		if apiKey != "" && hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_CUSTOM_HEADERS") {
			return ErrProviderManageUnsupportedOverride
		}
		p.BaseURL = baseURL
		deleteEnvKeysFold(&p.Env, "ANTHROPIC_BASE_URL")
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
		}
		return nil

	case "codex":
		if apiKey != "" && p.Codex != nil && hasCodexAuthHeader(p.Codex.HTTPHeaders) {
			return ErrProviderManageUnsupportedOverride
		}
		p.BaseURL = baseURL
		deleteEnvKeysFold(&p.Env, "OPENAI_BASE_URL")
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "OPENAI_API_KEY")
			if p.Codex != nil && p.Codex.EnvKey != "" {
				deleteEnvKeysFold(&p.Env, p.Codex.EnvKey)
				p.Codex.EnvKey = ""
			}
		}
		return nil

	case "gemini", "antigravity":
		if hasEnabledEnvFlag(p.Env, "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA") ||
			hasAnyNonEmptyEnv(p.Env, "GOOGLE_APPLICATION_CREDENTIALS") {
			return ErrProviderManageUnsupportedOverride
		}
		// Gemini requires its URL environment field; Agy accepts both fields with
		// the environment taking precedence. Keep both on the selected endpoint.
		p.BaseURL = baseURL
		setEnvKeyFold(&p.Env, "GOOGLE_GEMINI_BASE_URL", baseURL)
		deleteEnvKeysFold(&p.Env, "GEMINI_API_BASE")
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "GEMINI_API_KEY", "GOOGLE_API_KEY")
		}
		return nil

	case "iflow":
		p.BaseURL = baseURL
		deleteEnvKeysFold(&p.Env, "IFLOW_BASE_URL", "IFLOW_baseUrl")
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "IFLOW_API_KEY", "IFLOW_apiKey")
		}
		return nil

	case "opencode":
		// opencode adapter emits ANTHROPIC_API_KEY from p.APIKey + p.Env and does not emit p.BaseURL.
		if apiKey != "" && hasAnyNonEmptyEnv(p.Env, "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "DEEPSEEK_API_KEY") {
			return ErrProviderManageUnsupportedOverride
		}
		if hasAnyNonEmptyEnv(p.Env, "OPENAI_BASE_URL", "GOOGLE_GEMINI_BASE_URL") {
			return ErrProviderManageUnsupportedOverride
		}
		if hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_BASE_URL") {
			p.BaseURL = baseURL
			setEnvKeyFold(&p.Env, "ANTHROPIC_BASE_URL", baseURL)
		} else if !sameProviderURL(effectiveManagedProviderURL(*p, agentType), baseURL) {
			return ErrProviderManageUnsupportedOverride
		}
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
		}
		return nil

	case "cursor":
		// cursor adapter emits CURSOR_API_KEY from p.APIKey + p.Env and does not emit p.BaseURL.
		if !sameProviderURL(effectiveManagedProviderURL(*p, agentType), baseURL) {
			return ErrProviderManageUnsupportedOverride
		}
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "CURSOR_API_KEY")
		}
		return nil

	case "kimi":
		// kimi adapter emits KIMI_API_KEY from p.APIKey + p.Env and does not emit p.BaseURL.
		if hasAnyNonEmptyEnv(p.Env, "KIMI_BASE_URL") {
			p.BaseURL = baseURL
			setEnvKeyFold(&p.Env, "KIMI_BASE_URL", baseURL)
		} else if !sameProviderURL(effectiveManagedProviderURL(*p, agentType), baseURL) {
			return ErrProviderManageUnsupportedOverride
		}
		if apiKey != "" {
			p.APIKey = apiKey
			deleteEnvKeysFold(&p.Env, "KIMI_API_KEY")
		}
		return nil

	default:
		// For unknown agent types, reject known env URL/key overrides rather than risking
		// a silent no-op save.
		if hasAnyNonEmptyEnv(p.Env,
			"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "GOOGLE_GEMINI_BASE_URL", "IFLOW_BASE_URL", "KIMI_BASE_URL",
			"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		) {
			return ErrProviderManageUnsupportedOverride
		}
		if apiKey != "" && hasAnyNonEmptyEnv(p.Env,
			"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY",
			"GEMINI_API_KEY", "GOOGLE_API_KEY", "IFLOW_API_KEY", "CURSOR_API_KEY", "KIMI_API_KEY",
		) {
			return ErrProviderManageUnsupportedOverride
		}
		p.BaseURL = baseURL
		if apiKey != "" {
			p.APIKey = apiKey
			if p.Codex != nil && p.Codex.EnvKey != "" {
				deleteEnvKeysFold(&p.Env, p.Codex.EnvKey)
				p.Codex.EnvKey = ""
			}
		}
		return nil
	}
}

func effectiveManagedProviderURL(p ProviderConfig, agentType string) string {
	switch agentType {
	case "claudecode":
		if v := lookupEnvFold(p.Env, "ANTHROPIC_BASE_URL"); v != "" {
			return v
		}
	case "codex":
		if v := lookupEnvFold(p.Env, "OPENAI_BASE_URL"); v != "" {
			return v
		}
	case "gemini", "antigravity":
		if v := lookupEnvFold(p.Env, "GOOGLE_GEMINI_BASE_URL"); v != "" {
			return v
		}
	case "iflow":
		if v := lookupEnvFold(p.Env, "IFLOW_BASE_URL", "IFLOW_baseUrl"); v != "" {
			return v
		}
	case "opencode":
		if v := lookupEnvFold(p.Env, "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL"); v != "" {
			return v
		}
	case "kimi":
		if v := lookupEnvFold(p.Env, "KIMI_BASE_URL"); v != "" {
			return v
		}
	}
	return p.BaseURL
}

func effectiveManagedProviderHasKey(p ProviderConfig, agentType string) bool {
	if strings.TrimSpace(p.APIKey) != "" {
		return true
	}
	switch agentType {
	case "claudecode":
		return hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
	case "codex":
		return hasAnyNonEmptyEnv(p.Env, "OPENAI_API_KEY") || (p.Codex != nil && strings.TrimSpace(p.Codex.EnvKey) != "")
	case "gemini", "antigravity":
		return hasAnyNonEmptyEnv(p.Env, "GEMINI_API_KEY", "GOOGLE_API_KEY")
	case "iflow":
		return hasAnyNonEmptyEnv(p.Env, "IFLOW_API_KEY", "IFLOW_apiKey")
	case "opencode":
		return hasAnyNonEmptyEnv(p.Env, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY")
	case "cursor":
		return hasAnyNonEmptyEnv(p.Env, "CURSOR_API_KEY")
	case "kimi":
		return hasAnyNonEmptyEnv(p.Env, "KIMI_API_KEY")
	default:
		return false
	}
}

func rawProviderHasKey(p ProviderConfig, agentType string) bool {
	if effectiveManagedProviderHasKey(p, agentType) {
		return true
	}
	return p.Codex != nil && strings.TrimSpace(p.Codex.EnvKey) != ""
}

func lookupEnvFold(env map[string]string, names ...string) string {
	for _, target := range names {
		for k, v := range env {
			if strings.EqualFold(k, target) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

func hasAnyNonEmptyEnv(env map[string]string, names ...string) bool {
	return lookupEnvFold(env, names...) != ""
}

func hasEnabledEnvFlag(env map[string]string, names ...string) bool {
	for _, target := range names {
		for k, v := range env {
			if strings.EqualFold(k, target) {
				trimmed := strings.TrimSpace(v)
				if trimmed != "" && trimmed != "0" && !strings.EqualFold(trimmed, "false") {
					return true
				}
			}
		}
	}
	return false
}

func deleteEnvKeysFold(env *map[string]string, names ...string) {
	if env == nil || len(*env) == 0 {
		return
	}
	for k := range *env {
		for _, target := range names {
			if strings.EqualFold(k, target) {
				delete(*env, k)
				break
			}
		}
	}
	if len(*env) == 0 {
		*env = nil
	}
}

func setEnvKeyFold(env *map[string]string, canonicalKey, value string) {
	deleteEnvKeysFold(env, canonicalKey)
	if *env == nil {
		*env = make(map[string]string)
	}
	(*env)[canonicalKey] = value
}

func hasCodexAuthHeader(headers map[string]string) bool {
	for k, v := range headers {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "X-API-Key") || strings.EqualFold(k, "API-Key") {
			return true
		}
	}
	return false
}

func sameProviderURL(a, b string) bool {
	return strings.TrimSpace(a) != "" && strings.TrimSpace(a) == strings.TrimSpace(b)
}

func findProjectConfig(cfg *Config, projectName string) *ProjectConfig {
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			return &cfg.Projects[i]
		}
	}
	return nil
}

func cloneProviderConfig(p ProviderConfig) ProviderConfig {
	cp := p
	cp.Models = slices.Clone(p.Models)
	cp.Env = maps.Clone(p.Env)
	cp.AgentTypes = slices.Clone(p.AgentTypes)
	cp.Endpoints = maps.Clone(p.Endpoints)
	cp.AgentModels = maps.Clone(p.AgentModels)
	if len(p.AgentModelLists) > 0 {
		cp.AgentModelLists = make(map[string][]ProviderModelConfig, len(p.AgentModelLists))
		for k, v := range p.AgentModelLists {
			cp.AgentModelLists[k] = slices.Clone(v)
		}
	}
	if p.Codex != nil {
		codexCopy := *p.Codex
		codexCopy.HTTPHeaders = maps.Clone(p.Codex.HTTPHeaders)
		cp.Codex = &codexCopy
	}
	return cp
}

func filterStrings(items []string, exclude map[string]bool) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, item := range items {
		if !exclude[item] {
			out = append(out, item)
		}
	}
	return out
}

func validateManagedProviderURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || raw == "" || len(raw) > 1000 || parsed == nil ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("invalid provider base_url")
	}
	return nil
}

func validateManagedProviderKey(raw string) error {
	if len(raw) > 1000 || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		// Never include the key value in error messages.
		return fmt.Errorf("invalid provider api_key")
	}
	return nil
}
