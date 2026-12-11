package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

func ProjectCreationOptions(dataDir, agent string) (projectcreate.Options, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return projectcreate.Options{}, err
	}
	options := projectcreate.Options{WorkRoot: filepath.Join(dataDir, "managed-projects"), ServiceEndpoint: agent == "reasonix"}
	for _, p := range cfg.Projects {
		if p.Agent.Type == agent {
			options.Templates = append(options.Templates, p.Name)
		}
	}
	for _, p := range cfg.Providers {
		if len(p.AgentTypes) == 0 || slices.Contains(p.AgentTypes, agent) {
			options.Providers = append(options.Providers, p.Name)
		}
	}
	sort.Strings(options.Templates)
	sort.Strings(options.Providers)
	return options, nil
}

func ProjectCreationAgentOptions(item projectcreate.Spec) (map[string]any, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	project, _, err := projectCreationTemplate(cfg, item)
	if err != nil {
		return nil, err
	}
	if project.Agent.Options == nil {
		project.Agent.Options = map[string]any{}
	}
	if item.Command != "" {
		project.Agent.Options["cmd"] = item.Command
	}
	return project.Agent.Options, nil
}

func PreviewProjectCreation(dataDir string, plan projectcreate.Plan) (projectcreate.Plan, error) {
	if err := projectcreate.Validate(plan); err != nil {
		return plan, err
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return plan, err
	}
	plan.Items = slices.Clone(plan.Items)
	for i := range plan.Items {
		item := &plan.Items[i]
		for _, p := range cfg.Projects {
			if strings.EqualFold(p.Name, item.Name) {
				return plan, projectcreate.ErrName
			}
		}
		if item.WorkDir == "" {
			item.WorkDir = filepath.Join(dataDir, "managed-projects", item.Name, "work")
		}
		if item.WorkDir, err = resolveCreationDirectory(item.WorkDir); err != nil {
			return plan, err
		}
		_, revision, err := projectCreationTemplate(cfg, *item)
		if err != nil {
			return plan, err
		}
		if item.Revision != "" && item.Revision != revision {
			return plan, projectcreate.ErrTemplate
		}
		item.Revision = revision
		if item.Agent == "reasonix" {
			u, err := url.Parse(item.Endpoint)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return plan, projectcreate.ErrEndpoint
			}
			item.Endpoint = strings.TrimRight(item.Endpoint, "/")
			for _, existing := range cfg.Projects {
				endpoint, _ := existing.Agent.Options["serve_url"].(string)
				if existing.Agent.Type == item.Agent && strings.EqualFold(strings.TrimRight(endpoint, "/"), item.Endpoint) {
					return plan, projectcreate.ErrEndpoint
				}
			}
			for _, other := range plan.Items[:i] {
				if strings.EqualFold(other.Endpoint, item.Endpoint) {
					return plan, projectcreate.ErrEndpoint
				}
			}
		}
	}
	return plan, nil
}

func projectCreationTemplate(cfg *Config, item projectcreate.Spec) (ProjectConfig, string, error) {
	project := ProjectConfig{Agent: AgentConfig{Type: item.Agent, Options: map[string]any{}}}
	if item.Template != "" {
		source := findProjectConfig(cfg, item.Template)
		if source == nil || source.Agent.Type != item.Agent {
			return project, "", projectcreate.ErrTemplate
		}
		var b bytes.Buffer
		if err := toml.NewEncoder(&b).Encode(source); err != nil {
			return project, "", err
		}
		if _, err := toml.Decode(b.String(), &project); err != nil {
			return project, "", err
		}
	}
	if item.Provider != "" {
		found := false
		for _, p := range cfg.Providers {
			if p.Name == item.Provider && (len(p.AgentTypes) == 0 || slices.Contains(p.AgentTypes, item.Agent)) {
				found = true
			}
		}
		if !found {
			return project, "", errors.New("provider unavailable for selected agent")
		}
		if !slices.Contains(project.Agent.ProviderRefs, item.Provider) {
			project.Agent.ProviderRefs = append(project.Agent.ProviderRefs, item.Provider)
		}
	}
	var globals []ProviderConfig
	for _, p := range cfg.Providers {
		if slices.Contains(project.Agent.ProviderRefs, p.Name) {
			globals = append(globals, p)
		}
	}
	b, err := json.Marshal(struct {
		Project ProjectConfig
		Globals []ProviderConfig
	}{project, globals})
	if err != nil {
		return project, "", err
	}
	sum := sha256.Sum256(b)
	return project, hex.EncodeToString(sum[:]), nil
}

