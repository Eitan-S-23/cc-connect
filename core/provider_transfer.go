package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
)

const ProviderBundleFileName = "cc-connect-providers.json"

const providerForceImportTTL = 5 * time.Minute

type providerImportScope struct {
	platform, session, user string
}

var providerSubcommands = []string{
	"list", "add", "remove", "switch", "current", "clear", "reset", "none", "export", "import", "new", "manage",
}

type ProviderImportResult struct {
	Added              []string
	SkippedName        []string
	SkippedCredentials []string
	Providers          []ProviderConfig
	ActiveProvider     string
}

func (e *Engine) SetProviderReplaceFunc(replace func([][]byte) (*ProviderImportResult, error)) {
	e.providerReplaceFunc = replace
}

func (e *Engine) SetProviderTransferFuncs(export func() ([]byte, int, error), importProviders func([][]byte) (*ProviderImportResult, error)) {
	e.providerExportFunc = export
	e.providerImportFunc = importProviders
}

func (e *Engine) addProviderTransferButtons(cb *CardBuilder) {
	cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgProviderManageButton), "cmd:/provider manage"))
	if e.providerManageCallbacksSnapshot() != nil {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("provider_push_merge"), "cmd:/provider manage push"))
		cb.ButtonsEqual(DangerBtn(e.i18n.T("provider_push_replace"), "cmd:/provider manage push-force"))
	}
	// Use command dispatch so file delivery and actor authorization follow the
	// same path as explicitly typing these commands, including workspace menus.
	cb.ButtonsEqual(
		DefaultBtn(e.i18n.T(MsgProviderImportButton), "cmd:/provider import"),
		DefaultBtn(e.i18n.T(MsgProviderExportButton), "cmd:/provider export"),
	)
	cb.ButtonsEqual(
		PrimaryBtn(e.i18n.T(MsgProviderNewButton), "cmd:/provider new"),
		DefaultBtn(e.i18n.T(MsgProviderForceButton), "cmd:/provider import --force"),
	)
}

func isProviderTransferCommand(content string) bool {
	args := strings.Fields(content)
	if len(args) < 2 || !strings.HasPrefix(args[0], "/") || matchPrefix(strings.ToLower(strings.TrimPrefix(args[0], "/")), builtinCommands) != "provider" {
		return false
	}
	sub := matchSubCommand(strings.ToLower(args[1]), providerSubcommands)
	return sub == "export" || sub == "import"
}

func providerTransferFiles(msg *Message) [][]byte {
	var result [][]byte
	for _, file := range msg.Files {
		// Quoting an old file is not an import request. Only actual attachments
		// (including forwarded attachments) participate in automatic imports.
		if file.FromQuote {
			continue
		}
		name := strings.ToLower(filepath.Base(file.FileName))
		if strings.HasPrefix(name, "cc-connect-providers") && strings.HasSuffix(name, ".json") {
			result = append(result, file.Data)
			continue
		}
		if len(file.Data) > 8<<20 {
			continue
		}
		var header struct {
			Format string `json:"format"`
		}
		if json.Unmarshal(file.Data, &header) == nil && header.Format == "cc-connect-providers" {
			result = append(result, file.Data)
		}
	}
	return result
}

func (e *Engine) cmdProviderExport(p Platform, msg *Message) {
	if e.providerExportFunc == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderTransferUnavailable))
		return
	}
	sender, ok := p.(FileSender)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderExportNoFiles))
		return
	}
	data, count, err := e.providerExportFunc()
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderExportFailed))
		return
	}
	if count == 0 {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderListEmpty))
		return
	}
	if err := e.waitOutgoing(p); err != nil {
		return
	}
	if err := sender.SendFile(e.ctx, msg.ReplyCtx, FileAttachment{
		FileName: ProviderBundleFileName, MimeType: "application/json", Data: data,
	}); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderExportFailed))
		return
	}
	e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgProviderExported, count))
}

