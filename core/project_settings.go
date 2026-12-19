package core

import (
	"errors"
	"log/slog"
	"strings"
)

// The reload callback runs under settingsMu, as do explicit preference writes.
func (e *Engine) ReloadProjectPreferences(lang Language, ttsMode string) {
	if e.i18n.Selection() != lang {
		e.i18n.SetLang(lang)
	}
	if e.tts != nil {
		e.tts.SetTTSMode(ttsMode)
	}
}

func parseLanguageSelection(raw string) (Language, bool) {
	target := strings.ToLower(strings.TrimSpace(raw))
	switch target {
	case "cn", "中文":
		return LangChinese, true
	case "繁體", "繁体":
		return LangTraditionalChinese, true
	case "jp", "日本語":
		return LangJapanese, true
	case "español":
		return LangSpanish, true
	case "auto":
		return LangAuto, true
	}
	lang := NormalizeLanguageString(target)
	return lang, lang != LangAuto
}

func (e *Engine) changeLanguage(raw string) (Language, MsgKey) {
	lang, ok := parseLanguageSelection(raw)
	if !ok {
		return LangAuto, MsgLangInvalid
	}
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	if err := e.i18n.saveSelection(lang); err != nil {
		slog.Error("language: save project choice", "project", e.name, "error", err)
		return LangAuto, MsgAgentPreferencesSaveFailed
	}
	return lang, ""
}

func (e *Engine) languageCardAction(args string) *Card {
	if _, failure := e.changeLanguage(args); failure != "" {
		return e.simpleCard(e.i18n.T(MsgCardTitleLanguage), "red", e.i18n.T(failure))
	}
	return e.renderLangCard()
}

func (e *Engine) displaySnapshot() DisplayCfg {
	e.displayMu.RLock()
	defer e.displayMu.RUnlock()
	return e.display
}

func (e *Engine) changeDisplay(mode *string, thinking *bool, thinkingMax, toolMax *int, tool *bool) error {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	next := e.displaySnapshot()
	if mode != nil {
		next.Mode = *mode
		show := *mode == "full"
		thinking, tool = &show, &show
	}
	if thinking != nil {
		next.ThinkingMessages = *thinking
	}
	if tool != nil {
		next.ToolMessages = *tool
	}
	if thinkingMax != nil {
		next.ThinkingMaxLen = *thinkingMax
	}
	if toolMax != nil {
		next.ToolMaxLen = *toolMax
	}
	if save := e.displaySaveFunc; save != nil {
		if err := save(mode, thinking, thinkingMax, toolMax, tool); err != nil {
			slog.Error("display: save project preferences", "project", e.name, "error", err)
			return errors.New(e.i18n.T(MsgAgentPreferencesSaveFailed))
		}
	}
	e.SetDisplayConfig(next)
	return nil
}

func (e *Engine) persistDirectory(interactiveKey, dir string) error {
	if e.projectState == nil {
		return nil
	}
	if !e.multiWorkspace {
		interactiveKey = ""
	} else if interactiveKey == "" {
		return errors.New("missing workspace key")
	}
	return e.projectState.saveDirectory(interactiveKey, dir)
}

func (e *Engine) selectProvider(sw ProviderSwitcher, name string, persist bool) (bool, error) {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	previous := ""
	if current := sw.GetActiveProvider(); current != nil {
		previous = current.Name
	}
	if !sw.SetActiveProvider(name) {
		return false, nil
	}
	if persist && e.providerSaveFunc != nil {
		if err := e.providerSaveFunc(name); err != nil {
			if !sw.SetActiveProvider(previous) {
				slog.Error("provider: unable to restore previous selection", "project", e.name)
			}
			slog.Error("provider: failed to save selection", "project", e.name, "error", err)
			return false, errors.New(e.i18n.T(MsgAgentPreferencesSaveFailed))
		}
	}
	return true, nil
}

func (e *Engine) addProvider(sw ProviderSwitcher, prov ProviderConfig) error {
	if save := e.providerAddSaveFunc; save != nil {
		if err := save(prov); err != nil {
			return err
		}
	}
	sw.SetProviders(append(sw.ListProviders(), prov))
	return nil
}

func (e *Engine) removeProvider(sw ProviderSwitcher, name string, remaining []ProviderConfig) error {
	if save := e.providerRemoveSaveFunc; save != nil {
		if err := save(name); err != nil {
			return err
		}
	}
	sw.SetProviders(remaining)
	return nil
}

func (e *Engine) changeTTSMode(mode string) error {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	if save := e.ttsSaveFunc; save != nil {
		if err := save(mode); err != nil {
			return err
		}
	}
	e.tts.SetTTSMode(mode)
	return nil
}
