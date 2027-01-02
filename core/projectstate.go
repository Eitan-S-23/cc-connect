package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
)

// NotifyTriggers stores the per-bot selection of attention notification
// categories. Every field is explicit so an all-false selection can be
// distinguished from an absent override.
type NotifyTriggers struct {
	TurnComplete bool `json:"turn_complete"`
	Question     bool `json:"question"`
	Permission   bool `json:"permission"`
	Error        bool `json:"error"`
	Interrupted  bool `json:"interrupted"`
}

func (t NotifyTriggers) any() bool {
	return t.TurnComplete || t.Question || t.Permission || t.Error || t.Interrupted
}

func (t NotifyTriggers) all(enabled bool) NotifyTriggers {
	return NotifyTriggers{
		TurnComplete: enabled,
		Question:     enabled,
		Permission:   enabled,
		Error:        enabled,
		Interrupted:  enabled,
	}
}

type projectStateData struct {
	ProtectionAccess        protectionAccessState                  `json:"protection_access,omitzero"`
	CredentialProtection    bool                                   `json:"credential_protection,omitempty"`
	ProtectionRevision      uint64                                 `json:"protection_revision,omitempty"`
	RefreshedModels         map[string]refreshedModelCatalog       `json:"refreshed_models,omitempty"`
	RememberedModels        map[string][]string                    `json:"remembered_models,omitempty"`
	AutoRetryEnabled        bool                                   `json:"auto_retry_enabled,omitempty"`
	RetryCleanup            bool                                   `json:"retry_cleanup,omitempty"`
	RetryCleanupBackupMiB   int                                    `json:"retry_cleanup_backup_mib,omitempty"`
	EncryptedCleanupAuto    bool                                   `json:"encrypted_cleanup_auto,omitempty"`
	NotifyEnabled           *bool                                  `json:"notify_enabled,omitempty"`
	NotifyTriggers          *NotifyTriggers                        `json:"notify_triggers,omitempty"`
	CardMode                string                                 `json:"card_mode,omitempty"`
	ProviderQuota           *ProviderQuotaSettings                 `json:"provider_quota,omitempty"`
	WorkDirOverride         string                                 `json:"work_dir_override,omitempty"`
	WorkspaceDirOverrides   map[string]string                      `json:"workspace_dir_overrides,omitempty"`
	WorkspaceModelOverrides map[string]string                      `json:"workspace_model_overrides,omitempty"`
	AgentPreferences        map[string]map[string]AgentPreferences `json:"agent_preferences,omitempty"`
}

// ProjectStateStore persists lightweight runtime state for one project.
type ProjectStateStore struct {
	mu         sync.RWMutex
	storePath  string
	state      projectStateData
	loadFailed bool
}

func NewProjectStateStore(path string) *ProjectStateStore {
	ps := &ProjectStateStore{storePath: path}
	if path != "" {
		ps.load()
	}
	return ps
}

func (ps *ProjectStateStore) NotifyEnabled() (enabled, overridden bool) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.NotifyEnabled == nil {
		return false, false
	}
	return *ps.state.NotifyEnabled, true
}

// NotifyTriggers returns the per-bot trigger selection when present. Legacy
// notify_enabled values are not translated here; callers apply the
// compatibility rule (true = all five enabled, false = all five disabled).
func (ps *ProjectStateStore) NotifyTriggers() (triggers NotifyTriggers, overridden bool) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.NotifyTriggers == nil {
		return NotifyTriggers{}, false
	}
	return *ps.state.NotifyTriggers, true
}

// SetNotifyTriggers publishes the selection only after it has been saved. The
// legacy notify_enabled override is cleared so a single effective source wins.
func (ps *ProjectStateStore) SetNotifyTriggers(triggers NotifyTriggers) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previousTriggers := ps.state.NotifyTriggers
	previousEnabled := ps.state.NotifyEnabled
	selected := triggers
	ps.state.NotifyTriggers = &selected
	ps.state.NotifyEnabled = nil
	if err := ps.saveLocked(); err != nil {
		ps.state.NotifyTriggers = previousTriggers
		ps.state.NotifyEnabled = previousEnabled
		return err
	}
	return nil
}

