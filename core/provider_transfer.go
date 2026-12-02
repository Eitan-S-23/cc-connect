package core

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

const ProviderBundleFileName = "cc-connect-providers.json"

var providerSubcommands = []string{
	"list", "add", "remove", "switch", "current", "clear", "reset", "none", "export", "import",
}

type ProviderImportResult struct {
	Added              []string
	SkippedName        []string
	SkippedCredentials []string
	Providers          []ProviderConfig
}

func (e *Engine) SetProviderTransferFuncs(export func() ([]byte, int, error), importProviders func([][]byte) (*ProviderImportResult, error)) {
	e.providerExportFunc = export
	e.providerImportFunc = importProviders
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

func (e *Engine) cmdProviderImport(p Platform, msg *Message) {
	files := providerTransferFiles(msg)
	if len(files) == 0 {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderImportUsage))
		return
	}
	if e.providerImportFunc == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderTransferUnavailable))
		return
	}
	if _, ok := e.agent.(ProviderSwitcher); !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderNotSupported))
		return
	}
	// Serialize commit + runtime publication: simultaneous forwards must not
	// publish an older snapshot after a more recent import has completed.
	e.providerTransferMu.Lock()
	result, err := e.providerImportFunc(files)
	if err == nil && result != nil {
		e.publishImportedProviders(result.Providers)
	}
	e.providerTransferMu.Unlock()
	if err != nil || result == nil {
		// Do not echo parser, filesystem, or platform errors containing secrets.
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderImportFailed))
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
