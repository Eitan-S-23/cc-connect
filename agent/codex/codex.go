package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/chenhg5/cc-connect/agent/internal/skillroots"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

func init() {
	core.RegisterAgent("codex", New)
}

// Agent drives OpenAI Codex CLI through exec or app-server.
//
// `codex exec` has no approval IPC, so approvals are not interactive on the
// exec backend. To get interactive approvals, switch to backend="app_server".
//
// Modes on the exec backend (maps to codex exec flags):
//   - "suggest":   --sandbox read-only       + approval_policy=never (no prompts)
//   - "auto-edit": --sandbox workspace-write + approval_policy=never (alias of full-auto)
//   - "full-auto": --sandbox workspace-write + approval_policy=never
//   - "yolo":      --dangerously-bypass-approvals-and-sandbox
type Agent struct {
	protectionRequired func() bool
	relayRoot          *os.Root
	relayDirectory     string
	workDir            string
	model              string
	reasoningEffort    string
	speedMode          string
	mode               string // "suggest" | "auto-edit" | "full-auto" | "yolo"
	backend            string // "exec" | "app_server"
	appServerURL       string
	permissionProfile  string
	codexHome          string
	systemPrompt       string
	appendPrompt       string
	cmd                string   // explicit CLI command; empty enables discovery
	cliExtraArgs       []string // extra args parsed from cmd after the binary
	providers          []core.ProviderConfig
	activeIdx          int      // -1 = no provider set
	configEnv          []string // env vars from [projects.agent.options.env] — persists across SetSessionEnv calls
	sessionEnv         []string
	mu                 sync.RWMutex
	encryptedCleanupMu sync.Mutex

	// requestUserInputTimeout is the app_server AskUserQuestion wait
	// (request_user_input_timeout_mins); always > 0 after New.
	requestUserInputTimeout time.Duration
}

// New validates the Codex adapter options and resolves its CLI.
func New(opts map[string]any) (core.Agent, error) {
	workDir, _ := opts["work_dir"].(string)
	if workDir == "" {
		workDir = "."
	}
	model, _ := opts["model"].(string)
	reasoningEffort, _ := opts["reasoning_effort"].(string)
	speed, speedString := opts["speed"].(string)
	if raw := opts["speed"]; raw != nil && !speedString {
		return nil, fmt.Errorf("codex: speed must be a string")
	}
	speedMode, validSpeed := normalizeSpeedMode(speed)
	if !validSpeed {
		return nil, fmt.Errorf("codex: speed must be standard, fast or ultrafast")
	}
	mode, _ := opts["mode"].(string)
	backend, _ := opts["backend"].(string)
	appServerURL, _ := opts["app_server_url"].(string)
	codexHome, _ := opts["codex_home"].(string)
	systemPrompt, _ := opts["system_prompt"].(string)
	appendPrompt, _ := opts["append_system_prompt"].(string)
	mode = normalizeMode(mode)
	backend = normalizeBackend(backend)
	appServerURL = normalizeAppServerURL(appServerURL)

	var permissionProfile string
	if raw, exists := opts["permission_profile"]; exists {
		var ok bool
		permissionProfile, ok = raw.(string)
		if !ok || strings.TrimSpace(permissionProfile) == "" {
			return nil, fmt.Errorf("codex: permission_profile must be a non-empty string")
		}
		permissionProfile = strings.TrimSpace(permissionProfile)
		if backend != "app_server" {
			return nil, fmt.Errorf("codex: permission_profile requires backend=app_server")
		}
	}

	requestUserInputTimeout := parseRequestUserInputTimeoutMins(opts["request_user_input_timeout_mins"])

	cmd, cliExtraArgs := core.ParseCmdOpts(opts, "")

	if cmd == "" {
		cmd = strings.TrimSpace(os.Getenv("CODEX_CLI_PATH"))
	}
	if _, err := resolveCodexExecutable(cmd); err != nil {
		return nil, fmt.Errorf("codex: CLI lookup failed (set cmd or install with npm install -g @openai/codex): %w", err)
	}

	// Parse project-level env from opts["env"] (set via [projects.agent.options.env] in config.toml).
	// Stored separately from runtime sessionEnv so SetSessionEnv calls cannot overwrite it.
	// MergeEnv semantics ensure these override any same-named keys inherited from os.Environ()
	// when the codex subprocess is spawned (e.g. user-scoped HTTPS_PROXY leaking into the agent).
	var configEnv []string
	if envMap, ok := opts["env"].(map[string]string); ok {
		for k, v := range envMap {
			configEnv = append(configEnv, k+"="+v)
		}
	} else if envMap, ok := opts["env"].(map[string]any); ok {
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				configEnv = append(configEnv, k+"="+s)
			}
		}
	}

	return &Agent{
		workDir:                 workDir,
		model:                   model,
		reasoningEffort:         normalizeReasoningEffort(reasoningEffort),
		speedMode:               speedMode,
		mode:                    mode,
		backend:                 backend,
		appServerURL:            appServerURL,
		permissionProfile:       permissionProfile,
		codexHome:               strings.TrimSpace(codexHome),
		systemPrompt:            strings.TrimSpace(systemPrompt),
		appendPrompt:            strings.TrimSpace(appendPrompt),
		requestUserInputTimeout: requestUserInputTimeout,
		cmd:                     cmd,
		cliExtraArgs:            cliExtraArgs,
		configEnv:               configEnv,
		activeIdx:               -1,
	}, nil
}