func (ps *ProjectStateStore) AutoRetryEnabled() bool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.AutoRetryEnabled
}

func (ps *ProjectStateStore) RetryCleanupEnabled() bool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.RetryCleanup
}

func (ps *ProjectStateStore) RetryCleanupBackupLimit() int64 {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.RetryCleanupBackupMiB >= 16 && ps.state.RetryCleanupBackupMiB <= 16384 {
		return int64(ps.state.RetryCleanupBackupMiB) << 20
	}
	return RetryHistoryBackupBudgetBytes
}

func (ps *ProjectStateStore) SetRetryCleanupBackupMiB(value int) error {
	if value < 16 || value > 16384 {
		return fmt.Errorf("retry cleanup backup limit must be 16-16384 MiB per native thread")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.RetryCleanupBackupMiB
	ps.state.RetryCleanupBackupMiB = value
	if err := ps.saveLocked(); err != nil {
		ps.state.RetryCleanupBackupMiB = previous
		return err
	}
	return nil
}

func (ps *ProjectStateStore) SetRetryCleanup(enabled bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.RetryCleanup
	ps.state.RetryCleanup = enabled
	if err := ps.saveLocked(); err != nil {
		ps.state.RetryCleanup = previous
		return err
	}
	return nil
}

func (ps *ProjectStateStore) EncryptedCleanupAutoEnabled() bool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.EncryptedCleanupAuto
}

func (ps *ProjectStateStore) SetEncryptedCleanupAuto(enabled bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.EncryptedCleanupAuto
	ps.state.EncryptedCleanupAuto = enabled
	if err := ps.saveLocked(); err != nil {
		ps.state.EncryptedCleanupAuto = previous
		return err
	}
	return nil
}

func (ps *ProjectStateStore) CardMode() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.CardMode
}

func (ps *ProjectStateStore) SetCardMode(mode string) error {
	if mode != "legacy" && mode != "rich" && mode != "" {
		return fmt.Errorf("project_state: invalid card mode")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.CardMode
	ps.state.CardMode = mode
	if err := ps.saveLocked(); err != nil {
		ps.state.CardMode = previous
		return err
	}
	return nil
}

func (ps *ProjectStateStore) SetAutoRetryEnabled(enabled bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.AutoRetryEnabled
	ps.state.AutoRetryEnabled = enabled
	if err := ps.saveLocked(); err != nil {
		ps.state.AutoRetryEnabled = previous
		return err
	}
	return nil
}

// SetNotifyEnabled publishes the legacy all-on/all-off override only after it
// has been saved. A newer per-trigger selection is cleared so the legacy write
// cannot be shadowed by an older selection.
func (ps *ProjectStateStore) SetNotifyEnabled(enabled bool) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state.NotifyEnabled
	previousTriggers := ps.state.NotifyTriggers
	ps.state.NotifyEnabled = &enabled
	ps.state.NotifyTriggers = nil
	if err := ps.saveLocked(); err != nil {
		ps.state.NotifyEnabled = previous
		ps.state.NotifyTriggers = previousTriggers
		return err
	}
	return nil
}

func (ps *ProjectStateStore) WorkDirOverride() string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.WorkDirOverride
}

// A web edit of the configured default must supersede any older chat override.
// Preserve unrelated workspace choices and restore the overrides if TOML saving fails.
func (ps *ProjectStateStore) saveProjectDefaults(agent string, patch ProjectSettingsUpdate, save func() error) error {
	if ps == nil || (patch.Mode == nil && patch.WorkDir == nil) {
		return save()
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	previous := ps.state
	clearMode := patch.Mode != nil && ps.state.AgentPreferences[agent][""].Mode != ""
	clearDir := patch.WorkDir != nil && ps.state.WorkDirOverride != ""
	if !clearMode && !clearDir {
		return save()
	}
	if clearMode {
		ps.updateAgentPreferencesLocked(agent, "", func(p *AgentPreferences) { p.Mode = "" })
	}
	if clearDir {
		ps.state.WorkDirOverride = ""
	}
	if err := ps.saveLocked(); err != nil {
		ps.state = previous
		return err
	}
	if err := save(); err != nil {
		ps.state = previous
		return errors.Join(err, ps.saveLocked())
	}
	return nil
}

func (ps *ProjectStateStore) saveDirectory(workspace, dir string) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	prev := ps.state
	if workspace == "" {
		ps.state.WorkDirOverride = dir
	} else {
		dirs := maps.Clone(ps.state.WorkspaceDirOverrides)
		if dir == "" {
			delete(dirs, workspace)
		} else {
			if dirs == nil {
				dirs = make(map[string]string)
			}
			dirs[workspace] = dir
		}
		ps.state.WorkspaceDirOverrides = dirs
	}
	if err := ps.saveLocked(); err != nil {
		ps.state = prev
		return err
	}
	return nil
}

