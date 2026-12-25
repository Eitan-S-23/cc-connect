package core

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const providerManageFormTTL = providerFormTTL

var (
	// ErrProviderManageStale indicates a persistence callback rejected a stale
	// snapshot/preview revision under config CAS.
	ErrProviderManageStale = errors.New("provider manage revision mismatch")

	// ErrProviderManageUnsupportedOverride indicates the target provider uses an
	// environment or cloud override that cannot safely apply a URL/Key edit.
	ErrProviderManageUnsupportedOverride = errors.New("provider manage unsupported env override")
)

// ProviderManageItem is a secret-free description of one effective provider
// configured for a project.
type ProviderManageItem struct {
	Name          string
	BaseURL       string
	Model         string
	HasAPIKey     bool
	Active        bool
	Shared        bool
	LocalOverride bool
	OtherProjects []string
}

// ProviderManageSnapshot describes a project's effective providers without secrets.
// Revision is an opaque server-side CAS digest kept in memory only and never rendered
// in cards or logs.
type ProviderManageSnapshot struct {
	ProjectName    string
	AgentType      string
	ActiveProvider string
	Revision       string
	Items          []ProviderManageItem
}

// ProviderEditRequest updates an existing provider's BaseURL and optionally APIKey.
// Leaving APIKey empty preserves the existing key. ExpectedRevision is validated
// atomically against the current config revision before saving.
type ProviderEditRequest struct {
	Name             string
	BaseURL          string
	APIKey           string
	ExpectedRevision string
}

// ProviderManageResult reports an atomically persisted edit or batch delete
// together with the resolved effective providers ready for runtime publication.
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

type providerManageCallbacks struct {
	inspect     func() (*ProviderManageSnapshot, error)
	edit        func(ProviderEditRequest) (*ProviderManageResult, error)
	deleteBatch func(names []string, expectedRevision string) (*ProviderManageResult, error)
}

type providerManageStep string

const (
	providerManageStepEditSelect    providerManageStep = "edit-select"
	providerManageStepEditForm      providerManageStep = "edit-form"
	providerManageStepDeleteSelect  providerManageStep = "delete-select"
	providerManageStepDeleteConfirm providerManageStep = "delete-confirm"
)

type providerManageFormState struct {
	id       string
	expires  time.Time
	step     providerManageStep
	snapshot *ProviderManageSnapshot
	options  map[string]string // option token ("0", "1", ...) -> provider Name
	target   string            // selected provider Name for edit-form
	selected []string          // selected provider Names for delete-confirm
	syncID   string
	syncKey  string // memory only; cleared on confirmation, cancellation or expiry
	push     *providerPushForm
}

// SetProviderManageFuncs registers project-scoped persistence callbacks used by
// /provider manage (inspect snapshot, atomic CAS edit, atomic CAS batch delete).
func (e *Engine) SetProviderManageFuncs(
	inspect func() (*ProviderManageSnapshot, error),
	edit func(ProviderEditRequest) (*ProviderManageResult, error),
	deleteBatch func(names []string, expectedRevision string) (*ProviderManageResult, error),
) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	if inspect == nil && edit == nil && deleteBatch == nil {
		e.providerManage = nil
		return
	}
	e.providerManage = &providerManageCallbacks{
		inspect:     inspect,
		edit:        edit,
		deleteBatch: deleteBatch,
	}
}

// isProviderManageCommand reports whether content targets /provider manage.
// Used by IsNativeFormCommand so form submissions never fall through to agent prompts.
func isProviderManageCommand(content string) bool {
	args := strings.Fields(content)
	if len(args) < 2 || !strings.HasPrefix(args[0], "/") {
		return false
	}
	if matchPrefix(strings.ToLower(strings.TrimPrefix(args[0], "/")), builtinCommands) != "provider" {
		return false
	}
	sub := strings.ToLower(args[1])
	return sub == "manage" || matchSubCommand(sub, providerSubcommands) == "manage"
}

func isProviderManageStaleError(err error) bool {
	return errors.Is(err, ErrProviderManageStale) ||
		(err != nil && strings.Contains(err.Error(), "provider manage revision mismatch"))
}

func isProviderManageUnsupportedOverrideError(err error) bool {
	return errors.Is(err, ErrProviderManageUnsupportedOverride) ||
		(err != nil && strings.Contains(err.Error(), "provider manage unsupported env override"))
}

func (e *Engine) providerManageT(key MsgKey) string {
	if s := e.i18n.T(key); s != string(key) {
		return s
	}
	if m, ok := providerManageMessages[key]; ok {
		lang := e.i18n.CurrentLang()
		if s, ok := m[lang]; ok && s != "" {
			return s
		}
		if lang == LangTraditionalChinese {
			if s, ok := m[LangChinese]; ok && s != "" {
				return s
			}
		}
		if s := m[LangEnglish]; s != "" {
			return s
		}
	}
	return string(key)
}

func (e *Engine) providerManageTf(key MsgKey, args ...any) string {
	return fmt.Sprintf(e.providerManageT(key), args...)
}

func (e *Engine) isProviderCommandDisabledFor(userID string) bool {
	e.userRolesMu.RLock()
	disabled := e.disabledCmds
	urm := e.userRoles
	e.userRolesMu.RUnlock()
	if urm != nil {
		if role := urm.ResolveRole(userID); role != nil {
			disabled = role.DisabledCmds
		}
	}
	return disabled["provider"]
}

func (e *Engine) providerManageCallbacksSnapshot() *providerManageCallbacks {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	return e.providerManage
}