// parseRequestUserInputTimeoutMins converts request_user_input_timeout_mins
// into a duration. Unset, non-positive, or unparseable values fall back to
// defaultRequestUserInputTimeout so existing configs keep the 5-minute wait.
func parseRequestUserInputTimeoutMins(raw any) time.Duration {
	if raw == nil {
		return defaultRequestUserInputTimeout
	}
	var mins int64
	ok := true
	switch v := raw.(type) {
	case int:
		mins = int64(v)
	case int64:
		mins = v
	case float64:
		mins = int64(v)
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		mins, ok = n, err == nil
	default:
		ok = false
	}
	if !ok || mins <= 0 || mins > int64(math.MaxInt64/time.Minute) {
		slog.Warn("codex: invalid request_user_input_timeout_mins, using default",
			"value", raw, "default_mins", int64(defaultRequestUserInputTimeout/time.Minute))
		return defaultRequestUserInputTimeout
	}
	return time.Duration(mins) * time.Minute
}

func normalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "app-server", "app_server", "appserver", "ws":
		return "app_server"
	default:
		return "exec"
	}
}

// normalizeAppServerURL 归一化 app-server 传输地址：空值与 "stdio" 均归一为
// stdio://（cc-connect 仅实现 stdio 通道；若传 ws:// 等地址，codex 会切换为
// WebSocket 传输并停止读取 stdin，导致 initialize 握手 120 秒超时）。
func normalizeAppServerURL(raw string) string {
	url := strings.TrimSpace(raw)
	if url == "" || strings.EqualFold(url, "stdio") {
		return "stdio://"
	}
	return url
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "relay-readonly", "relay-workspace":
		return strings.ToLower(strings.TrimSpace(raw))
	case "auto-edit", "autoedit", "auto_edit", "edit":
		return "auto-edit"
	case "full-auto", "fullauto", "full_auto", "auto":
		return "full-auto"
	case "yolo", "bypass", "dangerously-bypass":
		return "yolo"
	default:
		return "suggest"
	}
}

func normalizeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "unknown":
		return ""
	case "none", "off", "disabled", "disable":
		return "none"
	case "minimal", "min":
		return "minimal"
	case "low":
		return "low"
	case "medium", "med":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "x-high", "extra-high", "extra_high", "very-high":
		return "xhigh"
	case "max", "maximum":
		return "max"
	case "ultra":
		return "ultra"
	default:
		v := strings.ToLower(strings.TrimSpace(raw))
		if validReasoningEffortRe.MatchString(v) {
			return v
		}
		return ""
	}
}

func (a *Agent) Name() string { return "codex" }

func (a *Agent) SetWorkDir(dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.workDir = dir
	slog.Info("codex: work_dir changed", "work_dir", dir)
}

func (a *Agent) GetWorkDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.workDir
}

func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
	slog.Info("codex: model changed", "model", model)
}

// Both GetModel and session startup prefer an explicit provider model over a.model.
func (a *Agent) RestoreModelFallback(model string) { a.SetModel(model) }

func (a *Agent) GetModel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return core.GetProviderModel(a.providers, a.activeIdx, a.model)
}