func (e *Engine) cmdProviderImport(p Platform, msg *Message, args ...string) {
	if len(args) > 1 || (len(args) == 1 && args[0] != "--force" && args[0] != "--cancel") {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderImportUsage))
		return
	}
	scope := providerImportScope{p.Name(), msg.SessionKey, msg.UserID}
	if len(args) == 1 && args[0] == "--cancel" {
		e.providerTransferMu.Lock()
		delete(e.providerForceImports, scope)
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderForceCancelled))
		return
	}
	force := len(args) == 1 && args[0] == "--force"
	files := providerTransferFiles(msg)
	if len(files) == 0 && !force {
		// Choosing ordinary import must not leave an earlier force request armed.
		e.providerTransferMu.Lock()
		delete(e.providerForceImports, scope)
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderImportUsage))
		return
	}
	if e.providerImportFunc == nil || (force && e.providerReplaceFunc == nil) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderTransferUnavailable))
		return
	}
	if _, ok := e.agent.(ProviderSwitcher); !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderNotSupported))
		return
	}
	if force && (scope.user == "" || scope.session == "") {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/provider import --force"))
		return
	}
	// Serialize commit + runtime publication: simultaneous forwards must not
	// publish an older snapshot after a more recent import has completed.
	e.providerTransferMu.Lock()
	if len(files) == 0 {
		if e.providerForceImports == nil {
			e.providerForceImports = make(map[providerImportScope]time.Time)
		}
		e.providerForceImports[scope] = time.Now().Add(providerForceImportTTL)
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderForceArmed))
		return
	}
	if deadline, pending := e.providerForceImports[scope]; pending {
		// Consume even on invalid files/save failure: replacement never remains
		// armed for an unrelated future forward after an attempted import.
		delete(e.providerForceImports, scope)
		if !force && !time.Now().Before(deadline) {
			e.providerTransferMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderForceExpired))
			return
		}
		force = true
	}
	importProviders := e.providerImportFunc
	if force {
		importProviders = e.providerReplaceFunc
	}
	if importProviders == nil {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderTransferUnavailable))
		return
	}
	result, err := importProviders(files)
	if err == nil && result != nil {
		if force {
			e.publishReplacedProviders(result)
		} else {
			e.publishImportedProviders(result.Providers)
		}
	}
	e.providerTransferMu.Unlock()
	if err != nil || result == nil {
		// Do not echo parser, filesystem, or platform errors containing secrets.
		key := MsgProviderImportFailed
		if force {
			key = MsgProviderForceFailed
		}
		e.reply(p, msg.ReplyCtx, e.i18n.T(key))
		return
	}
	if force {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgProviderForceImported, len(result.Providers)))
		return
	}
	var report strings.Builder
	fmt.Fprintln(&report, e.i18n.Tf(MsgProviderImported, len(result.Added), len(result.SkippedName)+len(result.SkippedCredentials)))
	for _, group := range []struct {
		key   MsgKey
		names []string
	}{
		{MsgProviderImportAdded, result.Added},
		{MsgProviderImportSkippedName, result.SkippedName},
		{MsgProviderImportSkippedCredentials, result.SkippedCredentials},
	} {
		for _, name := range group.names {
			fmt.Fprintln(&report, e.i18n.Tf(group.key, name))
		}
	}
	for _, chunk := range SplitMessageCodeFenceAware(report.String(), maxPlatformMessageLen) {
		e.reply(p, msg.ReplyCtx, chunk)
	}
}

// Refresh adapters and retire processes holding old credentials only after the
// complete configuration has been saved. Local conversation history is retained.
// Implementations of ThreadProviderSwitcher keep the backend thread whenever
// they can validate it against the replacement snapshot.
func (e *Engine) publishReplacedProviders(result *ProviderImportResult) {
	providersByName := make(map[string]ProviderConfig, len(result.Providers))
	for _, provider := range result.Providers {
		providersByName[provider.Name] = provider
	}
	names := make(map[string]bool, len(providersByName))
	for name := range providersByName {
		names[name] = true
	}
	fallback := ""
	if len(result.Providers) > 0 {
		fallback = result.Providers[0].Name
	}
	type replacedScope struct {
		agent     Agent
		sessions  *SessionManager
		oldActive string
	}
	var refresh []replacedScope
	apply := func(agent Agent, sessions *SessionManager) {
		oldActive := ""
		if sw, ok := agent.(ProviderSwitcher); ok {
			selected := fallback
			if active := sw.GetActiveProvider(); active != nil {
				oldActive = active.Name
				if names[active.Name] {
					selected = active.Name
				}
			}
			sw.SetProviders(append([]ProviderConfig(nil), result.Providers...))
			sw.SetActiveProvider(selected)
		}
		if sessions != nil {
			refresh = append(refresh, replacedScope{agent: agent, sessions: sessions, oldActive: oldActive})
		}
	}
	apply(e.agent, e.sessions)
	if e.workspacePool != nil {
		for _, ws := range e.workspacePool.All() {
			ws.mu.Lock()
			apply(ws.agent, ws.sessions)
			ws.mu.Unlock()
		}
	}
	e.cancelAutoRetry("")
	e.interactiveMu.Lock()
	states := make(map[string]*interactiveState, len(e.interactiveStates))
	for key, state := range e.interactiveStates {
		states[key] = state
	}
	e.interactiveMu.Unlock()
	for key, state := range states {
		e.cleanupInteractiveState(key, state)
	}
	for _, sc := range refresh {
		for _, session := range sc.sessions.AllSessions() {
			oldSID := session.GetAgentSessionID()
			ap := session.GetActiveProvider()
			providerName := ap
			if providerName == "" {
				providerName = sc.oldActive
			}
			if !names[ap] {
				session.SetActiveProvider(fallback)
				providerName = fallback
			}
			if oldSID != "" {
				if target, ok := providersByName[providerName]; !ok || !providerThreadKept(sc.agent, oldSID, target) {
					session.SetAgentSessionID("", "")
					slog.Info("provider replace: cleared agent session thread", "project", e.name, "session", session.ID, "provider", providerName)
				}
			}
		}
		sc.sessions.Save()
	}
}

func (e *Engine) publishImportedProviders(providers []ProviderConfig) {
	apply := func(agent Agent) {
		if sw, ok := agent.(ProviderSwitcher); ok {
			name := ""
			if active := sw.GetActiveProvider(); active != nil {
				name = active.Name
			}
			sw.SetProviders(append([]ProviderConfig(nil), providers...))
			sw.SetActiveProvider(name)
		}
	}
	apply(e.agent)
	if e.workspacePool != nil {
		for _, ws := range e.workspacePool.All() {
			ws.mu.Lock()
			apply(ws.agent)
			ws.mu.Unlock()
		}
	}
}
