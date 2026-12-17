package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	providerBundleFormat   = "cc-connect-providers"
	providerBundleVersion  = 1
	maxProviderBundleBytes = 8 << 20
)

// ProviderBundle contains only portable provider settings, never project paths,
// platform credentials, or the source project's active-provider selection.
type ProviderBundle struct {
	Format    string           `json:"format"`
	Version   int              `json:"version"`
	Providers []ProviderConfig `json:"providers"`
}

type ProviderImportResult struct {
	Added              []string
	SkippedName        []string
	SkippedCredentials []string
	Providers          []ProviderConfig
	ActiveProvider     string
}

// ExportProjectProviders expands global references and environment placeholders
// on a private snapshot so the receiving machine needs no source configuration.
func ExportProjectProviders(projectName string) ([]byte, int, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, 0, err
	}
	providers, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, 0, err
	}
	data, err := EncodeProviderBundle(providers)
	return data, len(providers), err
}

func EncodeProviderBundle(providers []ProviderConfig) ([]byte, error) {
	data, err := json.MarshalIndent(ProviderBundle{
		Format: providerBundleFormat, Version: providerBundleVersion, Providers: providers,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(data) > maxProviderBundleBytes {
		return nil, fmt.Errorf("provider export exceeds 8 MiB")
	}
	return data, nil
}

// ImportProjectProviders validates every attachment before writing, deduplicates
// against effective project providers and earlier entries, then saves once.
// A failed save cannot report success or publish new runtime providers.
func ImportProjectProviders(projectName string, bundles [][]byte) (*ProviderImportResult, error) {
	return importProjectProviders(projectName, bundles, false)
}

// ReplaceProjectProviders atomically replaces only the target project's provider
// list and references. Shared definitions and other projects are left intact.
func ReplaceProjectProviders(projectName string, bundles [][]byte) (*ProviderImportResult, error) {
	return importProjectProviders(projectName, bundles, true)
}

func importProjectProviders(projectName string, bundles [][]byte, replace bool) (*ProviderImportResult, error) {
	return importProvidersAtRevision(projectName, bundles, replace, "", "", 0)
}

// ApplyProviderBundle pins the target to the same effective configuration
// inspected at preview, including shared refs, credentials and active selection.
func ApplyProviderBundle(projectName, agentType, revision string, count int, data []byte, replace bool) (*ProviderImportResult, error) {
	if agentType == "" || revision == "" || count < 1 {
		return nil, ErrProviderManageRevisionMismatch
	}
	return importProvidersAtRevision(projectName, [][]byte{data}, replace, agentType, revision, count)
}

func importProvidersAtRevision(projectName string, bundles [][]byte, replace bool, agentType, revision string, count int) (*ProviderImportResult, error) {
	providers, err := decodeProviderBundles(bundles)
	if err != nil {
		return nil, err
	}
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	var project *ProjectConfig
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			project = &cfg.Projects[i]
			break
		}
	}
	if project == nil {
		return nil, fmt.Errorf("target project not found")
	}
	if replace && revision == "" {
		return replaceProjectProviders(cfg, project, providers)
	}
	existing, err := effectiveProjectProviders(cfg, projectName)
	if err != nil {
		return nil, err
	}
	if revision != "" {
		actual, err := projectProviderManageRevision(cfg, project, existing)
		if err != nil {
			return nil, err
		}
		if actual != revision || !strings.EqualFold(strings.TrimSpace(project.Agent.Type), agentType) || len(providers) != count {
			return nil, ErrProviderManageRevisionMismatch
		}
		if replace {
			return replaceProjectProviders(cfg, project, providers)
		}
	}
	result := &ProviderImportResult{Providers: existing}
	names := make(map[string]bool, len(existing))
	credentials := make(map[[2]string]bool, len(existing))
	for _, p := range existing {
		names[p.Name] = true
		credentials[providerCredentials(p)] = true
	}
	for _, p := range providers {
		p = p.ResolveForAgent(project.Agent.Type)
		if names[p.Name] {
			result.SkippedName = append(result.SkippedName, p.Name)
			continue
		}
		if credentials[providerCredentials(p)] {
			result.SkippedCredentials = append(result.SkippedCredentials, p.Name)
			continue
		}
		names[p.Name] = true
		credentials[providerCredentials(p)] = true
		project.Agent.Providers = append(project.Agent.Providers, p)
		result.Providers = append(result.Providers, p)
		result.Added = append(result.Added, p.Name)
	}
	if len(result.Added) > 0 {
		if err := saveConfig(cfg); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func replaceProjectProviders(cfg *Config, project *ProjectConfig, providers []ProviderConfig) (*ProviderImportResult, error) {
	if len(providers) == 0 {
		return nil, fmt.Errorf("replacement provider list must not be empty")
	}
	names := make(map[string]bool, len(providers))
	for i, p := range providers {
		if names[p.Name] {
			return nil, fmt.Errorf("replacement contains duplicate provider names")
		}
		names[p.Name] = true
		providers[i] = p.ResolveForAgent(project.Agent.Type)
	}
	active, _ := project.Agent.Options["provider"].(string)
	if !names[active] {
		active = providers[0].Name
	}
	if project.Agent.Options == nil {
		project.Agent.Options = make(map[string]any)
	}
	project.Agent.Options["provider"] = active
	project.Agent.ProviderRefs = nil
	project.Agent.Providers = providers
	if err := saveConfig(cfg); err != nil {
		return nil, err
	}
	return &ProviderImportResult{Providers: providers, ActiveProvider: active}, nil
}

func providerCredentials(p ProviderConfig) [2]string {
	return [2]string{p.APIKey, strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")}
}

// Work on a deep copy: resolving refs or env vars must not flatten unrelated
// projects or replace their env placeholders in the config being saved.
func effectiveProjectProviders(cfg *Config, projectName string) ([]ProviderConfig, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var resolved Config
	if err := json.Unmarshal(data, &resolved); err != nil {
		return nil, err
	}
	resolveEnvInConfig(&resolved)
	resolved.ResolveProviderRefs()
	for _, project := range resolved.Projects {
		if project.Name == projectName {
			providers := project.Agent.Providers
			for i := range providers {
				providers[i] = providers[i].ResolveForAgent(project.Agent.Type)
				p := &providers[i]
				if p.APIKey == "" && p.Codex != nil && p.Codex.EnvKey != "" {
					p.APIKey = p.Env[p.Codex.EnvKey]
					if p.APIKey == "" {
						p.APIKey = os.Getenv(p.Codex.EnvKey)
					}
				}
			}
			return providers, nil
		}
	}
	return nil, fmt.Errorf("target project not found")
}

func decodeProviderBundles(bundles [][]byte) ([]ProviderConfig, error) {
	if len(bundles) == 0 {
		return nil, fmt.Errorf("no provider bundle attached")
	}
	var providers []ProviderConfig
	total := 0
	for _, data := range bundles {
		total += len(data)
		if total > maxProviderBundleBytes {
			return nil, fmt.Errorf("provider import exceeds 8 MiB")
		}
		var bundle ProviderBundle
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&bundle); err != nil {
			// JSON errors may contain credential values or user-controlled keys.
			return nil, fmt.Errorf("invalid provider bundle JSON")
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("unexpected data after provider bundle")
		}
		if bundle.Format != providerBundleFormat || bundle.Version != providerBundleVersion {
			return nil, fmt.Errorf("unsupported provider bundle format or version")
		}
		for _, p := range bundle.Providers {
			if strings.TrimSpace(p.Name) == "" || strings.ContainsAny(p.Name, "\r\n\x00") {
				return nil, fmt.Errorf("provider name is missing or invalid")
			}
			providers = append(providers, p)
		}
	}
	return providers, nil
}