func (a *Agent) SetReasoningEffort(effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reasoningEffort = normalizeReasoningEffort(effort)
	slog.Info("codex: reasoning effort changed", "reasoning_effort", a.reasoningEffort)
}

func (a *Agent) GetReasoningEffort() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reasoningEffort
}

func (a *Agent) ReasoningEffortAppliesPerTurn() bool { return true }

func (a *Agent) AvailableReasoningEfforts() []string {
	return a.dynamicReasoningEfforts()
}

func (a *Agent) configuredModels() []core.ModelOption {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return core.GetProviderModels(a.providers, a.activeIdx)
}

func (a *Agent) AvailableModels(ctx context.Context) []core.ModelOption {
	if a.protectionEnabled() {
		if models := a.configuredModels(); len(models) > 0 {
			return models
		}
		return defaultCodexModels()
	}
	if models := readCodexModelCatalog(); len(models) > 0 {
		return models
	}
	if models := a.configuredModels(); len(models) > 0 {
		return models
	}
	if models := a.fetchModelsFromAPI(ctx); len(models) > 0 {
		return models
	}
	if models := readCodexCachedModels(); len(models) > 0 {
		return models
	}
	return defaultCodexModels()
}

func defaultCodexModels() []core.ModelOption {
	return []core.ModelOption{
		{Name: "gpt-6.1-sol", Desc: "GPT-6.1 Sol (latest Sol model)"},
		{Name: "gpt-6-astra", Desc: "GPT-6 Astra"},
		{Name: "gpt-6-sol", Desc: "GPT-6 Sol"},
		{Name: "gpt-6-luna", Desc: "GPT-6 Luna"},
		{Name: "gpt-5.6-sol", Desc: "GPT-5.6 Sol (previous generation)"},
		{Name: "gpt-5.6-terra", Desc: "GPT-5.6 Terra (balanced everyday Codex work)"},
		{Name: "gpt-5.6-luna", Desc: "GPT-5.6 Luna (fast, efficient GPT-5.6 model)"},
		{Name: "gpt-5.6", Desc: "GPT-5.6 (previous model family)"},
		{Name: "gpt-5.5", Desc: "GPT-5.5 (previous frontier Codex model)"},
		{Name: "gpt-5.4", Desc: "GPT-5.4 (frontier Codex model)"},
		{Name: "gpt-5.4-mini", Desc: "GPT-5.4 Mini (fast Codex model)"},
		{Name: "gpt-5.3-codex-spark", Desc: "GPT-5.3 Codex Spark (fast text-only iteration)"},
		{Name: "o4-mini", Desc: "O4 Mini (fast reasoning)"},
		{Name: "o3", Desc: "O3 (most capable reasoning)"},
		{Name: "gpt-4.1", Desc: "GPT-4.1 (balanced)"},
		{Name: "gpt-4.1-mini", Desc: "GPT-4.1 Mini (fast)"},
		{Name: "gpt-4.1-nano", Desc: "GPT-4.1 Nano (fastest)"},
		{Name: "codex-mini-latest", Desc: "Codex Mini (code-optimized)"},
	}
}

// nonChatSubstrings identifies non chat/completion modalities returned by
// GET /v1/models that must not appear in the codex /model chooser.
var nonChatSubstrings = []string{
	"embedding", "whisper", "tts", "moderation", "dall-e",
	"realtime", "transcribe", "search-preview", "image",
	"audio-preview",
}

// isCodexChatModel reports whether an OpenAI-compatible model ID names a
// chat/completion model that Codex CLI can drive. Used to filter the
// /v1/models response into the /model command suggestion list.
//
// Rules (case-insensitive):
//   - Reject any ID containing a non-chat modality substring (embedding,
//     whisper, tts, dall-e, audio-preview, realtime, transcribe, moderation,
//     image, search-preview).
//   - Accept known chat family prefixes: gpt-*, chatgpt-*, codex-*, o1-*,
//     o3-*, o4-*, o5-*.
//   - Accept bare reasoning family IDs: o1 / o3 / o4 / o5.
//
// Uses pattern matching rather than a static allowlist so new frontier models
// (gpt-5.x, gpt-6, o5-*, codex-*, etc.) are picked up automatically.
func isCodexChatModel(id string) bool {
	if id == "" {
		return false
	}
	lower := strings.ToLower(id)
	for _, s := range nonChatSubstrings {
		if strings.Contains(lower, s) {
			return false
		}
	}
	switch {
	case strings.HasPrefix(lower, "gpt-"),
		strings.HasPrefix(lower, "chatgpt-"),
		strings.HasPrefix(lower, "codex-"),
		strings.HasPrefix(lower, "o1-"),
		strings.HasPrefix(lower, "o3-"),
		strings.HasPrefix(lower, "o4-"),
		strings.HasPrefix(lower, "o5-"):
		return true
	}
	switch lower {
	case "o1", "o3", "o4", "o5":
		return true
	}
	return false
}