func (ps *ProjectStateStore) SetWorkDirOverride(dir string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.state.WorkDirOverride = dir
}

func (ps *ProjectStateStore) WorkspaceDirOverride(workspace string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.WorkspaceDirOverrides == nil {
		return ""
	}
	return ps.state.WorkspaceDirOverrides[workspace]
}

func (ps *ProjectStateStore) SetWorkspaceDirOverride(workspace, dir string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceDirOverrides == nil {
		ps.state.WorkspaceDirOverrides = make(map[string]string)
	}
	ps.state.WorkspaceDirOverrides[workspace] = dir
}

func (ps *ProjectStateStore) ClearWorkspaceDirOverride(workspace string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceDirOverrides == nil {
		return
	}
	delete(ps.state.WorkspaceDirOverrides, workspace)
	if len(ps.state.WorkspaceDirOverrides) == 0 {
		ps.state.WorkspaceDirOverrides = nil
	}
}

func (ps *ProjectStateStore) WorkspaceModelOverride(workspace string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if ps.state.WorkspaceModelOverrides == nil {
		return ""
	}
	return ps.state.WorkspaceModelOverrides[workspace]
}

func (ps *ProjectStateStore) SetWorkspaceModelOverride(workspace, model string) {
	if model == "" {
		ps.ClearWorkspaceModelOverride(workspace)
		return
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceModelOverrides == nil {
		ps.state.WorkspaceModelOverrides = make(map[string]string)
	}
	ps.state.WorkspaceModelOverrides[workspace] = model
}

func (ps *ProjectStateStore) ClearWorkspaceModelOverride(workspace string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.state.WorkspaceModelOverrides == nil {
		return
	}
	delete(ps.state.WorkspaceModelOverrides, workspace)
	if len(ps.state.WorkspaceModelOverrides) == 0 {
		ps.state.WorkspaceModelOverrides = nil
	}
}

func (ps *ProjectStateStore) ClearWorkDirOverride() {
	ps.SetWorkDirOverride("")
}

func (ps *ProjectStateStore) Save() {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if err := ps.saveLocked(); err != nil {
		slog.Error("project_state: failed to save", "path", ps.storePath, "error", err)
	}
}

func (ps *ProjectStateStore) saveLocked() error {
	if ps.loadFailed {
		return errors.New("project_state: refusing to overwrite unreadable state")
	}
	if ps.storePath == "" {
		return nil
	}

	data, err := json.MarshalIndent(ps.state, "", "  ")
	if err != nil {
		return fmt.Errorf("project_state: marshal: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(ps.storePath), 0o755); err != nil {
		return fmt.Errorf("project_state: create dir: %w", err)
	}
	if err := AtomicWriteFile(ps.storePath, data, 0o644); err != nil {
		return fmt.Errorf("project_state: write: %w", err)
	}
	return nil
}

func (ps *ProjectStateStore) load() {
	data, err := os.ReadFile(ps.storePath)
	if err != nil {
		if !os.IsNotExist(err) {
			ps.loadFailed = true
			slog.Error("project_state: failed to read", "path", ps.storePath, "error", err)
		}
		return
	}

	var state *projectStateData
	if err := json.Unmarshal(data, &state); err != nil || state == nil {
		ps.loadFailed = true
		slog.Error("project_state: failed to unmarshal", "path", ps.storePath, "error", err)
		return
	}
	ps.state = *state
}