func (e *Engine) cmdProviderManage(p Platform, msg *Message, args []string) {
	if msg == nil || msg.UserID == "" || msg.SessionKey == "" {
		if msg != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/provider"))
		}
		return
	}
	if e.isProviderCommandDisabledFor(msg.UserID) {
		e.reply(p, msg.ReplyCtx, fmt.Sprintf(e.i18n.T(MsgCommandDisabled), "/provider"))
		return
	}
	if !e.isAdmin(msg.UserID) {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/provider"))
		return
	}
	if _, ok := e.agent.(ProviderSwitcher); !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderNotSupported))
		return
	}
	if forms, ok := p.(CardFormSender); !ok || !forms.SupportsCardForms() {
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageUnsupported))
		return
	}
	cb := e.providerManageCallbacksSnapshot()
	if cb == nil || cb.inspect == nil || cb.edit == nil || cb.deleteBatch == nil {
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageUnavailable))
		return
	}

	platformName := msg.Platform
	if platformName == "" && p != nil {
		platformName = p.Name()
	}
	scope := providerImportScope{platform: platformName, session: msg.SessionKey, user: msg.UserID}

	action := ""
	if len(args) > 0 {
		action = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch action {
	case "push", "push-force":
		e.openPush(p, msg, scope, action, "")
	case "push-next", "push-prev", "push-all", "push-clear", "push-preview", "push-back", "push-confirm", "push-page", "push-node":
		e.advancePush(p, msg, scope, action)
	case "":
		e.openProviderManageMenu(p, msg, cb)
	case "edit":
		e.openProviderManageEditSelect(p, msg, scope, cb)
	case "edit-select":
		e.submitProviderManageEditSelect(p, msg, scope, cb)
	case "edit-submit":
		e.submitProviderManageEditSave(p, msg, scope, cb)
	case "sync-confirm":
		e.confirmProviderSync(p, msg, scope)
	case "sync-preview", "sync-status":
		e.showProviderSync(p, msg, scope, args)
	case "delete":
		e.openProviderManageDeleteSelect(p, msg, scope, cb)
	case "delete-preview":
		e.submitProviderManageDeletePreview(p, msg, scope, cb)
	case "delete-confirm":
		e.submitProviderManageDeleteConfirm(p, msg, scope, cb)
	case "cancel":
		e.submitProviderManageCancel(p, msg, scope)
	default:
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageExpired))
	}
}

func (e *Engine) openProviderManageMenu(p Platform, msg *Message, cb *providerManageCallbacks) {
	snap, err := cb.inspect()
	if err != nil {
		slog.Error("provider manage: failed to inspect providers", "project", e.name)
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageLoadFailed))
		return
	}
	if snap == nil || len(snap.Items) == 0 {
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageEmpty))
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, e.renderProviderManageMenu(snap))
}

func (e *Engine) openProviderManageEditSelect(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	snap, err := cb.inspect()
	if err != nil {
		slog.Error("provider manage: failed to inspect providers", "project", e.name)
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageLoadFailed))
		return
	}
	if snap == nil || len(snap.Items) == 0 {
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageEmpty))
		return
	}

	options, optMap, defaultTok := e.buildProviderSelectOptions(snap)
	state := providerManageFormState{
		id:       rand.Text(),
		expires:  time.Now().Add(providerManageFormTTL),
		step:     providerManageStepEditSelect,
		snapshot: snap,
		options:  optMap,
	}
	e.storeProviderManageState(scope, state)
	e.replyWithCard(p, msg.ReplyCtx, e.renderProviderManageEditSelectForm(state.id, options, defaultTok))
}

func (e *Engine) submitProviderManageEditSelect(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	e.providerTransferMu.Lock()
	state, ok := e.validateProviderManageStateLocked(scope, msg.Form, providerManageStepEditSelect)
	if !ok {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageExpired))
		return
	}
	tok := strings.TrimSpace(msg.Form.Values["provider"])
	targetName, exists := state.options[tok]
	if !exists || targetName == "" {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageProviderRequired))
		return
	}

	freshSnap, err := cb.inspect()
	if err != nil {
		e.providerTransferMu.Unlock()
		slog.Error("provider manage: failed to refresh providers before edit", "project", e.name)
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageLoadFailed))
		return
	}
	item, found := findProviderManageItem(freshSnap, targetName)
	if !found {
		delete(e.providerManageForms, scope)
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageStaleSnapshot))
		return
	}

	nextState := providerManageFormState{
		id:       rand.Text(),
		expires:  time.Now().Add(providerManageFormTTL),
		step:     providerManageStepEditForm,
		snapshot: freshSnap,
		target:   item.Name,
	}
	e.providerManageForms[scope] = nextState
	e.providerTransferMu.Unlock()

	e.replyWithCard(p, msg.ReplyCtx, e.renderProviderManageEditForm(nextState.id, freshSnap, item))
}