func (a *Agent) modelAPISettings() (string, map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.protectionRequired != nil && a.protectionRequired() {
		return "", nil
	}
	apiKey, baseURL := "", ""
	headers := make(map[string]string)
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		provider := a.providers[a.activeIdx]
		apiKey, baseURL = provider.APIKey, provider.BaseURL
		if apiKey == "" {
			apiKey = provider.Env["OPENAI_API_KEY"]
		}
		if baseURL == "" {
			baseURL = provider.Env["OPENAI_BASE_URL"]
		}
		for k, v := range provider.CodexHTTPHeaders {
			headers[k] = v
		}
	}
	if apiKey == "" {
		apiKey = os.Getenv("OPENAI_API_KEY")
	}
	if baseURL == "" {
		baseURL = os.Getenv("OPENAI_BASE_URL")
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	if apiKey != "" {
		headers["Authorization"] = "Bearer " + apiKey
	}
	return baseURL, headers
}

func (a *Agent) ModelCatalogKey() string {
	baseURL, headers := a.modelAPISettings()
	return core.ModelCatalogKey(baseURL, headers)
}

func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	baseURL, headers := a.modelAPISettings()
	if baseURL == "" {
		return nil, credentialguard.ErrRuntime
	}
	return core.FetchModelCatalog(ctx, baseURL, headers)
}

