package codex

import (
	"context"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

var _ core.CredentialProtectionAgent = (*Agent)(nil)

func (a *Agent) SetCredentialProtectionCheck(required func() bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.protectionRequired = required
}

// Host-side probes can otherwise combine a custom endpoint with an unrelated
// key from the daemon environment or start a second unprotected CLI.
func (a *Agent) protectionEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.protectionRequired != nil && a.protectionRequired()
}

func (a *Agent) guardConfigLocked(r core.ProtectionRequest) (credentialguard.Config, error) {
	p := r.Provider
	if !a.relayConfigSupportedLocked() {
		return credentialguard.Config{}, credentialguard.ErrRuntime
	}
	if p.CodexWireAPI != "" && p.CodexWireAPI != "responses" || len(p.CodexHTTPHeaders) != 0 || len(p.Env) != 0 {
		return credentialguard.Config{}, credentialguard.ErrEndpoint
	}
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	bin := a.cmd
	if bin == "" {
		bin = "codex"
	}
	return credentialguard.Config{
		Access:   r.Access,
		Binary:   bin,
		Endpoint: credentialguard.Endpoint{Protocol: credentialguard.Responses, Key: p.APIKey, BaseURL: base},
		WorkDir:  a.workDir, DataDir: r.DataDir, Scope: r.Scope, PrivatePaths: []string{r.ConfigPath, a.codexHome},
	}, nil
}

func (a *Agent) CheckCredentialProtection(ctx context.Context, r core.ProtectionRequest) error {
	a.mu.RLock()
	cfg, err := a.guardConfigLocked(r)
	a.mu.RUnlock()
	if err != nil {
		return err
	}
	return cfg.Check(ctx)
}

const guardedProvider = "cc_connect_protected"

func stageProtectedInputs(dst interface {
	StoreInput(string, []byte) (string, error)
}, prompt string, images []core.ImageAttachment, files []core.FileAttachment) (string, []string, error) {
	filePaths, imagePaths, err := core.StoreProtectedInputs(dst, files, images)
	if err != nil {
		return "", nil, err
	}
	prompt = core.AppendFileRefs(prompt, filePaths)
	if strings.TrimSpace(prompt) == "" && len(images) > 0 {
		prompt = "Please analyze the attached image(s)."
	}
	return prompt, imagePaths, nil
}

func (s *appServerSession) stageInputs(prompt, messageID string, images []core.ImageAttachment, files []core.FileAttachment) (string, []string, error) {
	if p := credentialguard.FromContext(s.ctx); p != nil {
		return stageProtectedInputs(p, prompt, images, files)
	}
	prompt = core.AppendFileRefs(prompt, core.SaveFilesToDisk(s.workDir, messageID, files))
	return s.stageImages(prompt, images)
}

func guardedRoute(proxy *credentialguard.Process) []string {
	var out []string
	for _, kv := range []string{`name="cc_connect_protected"`, fmt.Sprintf("base_url=%q", proxy.URL()), fmt.Sprintf("env_key=%q", credentialguard.RouteKey), `wire_api="responses"`, "supports_websockets=false", "requires_openai_auth=false"} {
		out = append(out, "-c", "model_providers."+guardedProvider+"."+kv)
	}
	return out
}

// No daily environment, authentication files, provider config rewrites or
// additional permission profile can enter this independent launch path.
func (a *Agent) StartProtectedSession(ctx context.Context, id string, r core.ProtectionRequest) (core.AgentSession, error) {
	a.mu.RLock()
	cfg, err := a.guardConfigLocked(r)
	backend, bin, model, mode, effort, speed := a.backend, a.cmd, a.model, a.mode, a.reasoningEffort, a.speedMode
	extra := append([]string(nil), a.cliExtraArgs...)
	prompt, appendPrompt, timeout := a.systemPrompt, a.appendPrompt, a.requestUserInputTimeout
	a.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	if r.Provider.Model != "" {
		model = r.Provider.Model
	}
	if backend != "app_server" {
		if err := cfg.Check(ctx); err != nil {
			return nil, err
		}
		s, err := newCodexSession(ctx, bin, extra, cfg.WorkDir, model, effort, mode, id, "", nil, guardedProvider, prompt, appendPrompt)
		if err != nil {
			return nil, err
		}
		s.protection = &cfg
		s.protectedHint = r.ToolInstructions
		s.nextReasoningEffort = a.GetReasoningEffort
		s.nextSpeedMode = a.GetSpeedMode
		return s, nil
	}
	proxy, err := credentialguard.Prepare(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if tier := speedServiceTier(speed); tier != "" {
		extra = append(extra, "-c", fmt.Sprintf("service_tier=%q", tier))
	}
	s, err := newAppServerSession(credentialguard.WithProcess(ctx, proxy), bin, extra, "stdio://", cfg.WorkDir, model, effort, mode, id, "", guardedProvider, nil, "", prompt, appendPrompt, "", timeout, guardedRoute(proxy)...)
	if err != nil {
		proxy.Close()
		return nil, credentialguard.ErrRuntime
	}
	if id != "" && id != core.ContinueSession && s.CurrentSessionID() != id {
		_ = s.Close()
		return nil, core.ErrSessionResumeUnsafe
	}
	s.protectedHint = r.ToolInstructions
	s.nextReasoningEffort = a.GetReasoningEffort
	s.nextSpeedMode = a.GetSpeedMode
	return s, nil
}