func (e *Engine) submitProviderManageEditSave(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	if msg.Form != nil && (msg.Form.Values["sync"] == "all" || msg.Form.Values["sync"] == "pick") {
		e.previewProviderSync(p, msg, scope)
		return
	}
	if msg.Form != nil && msg.Form.Values["sync"] != "" && msg.Form.Values["sync"] != "local" {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNativeFormInvalid))
		return
	}
	req, result, reconnected, errKey := e.applyProviderManageEdit(scope, msg.Form, cb)
	if errKey != "" {
		e.reply(p, msg.ReplyCtx, e.providerManageT(errKey))
		return
	}

	var lines []string
	lines = append(lines, e.providerManageTf(MsgProviderManageEditSaved, result.EditedName))
	if req.APIKey == "" {
		lines = append(lines, e.providerManageT(MsgProviderManageEditKeyKept))
	} else {
		lines = append(lines, e.providerManageT(MsgProviderManageEditKeyUpdated))
	}
	if result.CreatedLocalOverride {
		lines = append(lines, e.providerManageT(MsgProviderManageEditOverrideNotice))
	}
	if reconnected {
		lines = append(lines, e.providerManageT(MsgProviderManageEditReconnectNotice))
	}

	card := e.providerFormMenu(msg.SessionKey)
	card.Elements = append([]CardElement{CardMarkdown{Content: strings.Join(lines, "\n")}}, card.Elements...)
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func (e *Engine) applyProviderManageEdit(scope providerImportScope, form *CardFormSubmission, cb *providerManageCallbacks) (ProviderEditRequest, *ProviderManageResult, bool, MsgKey) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()

	state, ok := e.validateProviderManageStateLocked(scope, form, providerManageStepEditForm)
	if !ok || state.target == "" {
		return ProviderEditRequest{}, nil, false, MsgProviderManageExpired
	}

	baseURL, apiKey, valKey := validateProviderManageEdit(form.Values)
	if valKey != "" {
		return ProviderEditRequest{}, nil, false, valKey
	}

	expectedRev := ""
	if state.snapshot != nil {
		expectedRev = state.snapshot.Revision
	}
	req := ProviderEditRequest{
		Name:             state.target,
		BaseURL:          baseURL,
		APIKey:           apiKey,
		ExpectedRevision: expectedRev,
	}
	if cb == nil || cb.edit == nil {
		return ProviderEditRequest{}, nil, false, MsgProviderManageSaveFailed
	}

	result, err := cb.edit(req)
	if err != nil || result == nil {
		// Config/parser errors can include credentials from config; never log err or req.APIKey.
		if isProviderManageStaleError(err) {
			delete(e.providerManageForms, scope)
			slog.Info("provider manage: rejected stale edit revision", "project", e.name, "provider", state.target)
			return ProviderEditRequest{}, nil, false, MsgProviderManageStaleSnapshot
		}
		if isProviderManageUnsupportedOverrideError(err) {
			slog.Warn("provider manage: rejected unsupported env override", "project", e.name, "provider", state.target)
			return ProviderEditRequest{}, nil, false, MsgProviderManageUnsupportedOverride
		}
		slog.Error("provider manage: failed to persist provider edit", "project", e.name, "provider", state.target)
		return ProviderEditRequest{}, nil, false, MsgProviderManageSaveFailed
	}

	edited := result.EditedName
	if edited == "" {
		edited = state.target
		result.EditedName = edited
	}
	reconnected := e.publishManagedProviders(result, []string{edited})
	delete(e.providerManageForms, scope)
	return req, result, reconnected, ""
}

func (e *Engine) openProviderManageDeleteSelect(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	snap, err := cb.inspect()
	if err != nil {
		slog.Error("provider manage: failed to inspect providers", "project", e.name)
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageLoadFailed))
		return
	}
	if snap == nil || len(snap.Items) == 0 {
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageEmpty))
		return
	}

	options, optMap, _ := e.buildProviderSelectOptions(snap)
	state := providerManageFormState{
		id:       rand.Text(),
		expires:  time.Now().Add(providerManageFormTTL),
		step:     providerManageStepDeleteSelect,
		snapshot: snap,
		options:  optMap,
	}
	e.storeProviderManageState(scope, state)
	e.replyWithCard(p, msg.ReplyCtx, e.renderProviderManageDeleteSelectForm(state.id, options))
}

func (e *Engine) submitProviderManageDeletePreview(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	e.providerTransferMu.Lock()
	state, ok := e.validateProviderManageStateLocked(scope, msg.Form, providerManageStepDeleteSelect)
	if !ok {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageExpired))
		return
	}

	selectedNames, valid := parseProviderMultiSelection(msg.Form.Values["providers"], state.options)
	if !valid || len(selectedNames) == 0 {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageDeleteSelectionRequired))
		return
	}

	freshSnap, err := cb.inspect()
	if err != nil {
		e.providerTransferMu.Unlock()
		slog.Error("provider manage: failed to refresh providers before delete preview", "project", e.name)
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageLoadFailed))
		return
	}
	selectedItems, remainingItems, allFound := partitionProviderManageItems(freshSnap, selectedNames)
	if !allFound || len(selectedItems) == 0 {
		delete(e.providerManageForms, scope)
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageStaleSnapshot))
		return
	}

	nextState := providerManageFormState{
		id:       rand.Text(),
		expires:  time.Now().Add(providerManageFormTTL),
		step:     providerManageStepDeleteConfirm,
		snapshot: freshSnap,
		selected: selectedNames,
	}
	e.providerManageForms[scope] = nextState
	e.providerTransferMu.Unlock()

	e.replyWithCard(p, msg.ReplyCtx, e.renderProviderManageDeleteConfirmForm(nextState.id, freshSnap, selectedItems, remainingItems))
}