func ApplyProjectCreation(dataDir, operation string, item projectcreate.Spec, credentials projectcreate.Credentials) error {
	if projectcreate.Validate(projectcreate.Plan{Items: []projectcreate.Spec{item}}) != nil || operation == "" || credentials.AppID == "" || credentials.AppSecret == "" || credentials.Owner == "" || credentials.Owner == "*" || credentials.Platform != "feishu" && credentials.Platform != "lark" {
		return errors.New("invalid approved project creation")
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return err
	}
	for _, p := range cfg.Projects {
		if strings.EqualFold(p.Name, item.Name) {
			if p.Name == item.Name && p.ProvisioningID == operation && len(p.Platforms) == 1 && p.Platforms[0].Options["app_id"] == credentials.AppID && p.AdminFrom == credentials.Owner {
				return nil
			}
			return errors.New("project name conflict")
		}
		for _, platform := range p.Platforms {
			if platform.Options["app_id"] == credentials.AppID {
				return errors.New("application already belongs to another project")
			}
		}
	}
	p, revision, err := projectCreationTemplate(cfg, item)
	if err != nil || revision != item.Revision || item.Revision == "" {
		return projectcreate.ErrTemplate
	}
	work, err := resolveCreationDirectory(item.WorkDir)
	if err != nil || work != item.WorkDir {
		return errors.New("project workspace changed after preview")
	}
	runtimeRoot, err := resolveCreationDirectory(filepath.Join(dataDir, "managed-projects", item.Name))
	if err != nil {
		return err
	}
	base, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(base, runtimeRoot)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("project runtime directory escapes data directory")
	}
	if p.Agent.Options == nil {
		p.Agent.Options = map[string]any{}
	}
	p.Name, p.ProvisioningID, p.AdminFrom = item.Name, operation, credentials.Owner
	p.Platforms = []PlatformConfig{{Type: credentials.Platform, Options: map[string]any{"app_id": credentials.AppID, "app_secret": credentials.AppSecret, "allow_from": credentials.Owner, "enable_feishu_card": true}}}
	p.Users, p.Observe = nil, nil
	p.Mode, p.BaseDir = "", ""
	p.Heartbeat.SessionKey = ""
	disabled := false
	p.Heartbeat.Enabled = &disabled
	p.Agent.Options["work_dir"] = work
	if item.Agent == "codex" {
		p.Agent.Options["codex_home"] = filepath.Join(runtimeRoot, "home", ".codex")
	}
	if item.Model != "" {
		p.Agent.Options["model"] = item.Model
	}
	if item.Command != "" {
		p.Agent.Options["cmd"] = item.Command
		if item.Agent == "acp" {
			p.Agent.Options["command"] = item.Command
		}
	}
	if item.Provider != "" {
		p.Agent.Options["provider"] = item.Provider
	}
	// Redirect runtime homes/caches in both project and Provider environments.
	// This preserves API/model settings without sharing the template's sessions.
	paths := map[string]string{
		"HOME": "home", "USERPROFILE": "home", "CLAUDE_CONFIG_DIR": "home/.claude", "CODEX_HOME": "home/.codex",
		"TEMP": "tmp", "TMP": "tmp", "TMPDIR": "tmp", "XDG_CACHE_HOME": "cache", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data",
	}
	env := map[string]any{}
	if old, ok := p.Agent.Options["env"].(map[string]any); ok {
		for k, v := range old {
			env[k] = v
		}
	}
	for k, sub := range paths {
		env[k] = filepath.Join(runtimeRoot, sub)
	}
	if item.Agent == "reasonix" {
		p.Agent.Options["serve_url"] = item.Endpoint
	}
	if item.Agent == "tmux" {
		p.Agent.Options["session"] = "cc-project-" + item.Name
		p.Agent.Options["pane"] = "0"
		p.Agent.Options["auto_create"] = true
	}
	p.Agent.Options["env"] = env
	// Resolve references to independent copies so a shared Provider cannot put
	// the new agent back into the template's HOME through an env override.
	temporary := *cfg
	temporary.Projects = append(slices.Clone(cfg.Projects), p)
	providers, err := effectiveProjectProviders(&temporary, item.Name)
	if err != nil {
		return err
	}
	for i := range providers {
		if providers[i].Env == nil {
			providers[i].Env = map[string]string{}
		}
		for k, sub := range paths {
			providers[i].Env[k] = filepath.Join(runtimeRoot, sub)
		}
	}
	p.Agent.Providers, p.Agent.ProviderRefs = providers, nil
	var block strings.Builder
	if err := toml.NewEncoder(&block).Encode(struct {
		Projects []ProjectConfig `toml:"projects"`
	}{[]ProjectConfig{p}}); err != nil {
		return err
	}
	original, err := os.ReadFile(ConfigPath)
	if err != nil {
		return err
	}
	combined := string(original) + "\n" + block.String()
	var checked Config
	if _, err := toml.Decode(combined, &checked); err != nil || len(checked.Projects) != len(cfg.Projects)+1 {
		return errors.New("invalid project configuration append")
	}
	// Validate every descendant before the first mkdir; a pre-existing child
	// may be a link even when the runtime root itself is an ordinary directory.
	for _, sub := range paths {
		target := filepath.Join(runtimeRoot, sub)
		resolved, err := resolveCreationDirectory(target)
		if err != nil || resolved != target {
			return projectcreate.ErrDirectory
		}
	}
	agySettings, agySettingsData, err := projectCreationAgySettings(p, runtimeRoot)
	if err != nil {
		return err
	}
	for _, sub := range paths {
		if err := os.MkdirAll(filepath.Join(runtimeRoot, sub), 0700); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(work, 0700); err != nil {
		return err
	}
	if len(agySettingsData) > 0 {
		if err := os.MkdirAll(filepath.Dir(agySettings), 0700); err != nil {
			return err
		}
		if err := writeCreationFile(agySettings, agySettingsData); err != nil {
			return err
		}
	}
	return writeCreationFile(ConfigPath, []byte(combined))
}

func writeCreationFile(target string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(target), ".project-create-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}

func resolveCreationDirectory(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", errors.New("absolute project directory required")
	}
	clean := filepath.Clean(directory)
	parent := clean
	for {
		info, err := os.Stat(parent)
		if err == nil {
			if !info.IsDir() {
				return "", errors.New("project path is not a directory")
			}
			resolved, err := filepath.EvalSymlinks(parent)
			if err != nil {
				return "", err
			}
			rel, err := filepath.Rel(parent, clean)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, rel), nil
		}
		if !os.IsNotExist(err) || filepath.Dir(parent) == parent {
			return "", errors.New("project directory cannot be resolved")
		}
		if _, err := os.Lstat(parent); err == nil {
			return "", projectcreate.ErrDirectory
		}
		parent = filepath.Dir(parent)
	}
}