func (a *Agent) fetchModelsFromAPI(ctx context.Context) []core.ModelOption {
	_, headers := a.modelAPISettings()
	if len(headers) == 0 {
		return nil
	}
	models, err := a.RefreshModels(ctx)
	if err != nil {
		slog.Debug("codex: model discovery failed", "error", err)
		return nil
	}
	filtered := models[:0]
	for _, model := range models {
		if isCodexChatModel(model.Name) {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

func readCodexCachedModels() []core.ModelOption {
	codexHome, _ := resolveCodexHome(nil)
	if codexHome == "" {
		return nil
	}
	path := filepath.Join(codexHome, "models_cache.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseCodexModelsJSON(b)
}

// parseCodexModelsJSON parses a Codex models JSON file (model_catalog.json
// or models_cache.json) into a deduplicated, filtered slice of ModelOption.
// It is shared by readCodexCachedModels and readCodexModelCatalog.
func parseCodexModelsJSON(data []byte) []core.ModelOption {
	var payload struct {
		Models []struct {
			Slug           string `json:"slug"`
			DisplayName    string `json:"display_name"`
			Description    string `json:"description"`
			Visibility     string `json:"visibility"`
			SupportedInAPI bool   `json:"supported_in_api"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil
	}

	var models []core.ModelOption
	seen := make(map[string]struct{}, len(payload.Models))
	for _, m := range payload.Models {
		name := strings.TrimSpace(m.Slug)
		if name == "" {
			name = strings.TrimSpace(m.DisplayName)
		}
		if name == "" {
			continue
		}
		if m.Visibility != "" && m.Visibility != "list" {
			continue
		}
		if !m.SupportedInAPI {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		models = append(models, core.ModelOption{
			Name: name,
			Desc: strings.TrimSpace(m.Description),
		})
	}
	return models
}

// readCodexModelCatalog reads $CODEX_HOME/config.toml to find the
// model_catalog_json setting, then reads and parses that JSON file.
// This is the authoritative source of model metadata for Codex CLI,
// maintained by the Codex distribution itself.
func readCodexModelCatalog() []core.ModelOption {
	codexHome, _ := resolveCodexHome(nil)
	if codexHome == "" {
		return nil
	}

	// Parse CODEX_HOME/config.toml to find model_catalog_json path
	cfgPath := filepath.Join(codexHome, "config.toml")
	var cfg struct {
		ModelCatalogJSON string `toml:"model_catalog_json"`
	}
	if _, err := toml.DecodeFile(cfgPath, &cfg); err != nil {
		slog.Debug("codex: failed to read config.toml for model_catalog_json", "error", err)
		return nil
	}
	if cfg.ModelCatalogJSON == "" {
		return nil
	}

	// Expand ~ and resolve relative paths against CODEX_HOME
	catalogPath := cfg.ModelCatalogJSON
	switch {
	case strings.HasPrefix(catalogPath, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			slog.Debug("codex: cannot resolve home dir for model_catalog_json", "error", err)
			return nil
		}
		catalogPath = filepath.Join(home, catalogPath[2:])
	case catalogPath == "~":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		catalogPath = home
	case !filepath.IsAbs(catalogPath):
		catalogPath = filepath.Join(codexHome, catalogPath)
	}

	b, err := os.ReadFile(catalogPath)
	if err != nil {
		slog.Debug("codex: failed to read model_catalog_json", "path", catalogPath, "error", err)
		return nil
	}

	models := parseCodexModelsJSON(b)
	if models == nil {
		slog.Debug("codex: failed to parse model_catalog_json", "path", catalogPath)
	}
	return models
}
func (a *Agent) SetSessionEnv(env []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionEnv = env
}

// StartSession starts or resumes a session using the configured backend and permissions.
func (a *Agent) StartSession(ctx context.Context, sessionID string) (core.AgentSession, error) {
	return a.StartProviderSession(ctx, sessionID, "")
}

func (a *Agent) StartProviderSession(ctx context.Context, sessionID, selected string) (core.AgentSession, error) {
	return a.startProviderSession(ctx, sessionID, selected, false)
}

func (a *Agent) startProviderSession(ctx context.Context, sessionID, selected string, maintenance bool) (core.AgentSession, error) {
	a.mu.RLock()
	if a.protectionRequired != nil && a.protectionRequired() {
		a.mu.RUnlock()
		return nil, credentialguard.ErrRuntime
	}
	index := a.activeIdx
	if selected != "" {
		index = -1
		for i := range a.providers {
			if a.providers[i].Name == selected {
				index = i
				break
			}
		}
		if index < 0 {
			a.mu.RUnlock()
			return nil, fmt.Errorf("codex: selected provider no longer available")
		}
	}
	mode := a.mode
	model := a.model
	reasoningEffort := a.reasoningEffort
	speedMode := a.speedMode
	backend := a.backend
	appServerURL := a.appServerURL
	permissionProfile := a.permissionProfile
	codexHome := a.codexHome
	systemPrompt := a.systemPrompt
	appendPrompt := a.appendPrompt
	requestUserInputTimeout := a.requestUserInputTimeout
	cliBin := a.cmd
	cliExtraArgs := a.cliExtraArgs
	workDir := a.workDir
	// Order matters for MergeEnv override semantics (later wins):
	//   1. configEnv — static env from [projects.agent.options.env]
	//   2. providerEnv — per-provider keys (OPENAI_API_KEY etc.)
	//   3. sessionEnv — runtime overrides from /env or admin actions
	extraEnv := append([]string(nil), a.configEnv...)
	var provider core.ProviderConfig
	if index >= 0 && index < len(a.providers) {
		provider = a.providers[index]
	}
	extraEnv = append(extraEnv, providerEnv(provider)...)
	extraEnv = append(extraEnv, a.sessionEnv...)
	a.mu.RUnlock()
	if maintenance && backend != "app_server" {
		backend, appServerURL = "app_server", "stdio://"
	}
	if provider.Model != "" {
		model = provider.Model
	}
	baseURL := provider.BaseURL
	provName, provAPIKey, provWireAPI, provHeaders := providerCodexConfig(provider)
	var routeArgs []string

	if supportsThreadRoute(backend, appServerURL, provider) {
		var err error
		provName, routeArgs, err = threadProviderRoute(codexHome, workDir, sessionID, baseURL)
		if err != nil {
			if sessionID != "" {
				return nil, fmt.Errorf("%w: %v", core.ErrSessionResumeUnsafe, err)
			}
			return nil, err
		}
		extraEnv = append(extraEnv, "CC_CODEX_ROUTE_KEY="+provAPIKey)
	} else if provName != "" {
		if selected != "" && sessionID != "" {
			if err := validateOriginalProvider(codexHome, workDir, sessionID, provider); err != nil {
				return nil, err
			}
		}
		if !maintenance {
			if err := ensureCodexProviderConfig(codexHome, provName, baseURL, provWireAPI, provHeaders); err != nil {
				slog.Warn("codex: failed to write provider config", "provider", provName, "error", err)
			}
			if err := ensureCodexAuth(codexHome, provAPIKey); err != nil {
				slog.Warn("codex: failed to write auth.json", "provider", provName, "error", err)
			}
		}
	}

	if backend == "app_server" {
		if tier := speedServiceTier(speedMode); tier != "" {
			cliExtraArgs = append(append([]string(nil), cliExtraArgs...), "-c", fmt.Sprintf("service_tier=%q", tier))
		}
		session, err := newAppServerSession(ctx, cliBin, cliExtraArgs, appServerURL, workDir, model, reasoningEffort, mode, sessionID, baseURL, provName, extraEnv, codexHome, systemPrompt, appendPrompt, permissionProfile, requestUserInputTimeout, routeArgs...)
		if err != nil {
			return nil, err
		}
		if sessionID != "" && sessionID != core.ContinueSession && provName != "" && session.CurrentSessionID() != sessionID {
			_ = session.Close()
			return nil, fmt.Errorf("%w: codex returned a different provider thread", core.ErrSessionResumeUnsafe)
		}
		session.nextReasoningEffort = a.GetReasoningEffort
		session.nextSpeedMode = a.GetSpeedMode
		return session, nil
	}
	if codexHome != "" {
		extraEnv = append(extraEnv, "CODEX_HOME="+codexHome)
	}

	cliExtraArgs = append(append([]string(nil), cliExtraArgs...), routeArgs...)
	session, err := newCodexSession(ctx, cliBin, cliExtraArgs, workDir, model, reasoningEffort, mode, sessionID, baseURL, extraEnv, provName, systemPrompt, appendPrompt)
	if err != nil {
		return nil, err
	}
	session.nextReasoningEffort = a.GetReasoningEffort
	session.nextSpeedMode = a.GetSpeedMode
	return session, nil
}

func (a *Agent) ListSessions(ctx context.Context) ([]core.AgentSessionInfo, error) {
	// 容忍 nil ctx（仓库内已有直接传 nil 的调用方），避免列举整体 panic。
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.RLock()
	codexHome := a.codexHome
	workDir := a.workDir
	a.mu.RUnlock()
	return listCodexSessions(ctx, workDir, codexHome)
}

func (a *Agent) GetSessionHistory(_ context.Context, sessionID string, limit int) ([]core.HistoryEntry, error) {
	a.mu.RLock()
	codexHome := a.codexHome
	a.mu.RUnlock()
	return getSessionHistory(sessionID, codexHome, limit)
}

func (a *Agent) DeleteSession(_ context.Context, sessionID string) error {
	a.mu.RLock()
	codexHome := a.codexHome
	a.mu.RUnlock()
	path := findSessionFile(sessionID, codexHome)
	if path == "" {
		return fmt.Errorf("session file not found: %s", sessionID)
	}
	return os.Remove(path)
}

func (a *Agent) Stop() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.relayRoot == nil {
		return nil
	}
	err := a.relayRoot.RemoveAll(a.relayDirectory)
	closeErr := a.relayRoot.Close()
	a.relayRoot = nil
	if err != nil {
		return err
	}
	return closeErr
}

// SetMode changes the approval mode for future sessions.
func (a *Agent) SetMode(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = normalizeMode(mode)
	slog.Info("codex: approval mode changed", "mode", a.mode)
}

func (a *Agent) GetMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mode
}

// WorkspaceAgentOptions preserves backend and permission settings for derived workspaces.
func (a *Agent) WorkspaceAgentOptions() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()

	opts := map[string]any{
		"mode":    a.mode,
		"backend": a.backend,
	}
	if a.cmd != "" {
		opts["cmd"] = append([]string{a.cmd}, a.cliExtraArgs...)
	}
	if a.model != "" {
		opts["model"] = a.model
	}
	if a.reasoningEffort != "" {
		opts["reasoning_effort"] = a.reasoningEffort
	}
	if a.speedMode != "" {
		opts["speed"] = a.speedMode
	}
	if a.appServerURL != "" {
		opts["app_server_url"] = a.appServerURL
	}
	if a.permissionProfile != "" {
		opts["permission_profile"] = a.permissionProfile
	}
	if a.codexHome != "" {
		opts["codex_home"] = a.codexHome
	}
	if a.requestUserInputTimeout > 0 && a.requestUserInputTimeout != defaultRequestUserInputTimeout {
		opts["request_user_input_timeout_mins"] = int64(a.requestUserInputTimeout / time.Minute)
	}
	return opts
}

// ── SkillProvider implementation ──────────────────────────────

func (a *Agent) ManagedSkillDir(provider string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.backend == "app_server" && normalizeAppServerURL(a.appServerURL) != "stdio://" {
		return ""
	}
	if a.codexHome != "" {
		if !filepath.IsAbs(a.codexHome) || filepath.Clean(a.codexHome) == filepath.Clean(a.workDir) {
			return ""
		}
		return filepath.Join(a.codexHome, "skills")
	}
	index := a.activeIdx
	if provider != "" {
		index = -1
		for i, p := range a.providers {
			if p.Name == provider {
				index = i
				break
			}
		}
		if index < 0 {
			return ""
		}
	}
	var env []string
	if index >= 0 && index < len(a.providers) {
		env = providerEnv(a.providers[index])
	}
	return skillroots.NativeDir("CODEX_HOME", ".codex", a.configEnv, env, a.sessionEnv)
}

func (a *Agent) SkillDirs() []string {
	a.mu.RLock()
	workDir := a.workDir
	codexHome := a.codexHome
	a.mu.RUnlock()
	absDir, err := filepath.Abs(workDir)
	if err != nil {
		absDir = workDir
	}
	return codexSkillDirs(absDir, codexHome)
}

// ── ContextCompressor implementation ──────────────────────────

// CompressCommand returns "" because Codex native slash commands (/compact, /clear)
// are not reliably executed in exec/resume mode — they may be treated as plain text.
// See: https://github.com/chenhg5/cc-connect/issues/378
func (a *Agent) CompressCommand() string { return "" }

func (a *Agent) SupportsNativeCompression() bool { return true }

func codexSkillDirs(workDir, explicitCodexHome string) []string {
	homeDir, _ := os.UserHomeDir()
	codexHome := strings.TrimSpace(explicitCodexHome)
	if codexHome == "" {
		codexHome = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if codexHome == "" && homeDir != "" {
		codexHome = filepath.Join(homeDir, ".codex")
	}

	projectDirs := walkUpCodexProjectSkillDirs(workDir, homeDir)
	userDirs := make([]string, 0, 4)
	if codexHome != "" {
		userDirs = append(userDirs,
			filepath.Join(codexHome, "skills"),
			// Superpowers installs Codex-compatible skills under this layout.
			filepath.Join(codexHome, "superpowers", "skills"),
		)
		userDirs = append(userDirs, skillroots.Find(filepath.Join(codexHome, "plugins"))...)
	}
	if homeDir != "" {
		userDirs = append(userDirs,
			filepath.Join(homeDir, ".agents", "skills"),
			// Codex deliberately shares Claude-format SKILL.md directories.
			filepath.Join(homeDir, ".claude", "skills"),
		)
	}
	return uniqueCodexSkillDirs(append(projectDirs, userDirs...))
}

func walkUpCodexProjectSkillDirs(workDir, homeDir string) []string {
	current := filepath.Clean(workDir)
	homeDir = filepath.Clean(homeDir)
	stopAt := findCodexProjectRoot(current)

	var dirs []string
	for {
		if homeDir != "" && sameCodexPath(current, homeDir) {
			break
		}
		dirs = append(dirs,
			filepath.Join(current, ".agents", "skills"),
			filepath.Join(current, ".codex", "skills"),
			// Keep project-local Claude-format skills portable to Codex.
			filepath.Join(current, ".claude", "skills"),
		)
		if stopAt != "" && sameCodexPath(current, stopAt) {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return uniqueCodexSkillDirs(dirs)
}

func findCodexProjectRoot(start string) string {
	current := filepath.Clean(start)
	for {
		for _, marker := range []string{".git", ".jj"} {
			if _, err := os.Stat(filepath.Join(current, marker)); err == nil {
				return current
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

func sameCodexPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func uniqueCodexSkillDirs(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

// ── MemoryFileProvider implementation ─────────────────────────

func (a *Agent) ProjectMemoryFile() string {
	absDir, err := filepath.Abs(a.workDir)
	if err != nil {
		absDir = a.workDir
	}
	return filepath.Join(absDir, "AGENTS.md")
}

func (a *Agent) GlobalMemoryFile() string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(homeDir, ".codex")
	}
	return filepath.Join(codexHome, "AGENTS.md")
}

// ── ProviderSwitcher implementation ──────────────────────────

func (a *Agent) SetProviders(providers []core.ProviderConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = providers
}

func (a *Agent) SetActiveProvider(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if name == "" {
		a.activeIdx = -1
		slog.Info("codex: provider cleared")
		return true
	}
	for i, p := range a.providers {
		if p.Name == name {
			a.activeIdx = i
			slog.Info("codex: provider switched", "provider", name)
			return true
		}
	}
	return false
}

func (a *Agent) GetActiveProvider() *core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.activeIdx < 0 || a.activeIdx >= len(a.providers) {
		return nil
	}
	p := a.providers[a.activeIdx]
	return &p
}

func (a *Agent) ListProviders() []core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := make([]core.ProviderConfig, len(a.providers))
	copy(result, a.providers)
	return result
}

func (a *Agent) providerEnvLocked() []string {
	if a.activeIdx < 0 || a.activeIdx >= len(a.providers) {
		return nil
	}
	return providerEnv(a.providers[a.activeIdx])
}

func providerEnv(p core.ProviderConfig) []string {
	var env []string
	if p.APIKey != "" {
		env = append(env, "OPENAI_API_KEY="+p.APIKey)
	}
	if p.BaseURL != "" {
		env = append(env, "OPENAI_BASE_URL="+p.BaseURL)
	}
	for k, v := range p.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// providerCodexConfig returns Codex-specific config for the selected provider.
// Returns non-empty name when the provider has codex config (wire_api, headers)
// OR when it has a BaseURL (third-party provider needing auth.json).
func providerCodexConfig(p core.ProviderConfig) (name string, apiKey string, wireAPI string, headers map[string]string) {
	hasCodexConfig := p.CodexWireAPI != "" || len(p.CodexHTTPHeaders) > 0
	isThirdParty := p.BaseURL != "" && p.APIKey != ""
	if !hasCodexConfig && !isThirdParty {
		return
	}
	return p.Name, p.APIKey, p.CodexWireAPI, p.CodexHTTPHeaders
}

// PermissionModes returns the supported codex permission modes.
//
// Behavior depends on backend:
//   - exec backend (default): codex exec has no approval IPC, so all modes run
//     with approval_policy=never. Sandbox tier is what controls access. The
//     "suggest" label refers to the *intent* (read-only safety) — the CLI does
//     not pop interactive approval prompts on this backend.
//   - app_server backend: "suggest" enables real interactive approval requests
//     (execCommandApproval / applyPatchApproval / permissionsApproval).
//
// Note: auto-edit and full-auto produce the same flags on the exec backend
// (codex CLI has no separate "ask for shell only" mode); auto-edit is kept as
// an alias for backward compatibility with existing user configs.
func (a *Agent) PermissionModes() []core.PermissionModeInfo {
	return []core.PermissionModeInfo{
		{Key: "suggest", Name: "Suggest", NameZh: "建议",
			Desc:   "Read-only sandbox; on exec backend no prompts, on app_server backend asks for every tool call",
			DescZh: "只读沙箱；exec 后端不弹审批，app_server 后端每次工具调用都会询问"},
		{Key: "auto-edit", Name: "Auto Edit", NameZh: "自动编辑",
			Desc:   "Workspace-write sandbox, no approval prompts (alias of Full Auto)",
			DescZh: "工作区可写沙箱，不弹审批（等同于全自动）"},
		{Key: "full-auto", Name: "Full Auto", NameZh: "全自动",
			Desc:   "Workspace-write sandbox, no approval prompts",
			DescZh: "工作区可写沙箱，不弹审批"},
		{Key: "yolo", Name: "YOLO", NameZh: "YOLO 模式",
			Desc:   "Bypass all approvals and sandbox (DANGEROUS)",
			DescZh: "跳过所有审批和沙箱（危险）"},
	}
}