func (e *Engine) submitProviderManageDeleteConfirm(p Platform, msg *Message, scope providerImportScope, cb *providerManageCallbacks) {
	result, errKey := e.applyProviderManageDelete(scope, msg.Form, cb)
	if errKey != "" {
		e.reply(p, msg.ReplyCtx, e.providerManageT(errKey))
		return
	}

	var lines []string
	lines = append(lines, e.providerManageTf(MsgProviderManageDeleteDone, len(result.Deleted), strings.Join(result.Deleted, ", ")))
	if len(result.UnlinkedShared) > 0 {
		lines = append(lines, e.providerManageTf(MsgProviderManageDeleteUnlinkedSummary, strings.Join(result.UnlinkedShared, ", ")))
	}
	if result.ActiveChanged {
		if result.ActiveProvider != "" {
			lines = append(lines, e.providerManageTf(MsgProviderManageDeleteActiveSwitched, result.ActiveProvider))
		} else {
			lines = append(lines, e.providerManageT(MsgProviderManageDeleteActiveCleared))
		}
	}

	card := e.providerFormMenu(msg.SessionKey)
	card.Elements = append([]CardElement{CardMarkdown{Content: strings.Join(lines, "\n")}}, card.Elements...)
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func (e *Engine) applyProviderManageDelete(scope providerImportScope, form *CardFormSubmission, cb *providerManageCallbacks) (*ProviderManageResult, MsgKey) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()

	state, ok := e.validateProviderManageStateLocked(scope, form, providerManageStepDeleteConfirm)
	if !ok || len(state.selected) == 0 {
		return nil, MsgProviderManageExpired
	}
	if cb == nil || cb.deleteBatch == nil {
		return nil, MsgProviderManageSaveFailed
	}

	targets := append([]string(nil), state.selected...)
	expectedRev := ""
	if state.snapshot != nil {
		expectedRev = state.snapshot.Revision
	}
	result, err := cb.deleteBatch(targets, expectedRev)
	if err != nil || result == nil {
		// Config/parser errors can include credentials from config; never log err.
		if isProviderManageStaleError(err) {
			delete(e.providerManageForms, scope)
			slog.Info("provider manage: rejected stale batch delete revision", "project", e.name, "count", len(targets))
			return nil, MsgProviderManageStaleSnapshot
		}
		slog.Error("provider manage: failed to persist batch delete", "project", e.name, "count", len(targets))
		return nil, MsgProviderManageSaveFailed
	}

	affected := result.Deleted
	if len(affected) == 0 {
		affected = targets
		result.Deleted = targets
	}
	e.publishManagedProviders(result, affected)
	delete(e.providerManageForms, scope)
	return result, ""
}

func (e *Engine) submitProviderManageCancel(p Platform, msg *Message, scope providerImportScope) {
	e.providerTransferMu.Lock()
	state, ok := e.providerManageForms[scope]
	if !ok || msg.Form == nil || msg.Form.ID == "" || msg.Form.ID != state.id || time.Now().After(state.expires) {
		e.providerTransferMu.Unlock()
		e.reply(p, msg.ReplyCtx, e.providerManageT(MsgProviderManageExpired))
		return
	}
	delete(e.providerManageForms, scope)
	e.providerTransferMu.Unlock()

	e.replyWithCard(p, msg.ReplyCtx, e.providerFormMenu(msg.SessionKey))
}

func (e *Engine) storeProviderManageState(scope providerImportScope, state providerManageFormState) {
	e.providerTransferMu.Lock()
	defer e.providerTransferMu.Unlock()
	if e.providerManageForms == nil {
		e.providerManageForms = make(map[providerImportScope]providerManageFormState)
	}
	now := time.Now()
	for k, existing := range e.providerManageForms {
		if now.After(existing.expires) {
			delete(e.providerManageForms, k)
		}
	}
	e.providerManageForms[scope] = state
}

func (e *Engine) validateProviderManageStateLocked(scope providerImportScope, form *CardFormSubmission, expectedStep providerManageStep) (providerManageFormState, bool) {
	state, ok := e.providerManageForms[scope]
	if !ok || form == nil || form.ID == "" || form.ID != state.id || time.Now().After(state.expires) {
		return providerManageFormState{}, false
	}
	if expectedStep != "" && state.step != expectedStep {
		return providerManageFormState{}, false
	}
	return state, true
}

func validateProviderManageEdit(values map[string]string) (string, string, MsgKey) {
	baseURL := strings.TrimSpace(values["base_url"])
	apiKey := strings.TrimSpace(values["api_key"])

	parsed, err := url.Parse(baseURL)
	if err != nil || baseURL == "" || len(baseURL) > 1000 || parsed == nil ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		strings.ContainsFunc(baseURL, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", "", MsgProviderFormURLInvalid
	}
	if apiKey != "" {
		if len(apiKey) > 1000 || strings.ContainsFunc(apiKey, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return "", "", MsgProviderFormKeyInvalid
		}
	}
	return baseURL, apiKey, ""
}

func parseProviderMultiSelection(raw string, optMap map[string]string) ([]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		name, ok := optMap[tok]
		if !ok || name == "" {
			return nil, false
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, len(out) > 0
}

func findProviderManageItem(snap *ProviderManageSnapshot, name string) (ProviderManageItem, bool) {
	if snap == nil {
		return ProviderManageItem{}, false
	}
	for _, item := range snap.Items {
		if item.Name == name {
			return item, true
		}
	}
	return ProviderManageItem{}, false
}

func partitionProviderManageItems(snap *ProviderManageSnapshot, selectedNames []string) ([]ProviderManageItem, []ProviderManageItem, bool) {
	if snap == nil {
		return nil, nil, false
	}
	byName := make(map[string]ProviderManageItem, len(snap.Items))
	for _, item := range snap.Items {
		byName[item.Name] = item
	}
	selectedSet := make(map[string]bool, len(selectedNames))
	selected := make([]ProviderManageItem, 0, len(selectedNames))
	for _, name := range selectedNames {
		item, ok := byName[name]
		if !ok {
			return nil, nil, false
		}
		selectedSet[name] = true
		selected = append(selected, item)
	}
	var remaining []ProviderManageItem
	for _, item := range snap.Items {
		if !selectedSet[item.Name] {
			remaining = append(remaining, item)
		}
	}
	return selected, remaining, true
}

func (e *Engine) buildProviderSelectOptions(snap *ProviderManageSnapshot) ([]CardSelectOption, map[string]string, string) {
	options := make([]CardSelectOption, 0, len(snap.Items))
	optMap := make(map[string]string, len(snap.Items))
	defaultTok := ""
	liveActive := e.currentActiveProviderName(snap)

	for i, item := range snap.Items {
		tok := strconv.Itoa(i)
		optMap[tok] = item.Name
		if item.Name == liveActive {
			defaultTok = tok
		} else if defaultTok == "" {
			defaultTok = tok
		}
		options = append(options, CardSelectOption{
			Text:  e.formatProviderManageOptionLabel(item, liveActive),
			Value: tok,
		})
	}
	return options, optMap, defaultTok
}

func (e *Engine) currentActiveProviderName(snap *ProviderManageSnapshot) string {
	if sw, ok := e.agent.(ProviderSwitcher); ok {
		if active := sw.GetActiveProvider(); active != nil && active.Name != "" {
			return active.Name
		}
	}
	if snap != nil {
		return snap.ActiveProvider
	}
	return ""
}

func (e *Engine) isProviderInUse(name string, snap *ProviderManageSnapshot) bool {
	if name == "" {
		return false
	}
	if e.currentActiveProviderName(snap) == name {
		return true
	}
	if e.workspacePool != nil {
		for _, ws := range e.workspacePool.All() {
			ws.mu.Lock()
			ag := ws.agent
			ws.mu.Unlock()
			if sw, ok := ag.(ProviderSwitcher); ok {
				if active := sw.GetActiveProvider(); active != nil && active.Name == name {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) formatProviderManageOptionLabel(item ProviderManageItem, activeName string) string {
	var tags []string
	if item.Active || (activeName != "" && item.Name == activeName) {
		tags = append(tags, e.providerManageT(MsgProviderManageTagActive))
	}
	switch {
	case item.Shared:
		tags = append(tags, e.providerManageT(MsgProviderManageTagShared))
	case item.LocalOverride:
		tags = append(tags, e.providerManageT(MsgProviderManageTagOverride))
	default:
		tags = append(tags, e.providerManageT(MsgProviderManageTagLocal))
	}
	label := item.Name
	if len(tags) > 0 {
		label += " [" + strings.Join(tags, ", ") + "]"
	}
	if host := providerURLHostSummary(item.BaseURL); host != "" {
		label += " — " + host
	}
	return label
}

func providerURLHostSummary(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	return parsed.Host
}

func (e *Engine) renderProviderManageMenu(snap *ProviderManageSnapshot) *Card {
	activeName := e.currentActiveProviderName(snap)
	if activeName == "" {
		activeName = "-"
	}
	return NewCard().
		Title(e.providerManageT(MsgProviderManageMenuTitle), "indigo").
		Markdown(e.providerManageT(MsgProviderManageMenuHint)).
		Markdown(e.providerManageTf(MsgProviderManageMenuSummary, len(snap.Items), activeName)).
		ButtonsEqual(
			PrimaryBtn(e.providerManageT(MsgProviderManageEditButton), "cmd:/provider manage edit"),
			DangerBtn(e.providerManageT(MsgProviderManageDeleteButton), "cmd:/provider manage delete"),
		).
		Buttons(
			DefaultBtn(e.providerManageT(MsgProviderManageBackButton), "cmd:/provider"),
		).
		Build()
}

func (e *Engine) renderProviderManageEditSelectForm(id string, options []CardSelectOption, defaultTok string) *Card {
	return NewCard().
		Title(e.providerManageT(MsgProviderManageEditSelectTitle), "indigo").
		Markdown(e.providerManageT(MsgProviderManageEditSelectHint)).
		Form(CardForm{
			ID:           id,
			StackButtons: true,
			Fields: []CardFormField{
				{
					Name:         "provider",
					Label:        e.providerManageT(MsgProviderManageProviderLabel),
					Placeholder:  e.providerManageT(MsgProviderManageProviderPlaceholder),
					DefaultValue: defaultTok,
					Required:     true,
					Options:      options,
				},
			},
			Submit: PrimaryBtn(e.providerManageT(MsgProviderManageContinueButton), "cmd:/provider manage edit-select"),
			Cancel: DefaultBtn(e.providerManageT(MsgProviderManageCancelButton), "cmd:/provider manage cancel"),
		}).
		Build()
}

func (e *Engine) renderProviderManageEditForm(id string, snap *ProviderManageSnapshot, item ProviderManageItem) *Card {
	cb := NewCard().
		Title(e.providerManageTf(MsgProviderManageEditFormTitle, item.Name), "indigo").
		Markdown(e.providerManageT(MsgProviderManageEditFormHint))

	if item.HasAPIKey {
		cb.Markdown(e.providerManageT(MsgProviderManageEditKeyStatusSet))
	} else {
		cb.Markdown(e.providerManageT(MsgProviderManageEditKeyStatusUnset))
	}

	if item.Active || e.isProviderInUse(item.Name, snap) {
		cb.Markdown(e.providerManageT(MsgProviderManageEditActiveWarn))
	}

	if item.Shared {
		cb.Markdown(e.providerManageT(MsgProviderManageEditSharedScope))
		if len(item.OtherProjects) > 0 {
			cb.Markdown(e.providerManageTf(MsgProviderManageEditSharedOthers, strings.Join(item.OtherProjects, ", ")))
		}
	}
	cb.Markdown(e.i18n.T("provider_sync_help"))

	return cb.Form(CardForm{
		ID:           id,
		StackButtons: true,
		Fields: []CardFormField{
			{
				Name:         "base_url",
				Label:        e.i18n.T(MsgProviderFormURL),
				Placeholder:  "https://api.example.com/v1",
				DefaultValue: item.BaseURL,
				Required:     true,
				MaxLength:    1000,
			},
			{
				Name:         "api_key",
				Label:        e.i18n.T(MsgProviderFormKey),
				Placeholder:  e.providerManageT(MsgProviderManageEditKeyPlaceholder),
				DefaultValue: "", // Never prefill or echo secret API keys.
				Required:     false,
				Secret:       true,
				MaxLength:    1000,
			},
			{
				Name: "sync", Label: e.i18n.T("provider_sync_scope"), DefaultValue: "local",
				Options: []CardSelectOption{
					{Text: e.i18n.T("provider_sync_local"), Value: "local"},
					{Text: e.i18n.T("provider_sync_all"), Value: "all"},
					{Text: e.i18n.T("provider_push_pick"), Value: "pick"},
				},
			},
		},
		Submit: PrimaryBtn(e.providerManageT(MsgProviderManageSaveButton), "cmd:/provider manage edit-submit"),
		Cancel: DefaultBtn(e.providerManageT(MsgProviderManageCancelButton), "cmd:/provider manage cancel"),
	}).Build()
}

func (e *Engine) renderProviderManageDeleteSelectForm(id string, options []CardSelectOption) *Card {
	return NewCard().
		Title(e.providerManageT(MsgProviderManageDeleteSelectTitle), "red").
		Markdown(e.providerManageT(MsgProviderManageDeleteSelectHint)).
		Form(CardForm{
			ID:           id,
			StackButtons: true,
			Fields: []CardFormField{
				{
					Name:        "providers",
					Label:       e.providerManageT(MsgProviderManageDeleteFieldLabel),
					Placeholder: e.providerManageT(MsgProviderManageDeleteFieldPlaceholder),
					Required:    true,
					Options:     options,
					Multi:       true,
				},
			},
			Submit: PrimaryBtn(e.providerManageT(MsgProviderManagePreviewButton), "cmd:/provider manage delete-preview"),
			Cancel: DefaultBtn(e.providerManageT(MsgProviderManageCancelButton), "cmd:/provider manage cancel"),
		}).
		Build()
}

func (e *Engine) renderProviderManageDeleteConfirmForm(id string, snap *ProviderManageSnapshot, selected []ProviderManageItem, remaining []ProviderManageItem) *Card {
	activeName := e.currentActiveProviderName(snap)
	var listLines []string
	var sharedNames []string
	var localNames []string
	otherProjectSet := make(map[string]bool)
	var activeHits []string

	for _, item := range selected {
		listLines = append(listLines, "- "+e.formatProviderManageOptionLabel(item, activeName))
		if item.Active || (activeName != "" && item.Name == activeName) || e.isProviderInUse(item.Name, snap) {
			activeHits = append(activeHits, item.Name)
		}
		if item.Shared {
			sharedNames = append(sharedNames, item.Name)
			for _, other := range item.OtherProjects {
				otherProjectSet[other] = true
			}
		} else {
			localNames = append(localNames, item.Name)
		}
	}

	cb := NewCard().
		Title(e.providerManageT(MsgProviderManageDeleteConfirmTitle), "red").
		Markdown(e.providerManageTf(MsgProviderManageDeleteConfirmSummary, len(selected)) + "\n" + strings.Join(listLines, "\n"))

	if len(activeHits) > 0 {
		activeLabel := strings.Join(activeHits, ", ")
		if len(remaining) > 0 {
			cb.Markdown(e.providerManageTf(MsgProviderManageDeleteActiveWarn, activeLabel, remaining[0].Name))
		} else {
			cb.Markdown(e.providerManageTf(MsgProviderManageDeleteActiveClearWarn, activeLabel))
		}
	}
	if len(sharedNames) > 0 {
		cb.Markdown(e.providerManageTf(MsgProviderManageDeleteSharedNote, strings.Join(sharedNames, ", ")))
		if len(otherProjectSet) > 0 {
			others := make([]string, 0, len(otherProjectSet))
			for name := range otherProjectSet {
				others = append(others, name)
			}
			sort.Strings(others)
			cb.Markdown(e.providerManageTf(MsgProviderManageEditSharedOthers, strings.Join(others, ", ")))
		}
	}
	if len(localNames) > 0 {
		cb.Markdown(e.providerManageTf(MsgProviderManageDeleteLocalNote, strings.Join(localNames, ", ")))
	}

	return cb.Form(CardForm{
		ID:           id,
		StackButtons: true,
		Submit:       DangerBtn(e.providerManageT(MsgProviderManageDeleteConfirmButton), "cmd:/provider manage delete-confirm"),
		Cancel:       DefaultBtn(e.providerManageT(MsgProviderManageCancelButton), "cmd:/provider manage cancel"),
	}).Build()
}

type providerManageScopeState struct {
	agent         Agent
	oldActive     string
	workspaceDir  string
	sessions      *SessionManager
	agentAffected bool
	agentGone     bool
}

type providerManageRetireIndex struct {
	affectedSessions        map[*Session]bool
	unaffectedSessions      map[*Session]bool
	affectedInteractiveKeys map[string]bool
	unaffectedInteractive   map[string]bool
	affectedAgentSIDs       map[string]bool
	unaffectedAgentSIDs     map[string]bool
	affectedUserKeys        map[string]bool
	unaffectedUserKeys      map[string]bool
	knownAgentAffected      map[Agent]bool
	knownWorkspaceAffected  map[string]bool
	primaryAgentAffected    bool
}

func (idx *providerManageRetireIndex) shouldCancelAutoRetry(key string, r *autoRetryRun) bool {
	if r == nil {
		return false
	}
	if idx.affectedInteractiveKeys[key] {
		return true
	}
	if idx.unaffectedInteractive[key] {
		return false
	}
	r.mu.Lock()
	tid := r.threadID
	r.mu.Unlock()
	if tid != "" {
		if idx.affectedAgentSIDs[tid] {
			return true
		}
		if idx.unaffectedAgentSIDs[tid] {
			return false
		}
	}
	if r.userKey != "" && idx.affectedUserKeys[r.userKey] && !idx.unaffectedUserKeys[r.userKey] {
		return true
	}
	return false
}

func (idx *providerManageRetireIndex) shouldCleanupInteractive(key string, state *interactiveState) bool {
	if state == nil {
		return false
	}
	state.mu.Lock()
	stBusy := state.busySession
	stAgent := state.agent
	stWsDir := state.workspaceDir
	stAS := state.agentSession
	state.mu.Unlock()

	if stBusy != nil {
		if idx.affectedSessions[stBusy] {
			return true
		}
		if idx.unaffectedSessions[stBusy] {
			return false
		}
	}
	if idx.affectedInteractiveKeys[key] {
		return true
	}
	if idx.unaffectedInteractive[key] {
		return false
	}
	if stAS != nil {
		if sid := stAS.CurrentSessionID(); sid != "" {
			if idx.affectedAgentSIDs[sid] {
				return true
			}
			if idx.unaffectedAgentSIDs[sid] {
				return false
			}
		}
	}
	if stAgent != nil {
		if affected, known := idx.knownAgentAffected[stAgent]; known {
			return affected
		}
	}
	if stWsDir != "" {
		if affected, known := idx.knownWorkspaceAffected[stWsDir]; known {
			return affected
		}
		if norm := normalizeWorkspacePath(stWsDir); norm != stWsDir {
			if affected, known := idx.knownWorkspaceAffected[norm]; known {
				return affected
			}
		}
	}
	for wsDir, affected := range idx.knownWorkspaceAffected {
		if wsDir != "" && strings.HasPrefix(key, wsDir+":") {
			return affected
		}
	}
	return idx.primaryAgentAffected
}

// publishManagedProviders refreshes runtime providers across the primary agent and
// all workspaces after atomic config persistence succeeds. Only sessions, live
// interactive processes, and auto-retry runs actually using an edited or deleted
// provider are retired/reset; unrelated workspaces and providers continue undisturbed.
// Local conversation history is always preserved. Implementations of
// ThreadProviderSwitcher keep the backend thread whenever they can validate it
// against the updated provider snapshot; all other adapters clear the thread ID.
func (e *Engine) publishManagedProviders(result *ProviderManageResult, affected []string) bool {
	names := make(map[string]bool, len(result.Providers))
	for _, provider := range result.Providers {
		names[provider.Name] = true
	}
	affectedSet := make(map[string]bool, len(affected))
	for _, name := range affected {
		if name != "" {
			affectedSet[name] = true
		}
	}

	fallback := ""
	if result.ActiveProvider != "" && names[result.ActiveProvider] {
		fallback = result.ActiveProvider
	} else if len(result.Providers) > 0 {
		fallback = result.Providers[0].Name
	}

	idx := &providerManageRetireIndex{
		affectedSessions:        make(map[*Session]bool),
		unaffectedSessions:      make(map[*Session]bool),
		affectedInteractiveKeys: make(map[string]bool),
		unaffectedInteractive:   make(map[string]bool),
		affectedAgentSIDs:       make(map[string]bool),
		unaffectedAgentSIDs:     make(map[string]bool),
		affectedUserKeys:        make(map[string]bool),
		unaffectedUserKeys:      make(map[string]bool),
		knownAgentAffected:      make(map[Agent]bool),
		knownWorkspaceAffected:  make(map[string]bool),
	}

	var scopes []providerManageScopeState
	applyAgent := func(workspaceDir string, agent Agent, sessions *SessionManager) {
		oldActiveName := ""
		agentAffected := false
		agentGone := false
		if sw, ok := agent.(ProviderSwitcher); ok {
			if active := sw.GetActiveProvider(); active != nil {
				oldActiveName = active.Name
			}
			selected := ""
			if oldActiveName != "" {
				if names[oldActiveName] {
					selected = oldActiveName
				} else {
					selected = fallback
					agentGone = true
					agentAffected = true
				}
				if affectedSet[oldActiveName] {
					agentAffected = true
				}
			}
			sw.SetProviders(append([]ProviderConfig(nil), result.Providers...))
			sw.SetActiveProvider(selected)
		}
		if agent != nil {
			idx.knownAgentAffected[agent] = agentAffected
		}
		if workspaceDir == "" {
			idx.primaryAgentAffected = agentAffected
		} else {
			idx.knownWorkspaceAffected[workspaceDir] = agentAffected
			if norm := normalizeWorkspacePath(workspaceDir); norm != "" && norm != workspaceDir {
				idx.knownWorkspaceAffected[norm] = agentAffected
			}
		}
		scopes = append(scopes, providerManageScopeState{
			agent:         agent,
			oldActive:     oldActiveName,
			workspaceDir:  workspaceDir,
			sessions:      sessions,
			agentAffected: agentAffected,
			agentGone:     agentGone,
		})
	}

	applyAgent("", e.agent, e.sessions)
	if e.workspacePool != nil {
		for _, ws := range e.workspacePool.All() {
			ws.mu.Lock()
			applyAgent(ws.workspace, ws.agent, ws.sessions)
			ws.mu.Unlock()
		}
	}

	anyAffected := false
	providersByName := make(map[string]ProviderConfig, len(result.Providers))
	for _, provider := range result.Providers {
		providersByName[provider.Name] = provider
	}
	for _, sc := range scopes {
		if sc.sessions == nil {
			continue
		}
		activeKeysByID := make(map[string][]string)
		sc.sessions.mu.RLock()
		for userKey, activeID := range sc.sessions.activeSession {
			activeKeysByID[activeID] = append(activeKeysByID[activeID], userKey)
		}
		sc.sessions.mu.RUnlock()

		var wsPrefixes []string
		if sc.workspaceDir != "" {
			wsPrefixes = append(wsPrefixes, sc.workspaceDir)
			if norm := normalizeWorkspacePath(sc.workspaceDir); norm != "" && norm != sc.workspaceDir {
				wsPrefixes = append(wsPrefixes, norm)
			}
		}

		changed := false
		for _, session := range sc.sessions.AllSessions() {
			ap := session.GetActiveProvider()
			sessionAffected := false
			sessionGone := false
			if ap != "" {
				sessionGone = !names[ap]
				sessionAffected = sessionGone || affectedSet[ap]
			} else {
				sessionGone = sc.agentGone
				sessionAffected = sc.agentAffected
			}

			oldSID := session.GetAgentSessionID()
			userKeys := activeKeysByID[session.ID]
			if sessionAffected {
				anyAffected = true
				idx.affectedSessions[session] = true
				if oldSID != "" {
					idx.affectedAgentSIDs[oldSID] = true
				}
				for _, uk := range userKeys {
					idx.affectedUserKeys[uk] = true
					if len(wsPrefixes) == 0 {
						idx.affectedInteractiveKeys[uk] = true
					} else {
						for _, prefix := range wsPrefixes {
							idx.affectedInteractiveKeys[prefix+":"+uk] = true
						}
					}
				}
				// 受影响会话对应的旧进程仍会被 retire；线程 ID 只有在适配器
				// 确认新 provider 快照可续接时保留，否则清空（本地历史始终保留）。
				providerName := ap
				if providerName == "" {
					providerName = sc.oldActive
				}
				if sessionGone {
					providerName = fallback
					session.SetActiveProvider(fallback)
				}
				if oldSID != "" {
					if target, ok := providersByName[providerName]; !ok || !providerThreadKept(sc.agent, oldSID, target) {
						session.SetAgentSessionID("", "")
						slog.Info("provider manage: cleared agent session thread", "project", e.name, "session", session.ID, "provider", providerName)
					}
				}
				changed = true
			} else {
				idx.unaffectedSessions[session] = true
				if oldSID != "" {
					idx.unaffectedAgentSIDs[oldSID] = true
				}
				for _, uk := range userKeys {
					idx.unaffectedUserKeys[uk] = true
					if len(wsPrefixes) == 0 {
						idx.unaffectedInteractive[uk] = true
					} else {
						for _, prefix := range wsPrefixes {
							idx.unaffectedInteractive[prefix+":"+uk] = true
						}
					}
				}
			}
		}
		if changed {
			sc.sessions.Save()
		}
	}

	// Cancel ONLY auto-retry runs bound to affected sessions.
	e.autoRetryMu.Lock()
	for key, r := range e.autoRetryRuns {
		if idx.shouldCancelAutoRetry(key, r) {
			r.cancel()
		}
	}
	e.autoRetryMu.Unlock()

	// Retire ONLY live interactive states bound to affected sessions/workspaces.
	type cleanupTarget struct {
		key   string
		state *interactiveState
	}
	var toCleanup []cleanupTarget
	e.interactiveMu.Lock()
	for key, state := range e.interactiveStates {
		if idx.shouldCleanupInteractive(key, state) {
			toCleanup = append(toCleanup, cleanupTarget{key: key, state: state})
		}
	}
	e.interactiveMu.Unlock()
	for _, target := range toCleanup {
		e.cleanupInteractiveState(target.key, target.state)
	}

	return anyAffected || len(toCleanup) > 0
}

// providerThreadKept 报告适配器能否在新 provider 快照下复用既有会话线程。
// 仅 ThreadProviderSwitcher 且在切换前校验通过时保留；其他适配器或校验失败
// 返回 false，由调用方清空线程 ID（本地历史不丢失）。
func providerThreadKept(agent Agent, thread string, provider ProviderConfig) bool {
	if agent == nil || thread == "" {
		return false
	}
	pinned, ok := agent.(ThreadProviderSwitcher)
	if !ok {
		return false
	}
	return pinned.ValidateThreadProvider(thread, provider) == nil
}
