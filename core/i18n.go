package core

import (
	"fmt"
	"strings"
	"sync"
)

// Language represents a supported language
type Language string

const (
	LangAuto               Language = "" // auto-detect from user messages
	LangEnglish            Language = "en"
	LangChinese            Language = "zh"
	LangTraditionalChinese Language = "zh-TW"
	LangJapanese           Language = "ja"
	LangSpanish            Language = "es"
)

// I18n provides internationalized messages.
//
// All exported methods are safe to call from multiple goroutines: cc-connect
// fans out platform message handlers concurrently, all of which can call
// DetectAndSet (writes `detected`) and T / CurrentLang (read `lang`/`detected`)
// at the same time. Without the mutex `go test -race` flags real data races
// on the language fields.
type I18n struct {
	mu       sync.RWMutex
	lang     Language
	detected Language
	saveFunc func(Language) error
}

func NewI18n(lang Language) *I18n {
	return &I18n{lang: lang}
}

func (i *I18n) SetSaveFunc(fn func(Language) error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.saveFunc = fn
}

func DetectLanguage(text string) Language {
	for _, r := range text {
		if isJapanese(r) {
			return LangJapanese
		}
	}
	for _, r := range text {
		if isChinese(r) {
			return LangChinese
		}
	}
	if isSpanishHint(text) {
		return LangSpanish
	}
	return LangEnglish
}

// NormalizeLanguageString parses a configuration string (e.g. from
// opts["language"] or [projects].language) into a Language constant. The
// accepted spellings mirror the ones documented in config.example.toml:
// "en"/"english", "zh"/"chinese", "zh-TW"/"zh_TW"/"zhtw", "ja"/"japanese",
// "es"/"spanish", and "" / "auto" for auto-detect. Unknown values return
// LangAuto so the engine falls back to detection rather than silently
// snapping to English — operators who set language = "klingon" should see
// "auto" behaviour, not a hard English default they didn't ask for.
//
// Issue #1655 introduced this helper so the Claude Code agent (which
// receives the language via opts["language"]) can decode the string
// without duplicating the switch statement that cmd/cc-connect/main.go
// uses for engine construction.
func NormalizeLanguageString(s string) Language {
	switch strings.ToLower(s) {
	case "en", "english":
		return LangEnglish
	case "zh", "chinese":
		return LangChinese
	case "zh-tw", "zh_tw", "zhtw":
		return LangTraditionalChinese
	case "ja", "japanese":
		return LangJapanese
	case "es", "spanish":
		return LangSpanish
	case "", "auto":
		return LangAuto
	default:
		return LangAuto
	}
}

func isChinese(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x2A700 && r <= 0x2B73F) ||
		(r >= 0x2B740 && r <= 0x2B81F) ||
		(r >= 0x2B820 && r <= 0x2CEAF) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0x2F800 && r <= 0x2FA1F)
}

func isJapanese(r rune) bool {
	return (r >= 0x3040 && r <= 0x309F) || // Hiragana
		(r >= 0x30A0 && r <= 0x30FF) || // Katakana
		(r >= 0x31F0 && r <= 0x31FF) || // Katakana Phonetic Extensions
		(r >= 0xFF65 && r <= 0xFF9F) // Half-width Katakana
}

// isSpanishHint checks for characters common in Spanish but not English (ñ, ¿, ¡, accented vowels).
func isSpanishHint(text string) bool {
	for _, r := range text {
		switch r {
		case 'ñ', 'Ñ', '¿', '¡', 'á', 'é', 'í', 'ó', 'ú', 'ü':
			return true
		}
	}
	return false
}

func (i *I18n) DetectAndSet(text string) {
	i.mu.RLock()
	if i.lang != LangAuto {
		i.mu.RUnlock()
		return
	}
	currentDetected := i.detected
	i.mu.RUnlock()

	detected := DetectLanguage(text)
	if currentDetected == detected {
		return
	}

	i.mu.Lock()
	// Re-check under the write lock — another goroutine may have updated
	// i.detected between our RUnlock above and the Lock here.
	if i.lang != LangAuto || i.detected == detected {
		i.mu.Unlock()
		return
	}
	i.detected = detected
	i.mu.Unlock()
}

func (l Language) Code() string {
	if l == LangAuto {
		return "auto"
	}
	return string(l)
}

// Selection preserves auto mode even after the current message was detected.
func (i *I18n) Selection() Language {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.lang
}

func (i *I18n) saveSelection(lang Language) error {
	i.mu.RLock()
	save := i.saveFunc
	i.mu.RUnlock()
	if save != nil {
		if err := save(lang); err != nil {
			return err
		}
	}
	i.SetLang(lang)
	return nil
}

func (i *I18n) currentLang() Language {
	// Caller holds either no lock (most public methods take RLock and call
	// this) or RLock; this helper just reads the protected fields. All
	// public methods that call currentLang() acquire i.mu.RLock first.
	if i.lang == LangAuto {
		if i.detected != "" {
			return i.detected
		}
		return LangEnglish
	}
	return i.lang
}

// CurrentLang returns the resolved language (exported for mode display).
func (i *I18n) CurrentLang() Language {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.currentLang()
}

// IsZhLike returns true for Simplified and Traditional Chinese.
func (i *I18n) IsZhLike() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	l := i.currentLang()
	return l == LangChinese || l == LangTraditionalChinese
}

// SetLang overrides the language (disabling auto-detect).
func (i *I18n) SetLang(lang Language) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.lang = lang
	i.detected = ""
}

// Message keys
type MsgKey string

const (
	MsgProtectState                  MsgKey = "protect_state"
	MsgProtectPlatform               MsgKey = "protect_platform"
	MsgProtectNamespaces             MsgKey = "protect_namespaces"
	MsgProtectMissing                MsgKey = "protect_missing"
	MsgProtectUnsafe                 MsgKey = "protect_unsafe"
	MsgProtectIncompatible           MsgKey = "protect_incompatible"
	MsgProtectIsolation              MsgKey = "protect_isolation"
	MsgProtectInstallInfo            MsgKey = "protect_install_info"
	MsgProtectInstall                MsgKey = "protect_install"
	MsgProtectInstallCancelInfo      MsgKey = "protect_install_cancel_info"
	MsgProtectInstallSkipped         MsgKey = "protect_install_skipped"
	MsgProtectInstallPermission      MsgKey = "protect_install_permission"
	MsgProtectNoManager              MsgKey = "protect_no_manager"
	MsgProtectInstalling             MsgKey = "protect_installing"
	MsgProtectInstallBusy            MsgKey = "protect_install_busy"
	MsgProtectInstallFailed          MsgKey = "protect_install_failed"
	MsgProtectInstallTimeout         MsgKey = "protect_install_timeout"
	MsgProtectChecking               MsgKey = "protect_checking"
	MsgProtectRecheck                MsgKey = "protect_recheck"
	MsgCleanEncrypted                MsgKey = "clean-encrypted"
	MsgEncryptedCleanupButton        MsgKey = "encrypted_cleanup_button"
	MsgEncryptedCleanupOffer         MsgKey = "encrypted_cleanup_offer"
	MsgEncryptedCleanupUsage         MsgKey = "encrypted_cleanup_usage"
	MsgEncryptedCleanupUnsupported   MsgKey = "encrypted_cleanup_unsupported"
	MsgEncryptedCleanupNoSession     MsgKey = "encrypted_cleanup_no_session"
	MsgEncryptedCleanupStale         MsgKey = "encrypted_cleanup_stale"
	MsgEncryptedCleanupSuccess       MsgKey = "encrypted_cleanup_success"
	MsgEncryptedCleanupUnchanged     MsgKey = "encrypted_cleanup_unchanged"
	MsgEncryptedCleanupFailed        MsgKey = "encrypted_cleanup_failed"
	MsgEncryptedCleanupTitle         MsgKey = "encrypted_cleanup_title"
	MsgEncryptedCleanupMenu          MsgKey = "encrypted_cleanup_menu"
	MsgEncryptedCleanupEnable        MsgKey = "encrypted_cleanup_enable"
	MsgEncryptedCleanupDisable       MsgKey = "encrypted_cleanup_disable"
	MsgEncryptedCleanupEnabled       MsgKey = "encrypted_cleanup_enabled"
	MsgEncryptedCleanupDisabled      MsgKey = "encrypted_cleanup_disabled"
	MsgEncryptedCleanupAutoStart     MsgKey = "encrypted_cleanup_auto_start"
	MsgEncryptedCleanupAutoDone      MsgKey = "encrypted_cleanup_auto_done"
	MsgEncryptedCleanupAutoExhausted MsgKey = "encrypted_cleanup_auto_exhausted"
	MsgEncryptedCleanupBackup        MsgKey = "encrypted_cleanup_backup"
	MsgEncryptedQueuePaused          MsgKey = "encrypted_queue_paused"
	MsgEncryptedQueueHeld            MsgKey = "encrypted_queue_held"
	MsgEncryptedQueueResumeFailed    MsgKey = "encrypted_queue_resume_failed"
)

const (
	MsgStarting                  MsgKey = "starting"
	MsgThinking                  MsgKey = "thinking"
	MsgTool                      MsgKey = "tool"
	MsgToolResult                MsgKey = "tool_result"
	MsgToolResultFmtStatus       MsgKey = "tool_result_fmt_status"
	MsgToolResultFmtExit         MsgKey = "tool_result_fmt_exit"
	MsgToolResultFmtNoOutput     MsgKey = "tool_result_fmt_no_output"
	MsgToolResultFmtOk           MsgKey = "tool_result_fmt_ok"
	MsgToolResultFmtFailed       MsgKey = "tool_result_fmt_failed"
	MsgExecutionStopped          MsgKey = "execution_stopped"
	MsgSessionCloseFailed        MsgKey = "session_close_failed"
	MsgSessionResumeUnsafe       MsgKey = "session_resume_unsafe"
	MsgSessionCancelled          MsgKey = "session_cancelled"
	MsgNoExecution               MsgKey = "no_execution"
	MsgPreviousProcessing        MsgKey = "previous_processing"
	MsgQueueFull                 MsgKey = "queue_full"
	MsgMessageQueued             MsgKey = "message_queued"
	MsgNoToolsAllowed            MsgKey = "no_tools_allowed"
	MsgCurrentTools              MsgKey = "current_tools"
	MsgCurrentSession            MsgKey = "current_session"
	MsgToolAuthNotSupported      MsgKey = "tool_auth_not_supported"
	MsgToolAllowFailed           MsgKey = "tool_allow_failed"
	MsgToolAllowedNew            MsgKey = "tool_allowed_new"
	MsgError                     MsgKey = "error"
	MsgErrorResumeNext           MsgKey = "error_resume_next"
	MsgErrorFreshNext            MsgKey = "error_fresh_next"
	MsgHandoff                   MsgKey = "handoff"
	MsgHandoffUsage              MsgKey = "handoff_usage"
	MsgHandoffSetup              MsgKey = "handoff_setup"
	MsgHandoffUnavailable        MsgKey = "handoff_unavailable"
	MsgHandoffInvite             MsgKey = "handoff_invite"
	MsgHandoffInviteTitle        MsgKey = "handoff_invite_title"
	MsgHandoffInviteBody         MsgKey = "handoff_invite_body"
	MsgHandoffAcceptButton       MsgKey = "handoff_accept_button"
	MsgHandoffSent               MsgKey = "handoff_sent"
	MsgHandoffName               MsgKey = "handoff_name"
	MsgHandoffRemoteUpgrade      MsgKey = "handoff_remote_upgrade"
	MsgHandoffRemoteOffline      MsgKey = "handoff_remote_offline"
	MsgHandoffRemoteTimeout      MsgKey = "handoff_remote_timeout"
	MsgHandoffAccepted           MsgKey = "handoff_accepted"
	MsgHandoffSource             MsgKey = "handoff_source"
	MsgHandoffPickerHelp         MsgKey = "handoff_picker_help"
	MsgHandoffPickerPage         MsgKey = "handoff_picker_page"
	MsgHandoffTargets            MsgKey = "handoff_targets"
	MsgHandoffFilter             MsgKey = "handoff_filter"
	MsgHandoffSend               MsgKey = "handoff_send"
	MsgHandoffClear              MsgKey = "handoff_clear"
	MsgHandoffRefresh            MsgKey = "handoff_refresh"
	MsgHandoffCancel             MsgKey = "handoff_cancel"
	MsgHandoffPrevious           MsgKey = "handoff_previous"
	MsgHandoffNext               MsgKey = "handoff_next"
	MsgHandoffTextControls       MsgKey = "handoff_text_controls"
	MsgHandoffPickerStale        MsgKey = "handoff_picker_stale"
	MsgHandoffCancelled          MsgKey = "handoff_cancelled"
	MsgHandoffChooseTargets      MsgKey = "handoff_choose_targets"
	MsgHandoffNoFailed           MsgKey = "handoff_no_failed"
	MsgHandoffUnknownHelp        MsgKey = "handoff_unknown_help"
	MsgHandoffReport             MsgKey = "handoff_report"
	MsgHandoffBatchSummary       MsgKey = "handoff_batch_summary"
	MsgHandoffPendingState       MsgKey = "handoff_pending_state"
	MsgHandoffSentState          MsgKey = "handoff_sent_state"
	MsgHandoffFailedState        MsgKey = "handoff_failed_state"
	MsgHandoffUnknownState       MsgKey = "handoff_unknown_state"
	MsgHandoffSummary            MsgKey = "handoff_summary"
	MsgHandoffDetails            MsgKey = "handoff_details"
	MsgHandoffRetry              MsgKey = "handoff_retry"
	MsgRecoveryTitle             MsgKey = "recovery_title"
	MsgRecoveryDescription       MsgKey = "recover"
	MsgRecoveryOffer             MsgKey = "recovery_offer"
	MsgRecoveryButton            MsgKey = "recovery_button"
	MsgRecoveryUnsupported       MsgKey = "recovery_unsupported"
	MsgRecoveryStale             MsgKey = "recovery_stale"
	MsgRecoveryNoSession         MsgKey = "recovery_no_session"
	MsgRecoveryFailed            MsgKey = "recovery_failed"
	MsgRecoveryEmpty             MsgKey = "recovery_empty"
	MsgRecoveryReady             MsgKey = "recovery_ready"
	MsgRecoveryTruncated         MsgKey = "recovery_truncated"
	MsgRecoveryChatOnly          MsgKey = "recovery_chat_only"
	MsgRecoveryTargetNotFound    MsgKey = "recovery_target_not_found"
	MsgRecoveryModeTitle         MsgKey = "recovery_mode_title"
	MsgRecoveryModeTitlePaged    MsgKey = "recovery_mode_title_paged"
	MsgRecoveryModeEnter         MsgKey = "recovery_mode_enter"
	MsgRecoveryModeDesc          MsgKey = "recovery_mode_desc"
	MsgRecoveryModeExit          MsgKey = "recovery_mode_exit"
	MsgRecoveryModeButton        MsgKey = "recovery_mode_button"
	MsgRecoveryModeHint          MsgKey = "recovery_mode_hint"
	MsgSessionNotFound           MsgKey = "session_not_found"
	MsgFailedToStartAgentSession MsgKey = "failed_to_start_agent_session"
	MsgFailedToDeleteSession     MsgKey = "failed_to_delete_session"
	MsgEmptyResponse             MsgKey = "empty_response"
	MsgPermissionPrompt          MsgKey = "permission_prompt"
	MsgPermissionAllowed         MsgKey = "permission_allowed"
	MsgPermissionApproveAll      MsgKey = "permission_approve_all"
	MsgPermissionDenied          MsgKey = "permission_denied_msg"
	MsgPermissionHint            MsgKey = "permission_hint"
	MsgQuietOn                   MsgKey = "quiet_on"
	MsgQuietOff                  MsgKey = "quiet_off"
	MsgDisplayModeCompact        MsgKey = "display_mode_compact"
	MsgQuietGlobalOn             MsgKey = "quiet_global_on"
	MsgQuietGlobalOff            MsgKey = "quiet_global_off"
	MsgModeChanged               MsgKey = "mode_changed"
	MsgModeChangedLive           MsgKey = "mode_changed_live"
	MsgModeNotSupported          MsgKey = "mode_not_supported"
	MsgSessionRestarting         MsgKey = "session_restarting"
	MsgSessionNotStarted         MsgKey = "session_not_started"
	MsgUntitled                  MsgKey = "untitled"
	MsgLangChanged               MsgKey = "lang_changed"
	MsgLangInvalid               MsgKey = "lang_invalid"
	MsgLangCurrent               MsgKey = "lang_current"
	MsgUnknownCommand            MsgKey = "unknown_command"
	MsgWelcome                   MsgKey = "welcome"
	MsgHelp                      MsgKey = "message_help" // change from "help", which is used now for builtin command help
	MsgHelpTitle                 MsgKey = "help_title"
	MsgHelpSessionSection        MsgKey = "help_session_section"
	MsgHelpAgentSection          MsgKey = "help_agent_section"
	MsgHelpToolsSection          MsgKey = "help_tools_section"
	MsgHelpSystemSection         MsgKey = "help_system_section"
	MsgHelpTip                   MsgKey = "help_tip"
	MsgListTitle                 MsgKey = "list_title"
	MsgListTitlePaged            MsgKey = "list_title_paged"
	MsgListEmpty                 MsgKey = "list_empty"
	MsgListMore                  MsgKey = "list_more"
	MsgListPageHint              MsgKey = "list_page_hint"
	MsgListSwitchHint            MsgKey = "list_switch_hint"
	MsgListError                 MsgKey = "list_error"
	MsgHistoryEmpty              MsgKey = "history_empty"
	MsgHistoryReadFailed         MsgKey = "history_read_failed"
	MsgNameUsage                 MsgKey = "name_usage"
	MsgNameSet                   MsgKey = "name_set"
	MsgNameNoSession             MsgKey = "name_no_session"
	MsgProviderNotSupported      MsgKey = "provider_not_supported"
	MsgProviderNone              MsgKey = "provider_none"
	MsgProviderCurrent           MsgKey = "provider_current"
	MsgProviderListTitle         MsgKey = "provider_list_title"
	MsgProviderListEmpty         MsgKey = "provider_list_empty"
	MsgProviderSwitchHint        MsgKey = "provider_switch_hint"
	MsgProviderNotFound          MsgKey = "provider_not_found"
	MsgProviderSwitched          MsgKey = "provider_switched"
	MsgProviderCleared           MsgKey = "provider_cleared"
	MsgProviderAdded             MsgKey = "provider_added"
	MsgProviderAddUsage          MsgKey = "provider_add_usage"
	MsgProviderAddFailed         MsgKey = "provider_add_failed"
	MsgProviderRemoved           MsgKey = "provider_removed"
	MsgProviderRemoveFailed      MsgKey = "provider_remove_failed"
	MsgCardTitleProviderAdd      MsgKey = "card_title_provider_add"
	MsgProviderAddPickHint       MsgKey = "provider_add_pick_hint"
	MsgProviderAddOther          MsgKey = "provider_add_other"
	MsgProviderAddApiKeyPrompt   MsgKey = "provider_add_api_key_prompt"
	MsgProviderAddInviteHint     MsgKey = "provider_add_invite_hint"
	MsgProviderLinkGlobal        MsgKey = "provider_link_global"
	MsgProviderLinked            MsgKey = "provider_linked"

	MsgProviderNewButton                MsgKey = "provider_new_button"
	MsgProviderFormTitle                MsgKey = "provider_form_title"
	MsgProviderFormHint                 MsgKey = "provider_form_hint"
	MsgProviderFormName                 MsgKey = "provider_form_name"
	MsgProviderFormURL                  MsgKey = "provider_form_u_r_l"
	MsgProviderFormKey                  MsgKey = "provider_form_key"
	MsgProviderFormModel                MsgKey = "provider_form_model"
	MsgProviderFormModelHint            MsgKey = "provider_form_model_hint"
	MsgProviderFormSave                 MsgKey = "provider_form_save"
	MsgProviderFormCancel               MsgKey = "provider_form_cancel"
	MsgProviderFormUnsupported          MsgKey = "provider_form_unsupported"
	MsgProviderFormExpired              MsgKey = "provider_form_expired"
	MsgProviderFormDuplicate            MsgKey = "provider_form_duplicate"
	MsgProviderFormSaveFailed           MsgKey = "provider_form_save_failed"
	MsgProviderFormSaved                MsgKey = "provider_form_saved"
	MsgProviderFormNameInvalid          MsgKey = "provider_form_name_invalid"
	MsgProviderFormKeyInvalid           MsgKey = "provider_form_key_invalid"
	MsgProviderFormURLInvalid           MsgKey = "provider_form_u_r_l_invalid"
	MsgProviderFormModelInvalid         MsgKey = "provider_form_model_invalid"
	MsgProviderImportButton             MsgKey = "provider_import_button"
	MsgProviderExportButton             MsgKey = "provider_export_button"
	MsgProviderForceButton              MsgKey = "provider_force_button"
	MsgProviderTransferUnavailable      MsgKey = "provider_transfer_unavailable"
	MsgProviderExportNoFiles            MsgKey = "provider_export_no_files"
	MsgProviderExportFailed             MsgKey = "provider_export_failed"
	MsgProviderExported                 MsgKey = "provider_exported"
	MsgProviderForceArmed               MsgKey = "provider_force_armed"
	MsgProviderForceCancelled           MsgKey = "provider_force_cancelled"
	MsgProviderForceExpired             MsgKey = "provider_force_expired"
	MsgProviderForceFailed              MsgKey = "provider_force_failed"
	MsgProviderForceImported            MsgKey = "provider_force_imported"
	MsgProviderImportUsage              MsgKey = "provider_import_usage"
	MsgProviderImportFailed             MsgKey = "provider_import_failed"
	MsgProviderImported                 MsgKey = "provider_imported"
	MsgProviderImportAdded              MsgKey = "provider_import_added"
	MsgProviderImportSkippedName        MsgKey = "provider_import_skipped_name"
	MsgProviderImportSkippedCredentials MsgKey = "provider_import_skipped_credentials"

	MsgVoiceNotEnabled               MsgKey = "voice_not_enabled"
	MsgVoiceUsingPlatformRecognition MsgKey = "voice_using_platform_recognition"
	MsgVoiceNoFFmpeg                 MsgKey = "voice_no_ffmpeg"
	MsgVoiceTranscribing             MsgKey = "voice_transcribing"
	MsgVoiceTranscribed              MsgKey = "voice_transcribed"
	MsgVoiceTranscribeFailed         MsgKey = "voice_transcribe_failed"
	MsgVoiceEmpty                    MsgKey = "voice_empty"

	MsgTTSNotEnabled MsgKey = "tts_not_enabled"
	MsgTTSStatus     MsgKey = "tts_status"
	MsgTTSSwitched   MsgKey = "tts_switched"
	MsgTTSUsage      MsgKey = "tts_usage"

	MsgHeartbeatNotAvailable MsgKey = "heartbeat_not_available"
	MsgHeartbeatStatus       MsgKey = "heartbeat_status"
	MsgHeartbeatPaused       MsgKey = "heartbeat_paused"
	MsgHeartbeatResumed      MsgKey = "heartbeat_resumed"
	MsgHeartbeatInterval     MsgKey = "heartbeat_interval"
	MsgHeartbeatTriggered    MsgKey = "heartbeat_triggered"
	MsgHeartbeatUsage        MsgKey = "heartbeat_usage"
	MsgHeartbeatInvalidMins  MsgKey = "heartbeat_invalid_mins"

	MsgCronNotAvailable       MsgKey = "cron_not_available"
	MsgCronUsage              MsgKey = "cron_usage"
	MsgCronAddUsage           MsgKey = "cron_add_usage"
	MsgCronAdded              MsgKey = "cron_added"
	MsgCronAddedExec          MsgKey = "cron_added_exec"
	MsgCronAddExecUsage       MsgKey = "cron_addexec_usage"
	MsgCronEmpty              MsgKey = "cron_empty"
	MsgCronListTitle          MsgKey = "cron_list_title"
	MsgCronListFooter         MsgKey = "cron_list_footer"
	MsgCronExecUsage          MsgKey = "cron_exec_usage"
	MsgCronTriggered          MsgKey = "cron_triggered"
	MsgCronProjectUnavailable MsgKey = "cron_project_unavailable"
	MsgCronDelUsage           MsgKey = "cron_del_usage"
	MsgCronDeleted            MsgKey = "cron_deleted"
	MsgCronNotFound           MsgKey = "cron_not_found"
	MsgCronEnabled            MsgKey = "cron_enabled"
	MsgCronDisabled           MsgKey = "cron_disabled"
	MsgCronMuted              MsgKey = "cron_muted"
	MsgCronUnmuted            MsgKey = "cron_unmuted"
	MsgCronCardHint           MsgKey = "cron_card_hint"
	MsgCronNextShort          MsgKey = "cron_next_short"
	MsgCronLastShort          MsgKey = "cron_last_short"
	MsgCronBtnEnable          MsgKey = "cron_btn_enable"
	MsgCronBtnDisable         MsgKey = "cron_btn_disable"
	MsgCronBtnMute            MsgKey = "cron_btn_mute"
	MsgCronBtnUnmute          MsgKey = "cron_btn_unmute"
	MsgCronBtnDelete          MsgKey = "cron_btn_delete"

	MsgStatusTitle                 MsgKey = "status_title"
	MsgReplyFooterRemaining        MsgKey = "reply_footer_remaining"
	MsgModelRefreshButton          MsgKey = "model_refresh_button"
	MsgModelRefreshUnsupported     MsgKey = "model_refresh_unsupported"
	MsgModelRefreshCLI             MsgKey = "model_refresh_cli"
	MsgModelRefreshBusy            MsgKey = "model_refresh_busy"
	MsgModelRefreshFailed          MsgKey = "model_refresh_failed"
	MsgModelRefreshDone            MsgKey = "model_refresh_done"
	MsgModelRefreshHTTP            MsgKey = "model_refresh_http"
	MsgModelRefreshEmpty           MsgKey = "model_refresh_empty"
	MsgModelRefreshProviderChanged MsgKey = "model_refresh_providerchanged"
	MsgModelRefreshSave            MsgKey = "model_refresh_save"
	MsgModelRefreshTimeout         MsgKey = "model_refresh_timeout"
	MsgModelRefreshInvalidResponse MsgKey = "model_refresh_invalidresponse"
	MsgModelRefreshInvalidEndpoint MsgKey = "model_refresh_invalidendpoint"
	MsgModelRefreshNetwork         MsgKey = "model_refresh_network"
	MsgModelRefreshUpdated         MsgKey = "model_refresh_updated"
	MsgModelRefreshUsage           MsgKey = "model_refresh_usage"
	MsgModelCurrent                MsgKey = "model_current"
	MsgModelChanged                MsgKey = "model_changed"
	MsgModelChangeFailed           MsgKey = "model_change_failed"
	MsgModelChangeQueued           MsgKey = "model_change_queued"
	MsgModelCardSwitching          MsgKey = "model_card_switching"
	MsgModelCardSwitched           MsgKey = "model_card_switched"
	MsgModelCardSwitchFailed       MsgKey = "model_card_switch_failed"
	MsgModelNotSupported           MsgKey = "model_not_supported"
	MsgReasoningCurrent            MsgKey = "reasoning_current"
	MsgReasoningChanged            MsgKey = "reasoning_changed"
	MsgReasoningSessionKept        MsgKey = "reasoning_session_kept"
	MsgReasoningChangeQueued       MsgKey = "reasoning_change_queued"
	MsgReasoningNextTurn           MsgKey = "reasoning_next_turn"
	MsgReasoningDiscoveryFailed    MsgKey = "reasoning_discovery_failed"
	MsgReasoningFixedModel         MsgKey = "reasoning_fixed_model"
	MsgReasoningNotSupported       MsgKey = "reasoning_not_supported"
	MsgCardTitleSpeed              MsgKey = "card_title_speed"
	MsgSpeedCurrent                MsgKey = "speed_current"
	MsgSpeedInherited              MsgKey = "speed_inherited"
	MsgSpeedNextTurn               MsgKey = "speed_next_turn"
	MsgSpeedNotSupported           MsgKey = "speed_not_supported"
	MsgSpeedUsage                  MsgKey = "speed_usage"
	MsgSpeedHint                   MsgKey = "speed_hint"
	MsgSpeedSelect                 MsgKey = "speed_select"

	MsgAgentPreferencesSaveFailed MsgKey = "agent_preferences_save_failed"

	MsgCompressNotSupported MsgKey = "compress_not_supported"
	MsgCompressUsage        MsgKey = "compress_usage"
	MsgCompressBusy         MsgKey = "compress_busy"
	MsgCompressFailed       MsgKey = "compress_failed"
	MsgCompressTimeout      MsgKey = "compress_timeout"
	MsgCompressing          MsgKey = "compressing"
	MsgCompressNoSession    MsgKey = "compress_no_session"
	MsgCompressDone         MsgKey = "compress_done"

	MsgMemoryNotSupported MsgKey = "memory_not_supported"
	MsgMemoryShowProject  MsgKey = "memory_show_project"
	MsgMemoryShowGlobal   MsgKey = "memory_show_global"
	MsgMemoryEmpty        MsgKey = "memory_empty"
	MsgMemoryAdded        MsgKey = "memory_added"
	MsgMemoryAddFailed    MsgKey = "memory_add_failed"
	MsgMemoryAddUsage     MsgKey = "memory_add_usage"
	MsgUsageNotSupported  MsgKey = "usage_not_supported"
	MsgUsageFetchFailed   MsgKey = "usage_fetch_failed"

	// Inline strings previously hardcoded in engine.go
	MsgStatusMode             MsgKey = "status_mode"
	MsgStatusSession          MsgKey = "status_session"
	MsgStatusCron             MsgKey = "status_cron"
	MsgStatusThinkingMessages MsgKey = "status_thinking_messages"
	MsgStatusToolMessages     MsgKey = "status_tool_messages"
	MsgStatusSessionKey       MsgKey = "status_session_key"
	MsgStatusAgentSID         MsgKey = "status_agent_sid"
	MsgStatusUserID           MsgKey = "status_user_id"
	MsgEnabledShort           MsgKey = "enabled_short"
	MsgDisabledShort          MsgKey = "disabled_short"

	MsgModelDefault               MsgKey = "model_default"
	MsgModelListTitle             MsgKey = "model_list_title"
	MsgModelUsage                 MsgKey = "model_usage"
	MsgReasoningDefault           MsgKey = "reasoning_default"
	MsgReasoningListTitle         MsgKey = "reasoning_list_title"
	MsgReasoningUsage             MsgKey = "reasoning_usage"
	MsgReasoningSelectPlaceholder MsgKey = "reasoning_select_placeholder"

	MsgModeUsage                 MsgKey = "mode_usage"
	MsgLangSelectPlaceholder     MsgKey = "lang_select_placeholder"
	MsgModelSelectPlaceholder    MsgKey = "model_select_placeholder"
	MsgModeSelectPlaceholder     MsgKey = "mode_select_placeholder"
	MsgProviderSelectPlaceholder MsgKey = "provider_select_placeholder"
	MsgProviderClearOption       MsgKey = "provider_clear_option"
	MsgCardBack                  MsgKey = "card_back"
	MsgCardPrev                  MsgKey = "card_prev"
	MsgCardNext                  MsgKey = "card_next"
	MsgCardTitleStatus           MsgKey = "card_title_status"
	MsgCardTitleLanguage         MsgKey = "card_title_language"
	MsgCardSelectionRecorded     MsgKey = "card_selection_recorded"
	MsgCardLoading               MsgKey = "card_loading"
	MsgCardTitleModel            MsgKey = "card_title_model"
	MsgCardTitleReasoning        MsgKey = "card_title_reasoning"
	MsgCardTitleMode             MsgKey = "card_title_mode"
	MsgCardTitleSessions         MsgKey = "card_title_sessions"
	MsgCardTitleSessionsPaged    MsgKey = "card_title_sessions_paged"
	MsgCardTitleCurrentSession   MsgKey = "card_title_current_session"
	MsgCardTitleHistory          MsgKey = "card_title_history"
	MsgCardTitleHistoryLast      MsgKey = "card_title_history_last"
	MsgCardTitleProvider         MsgKey = "card_title_provider"
	MsgCardTitleCron             MsgKey = "card_title_cron"
	MsgCardTitleTimer            MsgKey = "card_title_timer"
	MsgCardTitleHeartbeat        MsgKey = "card_title_heartbeat"
	MsgCardTitleCommands         MsgKey = "card_title_commands"
	MsgCardTitleAlias            MsgKey = "card_title_alias"
	MsgCardTitleConfig           MsgKey = "card_title_config"
	MsgCardTitleSkills           MsgKey = "card_title_skills"
	MsgCardTitleDoctor           MsgKey = "card_title_doctor"
	MsgCardTitleVersion          MsgKey = "card_title_version"
	MsgCardTitleUpgrade          MsgKey = "card_title_upgrade"
	MsgListItem                  MsgKey = "list_item"
	MsgListEmptySummary          MsgKey = "list_empty_summary"
	MsgCronIDLabel               MsgKey = "cron_id_label"
	MsgCronFailedSuffix          MsgKey = "cron_failed_suffix"

	MsgTimerNotAvailable    MsgKey = "timer_not_available"
	MsgTimerUsage           MsgKey = "timer_usage"
	MsgTimerAddUsage        MsgKey = "timer_add_usage"
	MsgTimerAdded           MsgKey = "timer_added"
	MsgTimerAddedExec       MsgKey = "timer_added_exec"
	MsgTimerAddExecUsage    MsgKey = "timer_addexec_usage"
	MsgTimerEmpty           MsgKey = "timer_empty"
	MsgTimerListTitle       MsgKey = "timer_list_title"
	MsgTimerListFooter      MsgKey = "timer_list_footer"
	MsgTimerDelUsage        MsgKey = "timer_del_usage"
	MsgTimerMuteUsage       MsgKey = "timer_mute_usage"
	MsgTimerDeleted         MsgKey = "timer_deleted"
	MsgTimerNotFound        MsgKey = "timer_not_found"
	MsgTimerMuted           MsgKey = "timer_muted"
	MsgTimerUnmuted         MsgKey = "timer_unmuted"
	MsgTimerCardHint        MsgKey = "timer_card_hint"
	MsgTimerBtnMute         MsgKey = "timer_btn_mute"
	MsgTimerBtnUnmute       MsgKey = "timer_btn_unmute"
	MsgTimerBtnDelete       MsgKey = "timer_btn_delete"
	MsgTimerIDLabel         MsgKey = "timer_id_label"
	MsgTimerScheduledLabel  MsgKey = "timer_scheduled_label"
	MsgTimerFailedSuffix    MsgKey = "timer_failed_suffix"
	MsgCommandsTagAgent     MsgKey = "commands_tag_agent"
	MsgCommandsTagShell     MsgKey = "commands_tag_shell"
	MsgUpgradeTimeoutSuffix MsgKey = "upgrade_timeout_suffix"

	MsgCronScheduleLabel MsgKey = "cron_schedule_label"
	MsgCronNextRunLabel  MsgKey = "cron_next_run_label"
	MsgCronLastRunLabel  MsgKey = "cron_last_run_label"

	MsgPermBtnAllow    MsgKey = "perm_btn_allow"
	MsgPermBtnDeny     MsgKey = "perm_btn_deny"
	MsgPermBtnAllowAll MsgKey = "perm_btn_allow_all"
	MsgPermCardTitle   MsgKey = "perm_card_title"
	MsgPermCardBody    MsgKey = "perm_card_body"
	MsgPermCardNote    MsgKey = "perm_card_note"

	MsgAskQuestionTitle     MsgKey = "ask_question_title"
	MsgAskQuestionSelect    MsgKey = "ask_question_select"
	MsgAskQuestionNote      MsgKey = "ask_question_note"
	MsgAskQuestionNoteMulti MsgKey = "ask_question_note_multi"
	MsgAskQuestionMulti     MsgKey = "ask_question_multi"
	MsgAskQuestionPrompt    MsgKey = "ask_question_prompt"
	MsgAskQuestionAnswered  MsgKey = "ask_question_answered"
	MsgAskQuestionStale     MsgKey = "ask_question_stale"

	MsgCommandsTitle        MsgKey = "commands_title"
	MsgCommandsEmpty        MsgKey = "commands_empty"
	MsgCommandsHint         MsgKey = "commands_hint"
	MsgCommandsUsage        MsgKey = "commands_usage"
	MsgCommandsAddUsage     MsgKey = "commands_add_usage"
	MsgCommandsAddExecUsage MsgKey = "commands_addexec_usage"
	MsgCommandsAdded        MsgKey = "commands_added"
	MsgCommandsExecAdded    MsgKey = "commands_exec_added"
	MsgCommandsAddExists    MsgKey = "commands_add_exists"
	MsgCommandsDelUsage     MsgKey = "commands_del_usage"
	MsgCommandsDeleted      MsgKey = "commands_deleted"
	MsgCommandsNotFound     MsgKey = "commands_not_found"

	MsgCommandExecTimeout MsgKey = "command_exec_timeout"
	MsgCommandExecError   MsgKey = "command_exec_error"
	MsgCommandExecSuccess MsgKey = "command_exec_success"

	MsgSkillsTitle            MsgKey = "skills_title"
	MsgSkillsEmpty            MsgKey = "skills_empty"
	MsgSkillsHint             MsgKey = "skills_hint"
	MsgSkillsTelegramMenuHint MsgKey = "skills_telegram_menu_hint"

	MsgConfigTitle        MsgKey = "config_title"
	MsgConfigHint         MsgKey = "config_hint"
	MsgConfigGetUsage     MsgKey = "config_get_usage"
	MsgConfigSetUsage     MsgKey = "config_set_usage"
	MsgConfigUpdated      MsgKey = "config_updated"
	MsgConfigKeyNotFound  MsgKey = "config_key_not_found"
	MsgConfigReloaded     MsgKey = "config_reloaded"
	MsgDisplayTitle       MsgKey = "display_title"
	MsgDisplayStatus      MsgKey = "display_status"
	MsgDisplayDescription MsgKey = "display_description"
	MsgDisplayLegacy      MsgKey = "display_legacy"
	MsgDisplayRich        MsgKey = "display_rich"
	MsgDisplayReset       MsgKey = "display_reset"
	MsgDisplayUsage       MsgKey = "display_usage"
	MsgDisplaySaved       MsgKey = "display_saved"
	MsgDisplaySaveFailed  MsgKey = "display_save_failed"
	MsgReplyCompletedAt   MsgKey = "reply_completed_at"
	MsgRichProvider       MsgKey = "rich_provider"
	MsgRichEffort         MsgKey = "rich_effort"
	MsgRichEnded          MsgKey = "rich_ended"
	MsgRichAverage        MsgKey = "rich_average"

	MsgDoctorRunning MsgKey = "doctor_running"
	MsgDoctorTitle   MsgKey = "doctor_title"
	MsgDoctorSummary MsgKey = "doctor_summary"

	MsgRestarting       MsgKey = "restarting"
	MsgRestartSuccess   MsgKey = "restart_success"
	MsgRestartFailed    MsgKey = "restart_failed"
	MsgUpgradeActivated MsgKey = "upgrade_activated"

	MsgUpgradeChecking        MsgKey = "upgrade_checking"
	MsgUpgradeUpToDate        MsgKey = "upgrade_up_to_date"
	MsgUpgradeAvailable       MsgKey = "upgrade_available"
	MsgUpgradeDownloading     MsgKey = "upgrade_downloading"
	MsgUpgradeSuccess         MsgKey = "upgrade_success"
	MsgUpgradeDevBuild        MsgKey = "upgrade_dev_build"
	MsgUpgradeUsage           MsgKey = "upgrade_usage"
	MsgUpgradeAuthChoose      MsgKey = "upgrade_auth_choose"
	MsgUpgradeAuthCurrent     MsgKey = "upgrade_auth_current"
	MsgUpgradeAnonymous       MsgKey = "upgrade_auth_anonymous"
	MsgUpgradeToken           MsgKey = "upgrade_auth_token"
	MsgUpgradeClearToken      MsgKey = "upgrade_auth_clear"
	MsgUpgradeCheckButton     MsgKey = "upgrade_check_button"
	MsgUpgradeInstallButton   MsgKey = "upgrade_install_button"
	MsgUpgradeAuthFailed      MsgKey = "upgrade_auth_failed"
	MsgUpgradeAuthUsage       MsgKey = "upgrade_auth_usage"
	MsgUpgradeAuthUnsupported MsgKey = "upgrade_auth_unsupported"
	MsgUpgradeTokenHint       MsgKey = "upgrade_token_hint"
	MsgUpgradeTokenSave       MsgKey = "upgrade_token_save"
	MsgRelayPairNotFound      MsgKey = "relay_pair_not_found"
	MsgRelayPairRefresh       MsgKey = "relay_pair_refresh"
	MsgUpgradeURLChecking     MsgKey = "upgrade_url_checking"

	MsgWebNotSupported MsgKey = "web_not_supported"
	MsgWebNotEnabled   MsgKey = "web_not_enabled"
	MsgWebSetupSuccess MsgKey = "web_setup_success"
	MsgWebNeedRestart  MsgKey = "web_need_restart"
	MsgWebStatus       MsgKey = "web_status"

	MsgAliasEmpty      MsgKey = "alias_empty"
	MsgAliasListHeader MsgKey = "alias_list_header"
	MsgAliasAdded      MsgKey = "alias_added"
	MsgAliasDeleted    MsgKey = "alias_deleted"
	MsgAliasNotFound   MsgKey = "alias_not_found"
	MsgAliasUsage      MsgKey = "alias_usage"

	MsgNewSessionCreated      MsgKey = "new_session_created"
	MsgNewSessionCreatedName  MsgKey = "new_session_created_name"
	MsgSessionAutoResetIdle   MsgKey = "session_auto_reset_idle"
	MsgSessionClosingGraceful MsgKey = "session_closing_graceful"

	MsgDeleteUsage              MsgKey = "delete_usage"
	MsgDeleteSuccess            MsgKey = "delete_success"
	MsgDeleteActiveDenied       MsgKey = "delete_active_denied"
	MsgDeleteNotSupported       MsgKey = "delete_not_supported"
	MsgDeleteModeTitle          MsgKey = "delete_mode_title"
	MsgDeleteModeSelect         MsgKey = "delete_mode_select"
	MsgDeleteModeSelected       MsgKey = "delete_mode_selected"
	MsgDeleteModeSelectedCount  MsgKey = "delete_mode_selected_count"
	MsgDeleteModeDeleteSelected MsgKey = "delete_mode_delete_selected"
	MsgDeleteModeCancel         MsgKey = "delete_mode_cancel"
	MsgDeleteModeConfirmTitle   MsgKey = "delete_mode_confirm_title"
	MsgDeleteModeConfirmButton  MsgKey = "delete_mode_confirm_button"
	MsgDeleteModeBackButton     MsgKey = "delete_mode_back_button"
	MsgDeleteModeEmptySelection MsgKey = "delete_mode_empty_selection"
	MsgDeleteModeResultTitle    MsgKey = "delete_mode_result_title"
	MsgDeleteModeDeletingTitle  MsgKey = "delete_mode_deleting_title"
	MsgDeleteModeDeletingBody   MsgKey = "delete_mode_deleting_body"
	MsgDeleteModeMissingSession MsgKey = "delete_mode_missing_session"

	MsgSwitchSuccess   MsgKey = "switch_success"
	MsgSwitchNoMatch   MsgKey = "switch_no_match"
	MsgSwitchNoSession MsgKey = "switch_no_session"

	MsgCommandTimeout MsgKey = "command_timeout"

	MsgBannedWordBlocked MsgKey = "banned_word_blocked"
	MsgCommandDisabled   MsgKey = "command_disabled"
	MsgAdminRequired     MsgKey = "admin_required"
	MsgRateLimited       MsgKey = "rate_limited"
	MsgPsSent            MsgKey = "ps_sent"
	MsgPsSendFailed      MsgKey = "ps_send_failed"
	MsgPsEmpty           MsgKey = "ps_empty"
	MsgPsNoSession       MsgKey = "ps_no_session"

	MsgWhoamiTitle     MsgKey = "whoami_title"
	MsgWhoamiCardTitle MsgKey = "whoami_card_title"
	MsgWhoamiName      MsgKey = "whoami_name"
	MsgWhoamiPlatform  MsgKey = "whoami_platform"
	MsgWhoamiUsage     MsgKey = "whoami_usage"

	MsgRelayNoBinding     MsgKey = "relay_no_binding"
	MsgRelayBound         MsgKey = "relay_bound"
	MsgRelayBindRemoved   MsgKey = "relay_bind_removed"
	MsgRelayBindNotFound  MsgKey = "relay_bind_not_found"
	MsgRelayBindSuccess   MsgKey = "relay_bind_success"
	MsgRelayUsage         MsgKey = "relay_usage"
	MsgRelayNotAvailable  MsgKey = "relay_not_available"
	MsgRelayUnbound       MsgKey = "relay_unbound"
	MsgRelayBindSelf      MsgKey = "relay_bind_self"
	MsgRelayNotFound      MsgKey = "relay_not_found"
	MsgRelayNoTarget      MsgKey = "relay_no_target"
	MsgRelaySetupHint     MsgKey = "relay_setup_hint"
	MsgRelaySetupOK       MsgKey = "relay_setup_ok"
	MsgRelaySetupExists   MsgKey = "relay_setup_exists"
	MsgRelaySetupNoMemory MsgKey = "relay_setup_no_memory"
	MsgSetupNative        MsgKey = "setup_native"
	MsgCronSetupOK        MsgKey = "cron_setup_ok"

	MsgSearchUsage    MsgKey = "search_usage"
	MsgSearchError    MsgKey = "search_error"
	MsgSearchNoResult MsgKey = "search_no_result"
	MsgSearchResult   MsgKey = "search_result"
	MsgSearchHint     MsgKey = "search_hint"

	MsgBuiltinCmdNew       MsgKey = "new"
	MsgBuiltinCmdList      MsgKey = "list"
	MsgBuiltinCmdSearch    MsgKey = "search"
	MsgBuiltinCmdSwitch    MsgKey = "switch"
	MsgBuiltinCmdDelete    MsgKey = "delete"
	MsgBuiltinCmdName      MsgKey = "name"
	MsgBuiltinCmdCurrent   MsgKey = "current"
	MsgBuiltinCmdHistory   MsgKey = "history"
	MsgBuiltinCmdProvider  MsgKey = "provider"
	MsgBuiltinCmdMemory    MsgKey = "memory"
	MsgBuiltinCmdAllow     MsgKey = "allow"
	MsgBuiltinCmdModel     MsgKey = "model"
	MsgBuiltinCmdReasoning MsgKey = "reasoning"
	MsgBuiltinCmdMode      MsgKey = "mode"
	MsgBuiltinCmdLang      MsgKey = "lang"
	MsgBuiltinCmdQuiet     MsgKey = "quiet"
	MsgBuiltinCmdCompress  MsgKey = "compress"
	MsgBuiltinCmdStop      MsgKey = "stop"
	MsgBuiltinCmdCron      MsgKey = "cron"
	MsgBuiltinCmdCommands  MsgKey = "commands"
	MsgBuiltinCmdAlias     MsgKey = "alias"
	MsgBuiltinCmdSkills    MsgKey = "skills"
	MsgBuiltinCmdConfig    MsgKey = "config"
	MsgBuiltinCmdDoctor    MsgKey = "doctor"
	MsgBuiltinCmdUpgrade   MsgKey = "upgrade"
	MsgBuiltinCmdRestart   MsgKey = "restart"
	MsgBuiltinCmdStatus    MsgKey = "status"
	MsgBuiltinCmdUsage     MsgKey = "usage"
	MsgBuiltinCmdVersion   MsgKey = "version"
	MsgBuiltinCmdHelp      MsgKey = "help"
	MsgBuiltinCmdBind      MsgKey = "bind"
	MsgBuiltinCmdShell     MsgKey = "shell"
	MsgBuiltinCmdDir       MsgKey = "dir"
	MsgBuiltinCmdDiff      MsgKey = "diff"
	MsgBuiltinCmdPs        MsgKey = "ps"

	MsgDiffEmpty       MsgKey = "diff_empty"
	MsgDiffNoDiff2HTML MsgKey = "diff_no_diff2html"

	MsgDirChanged          MsgKey = "dir_changed"
	MsgDirCurrent          MsgKey = "dir_current"
	MsgDirReset            MsgKey = "dir_reset"
	MsgDirUsage            MsgKey = "dir_usage"
	MsgDirNotSupported     MsgKey = "dir_not_supported"
	MsgDirInvalidPath      MsgKey = "dir_invalid_path"
	MsgDirHistoryTitle     MsgKey = "dir_history_title"
	MsgDirHistoryHint      MsgKey = "dir_history_hint"
	MsgDirInvalidIndex     MsgKey = "dir_invalid_index"
	MsgDirNoHistory        MsgKey = "dir_no_history"
	MsgDirNoPrevious       MsgKey = "dir_no_previous"
	MsgDirCardTitle        MsgKey = "dir_card_title"
	MsgDirCardPageHint     MsgKey = "dir_card_page_hint"
	MsgDirCardEmptyHistory MsgKey = "dir_card_empty_history"
	MsgDirCardReset        MsgKey = "dir_card_reset"
	MsgDirCardPrev         MsgKey = "dir_card_prev"
	MsgDirListTitle        MsgKey = "dir_list_title"
	MsgDirListPath         MsgKey = "dir_list_path"
	MsgDirListParent       MsgKey = "dir_list_parent"
	MsgDirListHome         MsgKey = "dir_list_home"
	MsgDirListPrev         MsgKey = "dir_list_prev"
	MsgDirListNext         MsgKey = "dir_list_next"
	MsgDirListSwitch       MsgKey = "dir_list_switch"
	MsgDirListPageHint     MsgKey = "dir_list_page_hint"
	MsgDirListEmpty        MsgKey = "dir_list_empty"
	MsgDirListReadFailed   MsgKey = "dir_list_read_failed"
	MsgDirListUsage        MsgKey = "dir_list_usage"
	MsgDirListTextHint     MsgKey = "dir_list_text_hint"
	MsgShow                MsgKey = "show"
	MsgShowUsage           MsgKey = "show_usage"
	MsgShowParseError      MsgKey = "show_parse_error"
	MsgShowNotFound        MsgKey = "show_not_found"
	MsgShowDirWithLocation MsgKey = "show_dir_with_location"
	MsgShowReadFailed      MsgKey = "show_read_failed"

	// Multi-workspace messages
	MsgWsNotEnabled             MsgKey = "ws_not_enabled"
	MsgWsNoBinding              MsgKey = "ws_no_binding"
	MsgWsInfo                   MsgKey = "ws_info"
	MsgWsInfoShared             MsgKey = "ws_info_shared"
	MsgWsUsage                  MsgKey = "ws_usage"
	MsgWsInitUsage              MsgKey = "ws_init_usage"
	MsgWsBindUsage              MsgKey = "ws_bind_usage"
	MsgWsBindSuccess            MsgKey = "ws_bind_success"
	MsgWsBindNotFound           MsgKey = "ws_bind_not_found"
	MsgWsRouteUsage             MsgKey = "ws_route_usage"
	MsgWsRouteSuccess           MsgKey = "ws_route_success"
	MsgWsRouteAbsoluteRequired  MsgKey = "ws_route_absolute_required"
	MsgWsRouteNotFound          MsgKey = "ws_route_not_found"
	MsgWsRouteNotDirectory      MsgKey = "ws_route_not_directory"
	MsgWsUnbindSuccess          MsgKey = "ws_unbind_success"
	MsgWsListEmpty              MsgKey = "ws_list_empty"
	MsgWsListTitle              MsgKey = "ws_list_title"
	MsgWsSharedNoBinding        MsgKey = "ws_shared_no_binding"
	MsgWsSharedUsage            MsgKey = "ws_shared_usage"
	MsgWsSharedBindSuccess      MsgKey = "ws_shared_bind_success"
	MsgWsSharedRouteSuccess     MsgKey = "ws_shared_route_success"
	MsgWsSharedUnbindSuccess    MsgKey = "ws_shared_unbind_success"
	MsgWsSharedListEmpty        MsgKey = "ws_shared_list_empty"
	MsgWsSharedListTitle        MsgKey = "ws_shared_list_title"
	MsgWsSharedOnlyHint         MsgKey = "ws_shared_only_hint"
	MsgWsNotFoundHint           MsgKey = "ws_not_found_hint"
	MsgWsNotFoundHintGitOnly    MsgKey = "ws_not_found_hint_git_only"
	MsgWsResolutionError        MsgKey = "ws_resolution_error"
	MsgWsCloneProgress          MsgKey = "ws_clone_progress"
	MsgWsCloneSuccess           MsgKey = "ws_clone_success"
	MsgWsCloneFailed            MsgKey = "ws_clone_failed"
	MsgWsInitDirNotFound        MsgKey = "ws_init_dir_not_found"
	MsgWsInitInvalidTarget      MsgKey = "ws_init_invalid_target"
	MsgWsInitLocalPathsDisabled MsgKey = "ws_init_local_paths_disabled"
	MsgBackgroundAutoDenied     MsgKey = "background_auto_denied"

	// Attention-notify alerts (optional feature). These are extra short
	// messages sent so the user's device rings on platforms that stay silent
	// for card edits and reactions (e.g. Feishu). See core/attention_notify.go.
	MsgAttentionTurnComplete      MsgKey = "attention_turn_complete"
	MsgAttentionWorkCard          MsgKey = "attention_work_card"
	MsgAutoRetryTitle             MsgKey = "auto_retry_title"
	MsgAutoRetryOn                MsgKey = "auto_retry_on"
	MsgAutoRetryOff               MsgKey = "auto_retry_off"
	MsgAutoRetryRefresh           MsgKey = "auto_retry_refresh"
	MsgAutoRetryStatus            MsgKey = "auto_retry_status"
	MsgAutoRetryUsage             MsgKey = "auto_retry_usage"
	MsgAutoRetryCount             MsgKey = "auto_retry_count"
	MsgAutoRetryNext              MsgKey = "auto_retry_next"
	MsgAutoRetryScheduled         MsgKey = "auto_retry_scheduled"
	MsgAutoRetryExhausted         MsgKey = "auto_retry_exhausted"
	MsgAutoRetryPrompt            MsgKey = "auto_retry_prompt"
	MsgAutoRetryUnavailable       MsgKey = "auto_retry_unavailable"
	MsgAutoRetryNotReady          MsgKey = "auto_retry_not_ready"
	MsgBuiltinCmdAutoRetry        MsgKey = "autoretry"
	MsgNotifyTitle                MsgKey = "notify_title"
	MsgNotifyStatus               MsgKey = "notify_status"
	MsgNotifyOn                   MsgKey = "notify_on"
	MsgNotifyOff                  MsgKey = "notify_off"
	MsgNotifyUsage                MsgKey = "notify_usage"
	MsgNotifySaved                MsgKey = "notify_saved"
	MsgNotifySaveFailed           MsgKey = "notify_save_failed"
	MsgNotifyTriggerTurnComplete  MsgKey = "notify_trigger_turn_complete"
	MsgNotifyTriggerQuestion      MsgKey = "notify_trigger_question"
	MsgNotifyTriggerPermission    MsgKey = "notify_trigger_permission"
	MsgNotifyTriggerError         MsgKey = "notify_trigger_error"
	MsgNotifyTriggerInterrupted   MsgKey = "notify_trigger_interrupted"
	MsgNotifyStateLine            MsgKey = "notify_state_line"
	MsgNotifyStateOn              MsgKey = "notify_state_on"
	MsgNotifyStateOff             MsgKey = "notify_state_off"
	MsgNotifyTriggersLabel        MsgKey = "notify_triggers_label"
	MsgNotifyTriggersPlaceholder  MsgKey = "notify_triggers_placeholder"
	MsgNotifySave                 MsgKey = "notify_save"
	MsgNotifyAllOn                MsgKey = "notify_all_on"
	MsgNotifyAllOff               MsgKey = "notify_all_off"
	MsgNotifyClose                MsgKey = "notify_close"
	MsgNotifyMentionHint          MsgKey = "notify_mention_hint"
	MsgBuiltinCmdNotify           MsgKey = "notify"
	MsgBuiltinCmdRelay            MsgKey = "relay"
	MsgRelayLiveTitle             MsgKey = "relay_live_title"
	MsgRelayLiveOn                MsgKey = "relay_live_on"
	MsgRelayLiveOff               MsgKey = "relay_live_off"
	MsgRelayLiveStatus            MsgKey = "relay_live_status"
	MsgRelayLiveUsage             MsgKey = "relay_live_usage"
	MsgRelayLiveSaved             MsgKey = "relay_live_saved"
	MsgRelayLiveBusy              MsgKey = "relay_live_busy"
	MsgRelayLiveInterrupted       MsgKey = "relay_live_interrupted"
	MsgRelayLiveWaiting           MsgKey = "relay_live_waiting"
	MsgRelayLiveReceived          MsgKey = "relay_live_received"
	MsgRelayLivePrivateOnly       MsgKey = "relay_live_private_only"
	MsgRelayLiveBindUsage         MsgKey = "relay_live_bind_usage"
	MsgRelayLiveBindings          MsgKey = "relay_live_bindings"
	MsgRelayLiveBound             MsgKey = "relay_live_bound"
	MsgRelayLiveUnbound           MsgKey = "relay_live_unbound"
	MsgRelayLiveInboxSaved        MsgKey = "relay_live_inbox_saved"
	MsgRelayLiveNeedInbox         MsgKey = "relay_live_need_inbox"
	MsgRelayLiveNotBound          MsgKey = "relay_live_not_bound"
	MsgAttentionBlockedPermission MsgKey = "attention_blocked_permission"
	MsgAttentionBlockedQuestion   MsgKey = "attention_blocked_question"
	MsgAttentionTurnFailed        MsgKey = "attention_turn_failed"
	MsgAttentionStartFailed       MsgKey = "attention_start_failed"
	MsgAttentionSendFailed        MsgKey = "attention_send_failed"
	MsgAttentionIdleTimeout       MsgKey = "attention_idle_timeout"
	MsgAttentionTurnTimeout       MsgKey = "attention_turn_timeout"
	MsgAttentionProcessExited     MsgKey = "attention_process_exited"
	MsgAttentionStopped           MsgKey = "attention_stopped"
	MsgAttentionDeliveryFailed    MsgKey = "attention_delivery_failed"

	// Agent system-prompt tool sections (Issue #1655). These are appended
	// to the agent's own system prompt by core/interfaces.go AgentSystemPromptForLang
	// so that operators running cc-connect with language="zh" see the
	// send / cron / timer / relay tool documentation in their native
	// language. Translation coverage is en + zh for this PR; additional
	// languages fall back to en automatically.
	MsgAgentSendToolPrompt  MsgKey = "agent_send_tool_prompt"
	MsgAgentCronToolPrompt  MsgKey = "agent_cron_tool_prompt"
	MsgAgentTimerToolPrompt MsgKey = "agent_timer_tool_prompt"
	MsgAgentRelayToolPrompt MsgKey = "agent_relay_tool_prompt"
)

const (
	MsgRelayTaskNotice  MsgKey = "relay_task_notice"
	MsgRelayTaskQuery   MsgKey = "relay_task_query"
	MsgRelayTaskContext MsgKey = "relay_task_context"
)

const (
	MsgRelayCertificate       MsgKey = "relay_certificate"
	MsgRelayPeerTitle         MsgKey = "relay_peer_title"
	MsgRelayPeerCandidate     MsgKey = "relay_peer_candidate"
	MsgRelayPeerSetupRequired MsgKey = "relay_peer_setup_required"
	MsgRelayPeerSetupInvite   MsgKey = "relay_peer_setup_invite"
	MsgRelayPeerListen        MsgKey = "relay_peer_listen"
	MsgRelayPeerConnect       MsgKey = "relay_peer_connect"
	MsgRelayPeerInvite        MsgKey = "relay_peer_invite"
	MsgRelayPeerPermissions   MsgKey = "relay_peer_permissions"
	MsgRelayPeerShare         MsgKey = "relay_peer_share"
	MsgRelayPeerAlias         MsgKey = "relay_peer_alias"
	MsgRelayPeerAddress       MsgKey = "relay_peer_address"
	MsgRelayPeerConfirm       MsgKey = "relay_peer_confirm"
	MsgRelayPeerCancel        MsgKey = "relay_peer_cancel"
	MsgRelayPeerVerified      MsgKey = "relay_peer_verified"
	MsgRelayPeerPending       MsgKey = "relay_peer_pending"
	MsgRelayPeerInviteSent    MsgKey = "relay_peer_invitesent"
	MsgRelayPeerSecureCLI     MsgKey = "relay_peer_securecli"
	MsgRelayPeerFormExpired   MsgKey = "relay_peer_formexpired"
)

const (
	MsgRelayPeerOnline               MsgKey = "relay_peer_online"
	MsgRelayPeerOffline              MsgKey = "relay_peer_offline"
	MsgRelayPeerApprovalUsage        MsgKey = "relay_peer_approval_usage"
	MsgRelayPeerOwner                MsgKey = "relay_peer_owner"
	MsgRelayPeerRequestID            MsgKey = "relay_peer_request_id"
	MsgRelayPeerInvalidField         MsgKey = "relay_peer_invalid_field"
	MsgRelayPeerInvalidAlias         MsgKey = "relay_peer_invalid_alias"
	MsgRelayPeerDecision             MsgKey = "relay_peer_decision"
	MsgRelayPeerPort                 MsgKey = "relay_peer_port"
	MsgRelayPeerMode                 MsgKey = "relay_peer_mode"
	MsgRelayPeerUnknown              MsgKey = "relay_peer_unknown"
	MsgRelayInstanceUnavailable      MsgKey = "relay_instance_unavailable"
	MsgRelayActionChanged            MsgKey = "relay_action_changed"
	MsgRelayCheckStatus              MsgKey = "relay_check_status"
	MsgRelayAlreadyPaired            MsgKey = "relay_error_already_paired"
	MsgRelaySelectProjects           MsgKey = "relay_select_projects"
	MsgRelayAddProjectsLimit         MsgKey = "relay_add_projects_limit"
	MsgRelayBatchDirectionsLimit     MsgKey = "relay_batch_directions_limit"
	MsgRelaySharingCount             MsgKey = "relay_sharing_count"
	MsgRelayNoBindingChanges         MsgKey = "relay_no_binding_changes"
	MsgRelayRequestBusy              MsgKey = "relay_request_busy"
	MsgRelayLocalInput               MsgKey = "relay_local_input"
	MsgRelayStateApproved            MsgKey = "relay_state_approved"
	MsgRelayStateRejected            MsgKey = "relay_state_rejected"
	MsgRelayStatePending             MsgKey = "relay_state_pending"
	MsgRelayStateAllocated           MsgKey = "relay_state_allocated"
	MsgRelayStateSubmitting          MsgKey = "relay_state_submitting"
	MsgRelayStateAccepted            MsgKey = "relay_state_accepted"
	MsgRelayStateRunning             MsgKey = "relay_state_running"
	MsgRelayStateChildren            MsgKey = "relay_state_waiting_children"
	MsgRelayStateCompleted           MsgKey = "relay_state_completed"
	MsgRelayStateInterrupted         MsgKey = "relay_state_interrupted"
	MsgRelayStateUnknown             MsgKey = "relay_state_unknown"
	MsgRelayStateFailedBeforeExec    MsgKey = "relay_state_failed_before_exec"
	MsgRelayStateFenced              MsgKey = "relay_state_fenced"
	MsgRelayStateStopRequested       MsgKey = "relay_state_stop_requested"
	MsgRelayStateAwaitingCertificate MsgKey = "relay_state_awaiting_certificate"
	MsgRelayStateReady               MsgKey = "relay_state_ready"
	MsgRelayStateRenewalFailed       MsgKey = "relay_state_renewal_failed"
	MsgRelayStateExpired             MsgKey = "relay_state_expired"
)

var messages = map[MsgKey]map[Language]string{
	"protect_client_denied": relayWords("This action is unavailable in this protected conversation. Check /protect, file size and the current task.", "本次受保护会话不允许此操作。请检查 /protect、文件大小和当前任务。", "本次受保護對話不允許這項操作。請檢查 /protect、檔案大小和目前的工作。", "この保護セッションでは利用できません。/protect、ファイルサイズ、現在のタスクを確認してください。", "Acción no disponible en esta sesión protegida. Revisa /protect, el tamaño del archivo y la tarea actual."),
	"send_confirmed":        relayWords("Confirmed — %s", "已确认送达　%s", "已確認送達　%s", "配信確認済み　%s", "Entrega confirmada — %s"),
	"send_rejected":         relayWords("Failed — %s", "失败　%s", "失敗　%s", "送信失敗　%s", "Falló — %s"),
	"send_unconfirmed":      relayWords("Unconfirmed — %s", "结果未知　%s", "結果未知　%s", "結果未確認　%s", "Sin confirmar — %s"),
	"send_not_attempted":    relayWords("Not attempted — %s", "尚未尝试　%s", "尚未嘗試　%s", "未送信　%s", "Sin intentar — %s"),
	"protect_client_failed": relayWords("Delivery was not confirmed. Check this chat before retrying.", "未确认投递成功，重试前请先检查当前聊天。", "尚未確認傳送成功，重試前請查看目前的聊天。", "配信を確認できません。再試行前にこのチャットを確認してください。", "No se confirmó la entrega. Comprueba este chat antes de reintentar."),
	"protect_files":         relayWords("Send files", "文件回传", "檔案回傳", "ファイル送信", "Enviar archivos"),
	"protect_images":        relayWords("Send images", "图片回传", "圖片回傳", "画像送信", "Enviar imágenes"),
	"protect_media":         relayWords("Send audio and video", "音视频回传", "音訊與影片回傳", "音声と動画の送信", "Enviar audio y vídeo"),
	"protect_cron":          relayWords("Schedule prompts in this session", "本会话定时提问", "本對話排程提問", "この会話の予約プロンプト", "Programar consultas de esta sesión"),
	"protect_env":           relayWords("Hide existing .env at each root", "隐藏各目录根部已有的 .env", "隱藏各目錄根部已有的 .env", "各ルートの既存 .env を隠す", "Ocultar .env existente en cada raíz"),
	"protect_ro":            relayWords("Read only", "只读", "唯讀", "読み取り専用", "Solo lectura"),
	"protect_rw":            relayWords("Read and write", "读写", "讀寫", "読み書き", "Lectura y escritura"),
	"protect_mode":          relayWords("Native mode · %s · Change approvals with /mode", "原生权限 · %s · 用 /mode 修改审批规则", "原生權限 · %s · 使用 /mode 修改審批規則", "標準モード · %s · 承認の変更は /mode", "Modo nativo · %s · Cambia aprobaciones con /mode"),
	"protect_suspended":     relayWords("Some grants are suspended after a provider or directory change. Review and save to authorize again.", "供应商或目录已变更，部分授权已暂停。请重新选择并保存。", "供應商或目錄已變更，部分授權已暫停。請重新選擇並儲存。", "プロバイダーまたはディレクトリの変更により一部の許可を停止しました。選択して保存し直してください。", "Algunos permisos se han suspendido tras el cambio de proveedor o carpeta. Vuelve a seleccionarlos y guarda."),
	"protect_global_off":    relayWords("Attachment delivery is disabled for this instance. Project settings cannot override it.", "实例已关闭附件回传，项目设置无法开启。", "執行個體已關閉附件回傳，專案設定無法開啟。", "このインスタンスでは添付送信が無効です。プロジェクトから有効にできません。", "Los adjuntos están desactivados en esta instancia. El proyecto no puede habilitarlos."),
	"protect_local":         relayWords("Using this conversation’s grants", "当前采用本会话的授权", "目前採用本對話的授權", "この会話の許可を使用中", "Se usan los permisos de esta conversación"),
	"protect_inherited":     relayWords("Using project defaults", "当前采用项目默认授权", "目前採用專案預設授權", "プロジェクトの既定値を使用中", "Se usan los permisos del proyecto"),
	"protect_choices":       relayWords("Features and file protection", "功能与文件保护", "功能與檔案保護", "機能とファイル保護", "Funciones y protección de archivos"),
	"protect_dirs":          relayWords("Extra directories · one permission per name", "额外目录 · 每个目录只选一种权限", "額外目錄 · 每個目錄只選一種權限", "追加ディレクトリ · 各名前につき権限は一つ", "Carpetas adicionales · Un permiso por nombre"),
	"protect_no_dirs":       relayWords("No extra directories configured. The host administrator can set protect_directories.", "未配置额外目录。主机管理员可在项目中设置 protect_directories。", "未設定額外目錄。主機管理員可在專案中設定 protect_directories。", "追加ディレクトリなし。ホスト管理者が protect_directories を設定できます。", "Sin carpetas adicionales. El administrador puede configurar protect_directories."),
	"protect_scope":         relayWords("Apply to", "生效范围", "生效範圍", "適用範囲", "Aplicar a"),
	"protect_scope_session": relayWords("This conversation only", "仅当前会话", "僅目前對話", "この会話のみ", "Solo esta conversación"),
	"protect_project":       relayWords("Project defaults", "项目长期默认值", "專案長期預設值", "プロジェクトの既定値", "Valores predeterminados del proyecto"),
	"protect_save_access":   relayWords("Save permissions", "保存授权", "儲存授權", "権限を保存", "Guardar permisos"),
	"protect_defaults":      relayWords("Restore defaults", "恢复默认", "還原預設", "既定値に戻す", "Restaurar valores"),
	"protect_inherit":       relayWords("Use project defaults", "跟随项目设置", "跟隨專案設定", "プロジェクト設定に従う", "Usar valores del proyecto"),
	"protect_cron_scope":    relayWords("If the grant scope or provider changes, scheduled prompts may pause. Check the schedule before recreating them.", "切换授权范围或供应商后，原有定时提问可能暂停。请先核对任务，再按需重建。", "切換授權範圍或供應商後，原有排程提問可能暫停。請先核對任務，再視需要重建。", "許可範囲やプロバイダーを変更すると、予約プロンプトが停止する場合があります。再作成の前に予約を確認してください。", "Al cambiar el alcance del permiso o el proveedor, las consultas programadas pueden pausarse. Revisa las tareas antes de volver a crearlas."),
	"protect_cron_conflict": relayWords("This request ID is already in use for a different scheduled task.", "该请求标识已用于其他定时任务。", "此請求識別碼已用於其他排程任務。", "このリクエスト ID は別の予約タスクで使用されています。", "Este ID de solicitud ya se usó para otra tarea programada."),
	"protect_bound":         relayWords("Delivery is restricted to this chat. Selected directories appear under /run/cc-shares. Readable files may be sent to the provider.", "仅回传到当前聊天。额外目录位于 /run/cc-shares。供应商可能收到可读文件的内容。", "僅回傳到目前聊天。額外目錄位於 /run/cc-shares。供應商可能收到可讀檔案的內容。", "送信先はこのチャットのみ。追加ディレクトリは /run/cc-shares にあります。読める内容はプロバイダーに送られる場合があります。", "Solo se envía a este chat. Las carpetas se montan en /run/cc-shares. El proveedor puede recibir su contenido."),
	"protect_text_access":   relayWords("Replace grants with /protect set %s session files,images,media - · session/project · comma-separated features and directories · use - for none", "用 /protect set %s session files,images,media - 替换授权。范围选 session 或 project，功能和目录编号各用逗号分隔，空项填 -。", "用 /protect set %s session files,images,media - 取代授權。範圍選 session 或 project，功能和目錄編號各用逗號分隔，空項填 -。", "/protect set %s session files,images,media - で置換。範囲は session または project、機能とディレクトリはカンマ区切り。なしは -。", "Sustituye permisos con /protect set %s session files,images,media - · session/project · listas separadas por comas · usa - para ninguna"),
	"protect_access_saved":  relayWords("Saved. New permissions apply on the next turn.", "已保存，下一轮任务使用新授权。", "已儲存，下一輪工作使用新授權。", "保存しました。次のターンから適用します。", "Guardado. Se aplica en el siguiente turno."),
	"protect_cancelled":     relayWords("No changes saved.", "未更改授权。", "未變更授權。", "変更を保存しませんでした。", "No se guardaron cambios."),
	"protect_tools_ok":      relayWords("Available · %s", "环境可用 · %s", "環境可用 · %s", "利用可能 · %s", "Disponibles · %s"),
	"protect_tools_outside": relayWords("Only on host PATH · %s", "仅宿主机 PATH 可见 · %s", "僅主機 PATH 可見 · %s", "ホストの PATH のみ · %s", "Solo en el PATH del sistema · %s"),
	"protect_tools_missing": relayWords("Not found on either PATH · %s", "两侧 PATH 均未找到 · %s", "兩側 PATH 均找不到 · %s", "両方の PATH にありません · %s", "Fuera de ambos PATH · %s"),
	MsgProtectState: {
		LangEnglish:            "Startup blocked. The project state file could not be read. Restore a valid copy before retrying.",
		LangChinese:            "已阻止启动。项目状态文件无法读取，请恢复有效的状态文件后重试。",
		LangTraditionalChinese: "已阻止啟動。專案狀態檔無法讀取，請還原有效的狀態檔後重試。",
		LangJapanese:           "起動を停止しました。プロジェクトの状態ファイルを読み込めません。正常なファイルを復元してください。",
		LangSpanish:            "Inicio bloqueado. Restaura una copia válida del archivo de estado del proyecto.",
	},
	MsgProtectPlatform: {
		LangEnglish:            "Startup blocked. Credential protection requires Linux.",
		LangChinese:            "已阻止启动。当前凭据保护需要 Linux 系统。",
		LangTraditionalChinese: "已阻止啟動。目前的憑證保護需要 Linux 系統。",
		LangJapanese:           "起動を停止しました。認証情報の保護には Linux が必要です。",
		LangSpanish:            "Inicio bloqueado. La protección de credenciales requiere Linux.",
	},
	MsgProtectNamespaces: {
		LangEnglish:            "Startup blocked. The Linux namespace probe failed. Ask the host administrator to check user namespaces and container policy.",
		LangChinese:            "已阻止启动。Linux 命名空间检查失败，请联系主机管理员检查用户命名空间和容器策略。",
		LangTraditionalChinese: "已阻止啟動。Linux 命名空間檢查失敗，請聯絡主機管理員檢查使用者命名空間和容器政策。",
		LangJapanese:           "起動を停止しました。Linux 名前空間の確認に失敗しました。管理者にユーザー名前空間とコンテナのポリシーの確認を依頼してください。",
		LangSpanish:            "Inicio bloqueado. Pide al administrador que revise los espacios de nombres de usuario de Linux y la política del contenedor.",
	},
	MsgProtectMissing: {
		LangEnglish:            "Protection requested. Startup blocked because Bubblewrap (bwrap) is missing. Open /protect to set it up.",
		LangChinese:            "已请求保护。缺少 Bubblewrap（bwrap），已阻止启动。可在 /protect 中处理。",
		LangTraditionalChinese: "已請求保護。缺少 Bubblewrap（bwrap），已阻止啟動。可在 /protect 中處理。",
		LangJapanese:           "保護が要求されました。Bubblewrap（bwrap）がないため起動を停止しました。/protect で設定できます。",
		LangSpanish:            "Protección solicitada. Inicio bloqueado porque falta Bubblewrap (bwrap). Abre /protect para configurarlo.",
	},
	MsgProtectUnsafe: {
		LangEnglish:            "Startup blocked. Check the service PATH and bwrap permissions. Use a root-owned executable without setuid in a trusted system directory.",
		LangChinese:            "已阻止启动。请检查服务的 PATH 和 bwrap 权限。请使用可信系统目录中由 root 所有且未设置 setuid 的可执行文件。",
		LangTraditionalChinese: "已阻止啟動。請檢查服務的 PATH 和 bwrap 權限。請使用可信系統目錄中由 root 擁有且未設定 setuid 的執行檔。",
		LangJapanese:           "起動を停止しました。サービスの PATH と bwrap の権限を確認し、信頼できるシステムディレクトリで root 所有、setuid なしの実行ファイルを使ってください。",
		LangSpanish:            "Inicio bloqueado. Revisa el PATH del servicio y los permisos de bwrap. Usa un ejecutable de root sin setuid en un directorio de confianza.",
	},
	MsgProtectIncompatible: {
		LangEnglish:            "Startup blocked. Could not verify bwrap support for --bind-fd, --ro-bind-fd and --ro-bind-data. Install a compatible Bubblewrap release.",
		LangChinese:            "已阻止启动。无法确认 bwrap 支持 --bind-fd、--ro-bind-fd 和 --ro-bind-data，请安装兼容版本。",
		LangTraditionalChinese: "已阻止啟動。無法確認 bwrap 支援 --bind-fd、--ro-bind-fd 和 --ro-bind-data，請安裝相容版本。",
		LangJapanese:           "起動を停止しました。bwrap の --bind-fd、--ro-bind-fd、--ro-bind-data の対応を確認できません。対応版を導入してください。",
		LangSpanish:            "Inicio bloqueado. No se pudo verificar la compatibilidad de bwrap con --bind-fd, --ro-bind-fd y --ro-bind-data. Instala una versión compatible.",
	},
	MsgProtectIsolation: {
		LangEnglish:            "Startup blocked. Bubblewrap was found but the read-only isolation check failed. Check workspace mounts and container policy.",
		LangChinese:            "已阻止启动。已找到 Bubblewrap，但只读隔离检查失败，请检查工作区挂载和容器策略。",
		LangTraditionalChinese: "已阻止啟動。已找到 Bubblewrap，但唯讀隔離檢查失敗，請檢查工作區掛載和容器政策。",
		LangJapanese:           "起動を停止しました。Bubblewrap の読み取り専用テストに失敗しました。マウントとコンテナのポリシーを確認してください。",
		LangSpanish:            "Inicio bloqueado. Se encontró Bubblewrap pero falló la prueba de aislamiento de solo lectura. Revisa los montajes y la política del contenedor.",
	},
	MsgProtectInstallInfo: {
		LangEnglish:            "Use %s to install bubblewrap from the system repositories and recheck this project. All projects on this system can use the package. It adds no background service.",
		LangChinese:            "将通过 %s 从系统软件源安装 bubblewrap，并自动复检当前项目。同一系统上的项目可以共用，无需常驻服务。",
		LangTraditionalChinese: "將透過 %s 從系統軟體來源安裝 bubblewrap，並自動重新檢查目前專案。同一系統的專案可共用，無需常駐服務。",
		LangJapanese:           "%s でシステムのリポジトリから bubblewrap を導入し、このプロジェクトを再確認します。全プロジェクトで共有でき、常駐サービスは不要です。",
		LangSpanish:            "Se usará %s para instalar bubblewrap desde los repositorios del sistema y volver a comprobar el proyecto. Todos los proyectos podrán usarlo sin un servicio en segundo plano.",
	},
	MsgProtectInstall: {
		LangEnglish:            "Install and enable",
		LangChinese:            "自动安装并开启",
		LangTraditionalChinese: "自動安裝並啟用",
		LangJapanese:           "インストールして有効化",
		LangSpanish:            "Instalar y activar",
	},
	MsgProtectInstallCancelInfo: {
		LangEnglish:            "Cancel skips installation. New sessions stay blocked. Use /protect off to review disabling protection.",
		LangChinese:            "取消仅跳过安装，新会话仍受阻。可用 /protect off 查看关闭选项。",
		LangTraditionalChinese: "取消只會略過安裝，新工作階段仍會遭到阻擋。可用 /protect off 查看關閉選項。",
		LangJapanese:           "キャンセルするとインストールを見送ります。新しいセッションはブロックされたままです。解除は /protect off で確認できます。",
		LangSpanish:            "Cancelar omite la instalación. Las sesiones nuevas seguirán bloqueadas. Usa /protect off para revisar la desactivación.",
	},
	MsgProtectInstallSkipped: {
		LangEnglish:            "Installation skipped. Protection is still required. Reopen /protect to install.",
		LangChinese:            "已取消安装，仍要求保护。可重新打开 /protect 安装。",
		LangTraditionalChinese: "已取消安裝，仍要求保護。可重新開啟 /protect 安裝。",
		LangJapanese:           "インストールを見送りました。保護は引き続き必要です。再試行には /protect を開いてください。",
		LangSpanish:            "Instalación cancelada. La protección sigue siendo obligatoria. Abre /protect para instalar.",
	},
	MsgProtectInstallPermission: {
		LangEnglish:            "CC Connect lacks system installation privileges. Ask a host administrator to install bubblewrap, then reopen /protect.",
		LangChinese:            "CC Connect 没有安装系统软件的权限。请主机管理员安装 bubblewrap 后重新打开 /protect。",
		LangTraditionalChinese: "CC Connect 沒有安裝系統軟體的權限。請主機管理員安裝 bubblewrap 後重新開啟 /protect。",
		LangJapanese:           "CC Connect にインストール権限がありません。管理者に bubblewrap の導入を依頼してから /protect を開いてください。",
		LangSpanish:            "CC Connect no tiene permisos de instalación. Pide al administrador que instale bubblewrap y vuelve a abrir /protect.",
	},
	MsgProtectNoManager: {
		LangEnglish:            "No supported, trusted package manager was found. Ask a host administrator to install bubblewrap and reopen /protect.",
		LangChinese:            "未找到可用且可信的系统包管理器。请主机管理员安装 bubblewrap 后重新打开 /protect。",
		LangTraditionalChinese: "未找到可用且可信的系統套件管理器。請主機管理員安裝 bubblewrap 後重新開啟 /protect。",
		LangJapanese:           "信頼できる対応パッケージマネージャーがありません。管理者に bubblewrap の導入を依頼してから /protect を開いてください。",
		LangSpanish:            "No se encontró un gestor de paquetes compatible y fiable. Pide al administrador que instale bubblewrap y vuelve a abrir /protect.",
	},
	MsgProtectInstalling: {
		LangEnglish:            "Setting up Bubblewrap. The project will be checked again before starting any protected session.",
		LangChinese:            "正在准备安装 Bubblewrap，完成后将自动复检。通过检查后才能启动受保护会话。",
		LangTraditionalChinese: "正在準備安裝 Bubblewrap，完成後將自動重新檢查。通過檢查後才能啟動受保護的工作階段。",
		LangJapanese:           "Bubblewrap の導入を準備中です。再確認が完了するまで保護されたセッションは開始されません。",
		LangSpanish:            "Preparando la instalación de Bubblewrap. Se volverá a comprobar el proyecto antes de iniciar una sesión protegida.",
	},
	MsgProtectInstallBusy: {
		LangEnglish:            "A Bubblewrap installation is already running. Reopen /protect shortly to check this project.",
		LangChinese:            "本实例正在安装 Bubblewrap，请稍后打开 /protect 复检本项目。",
		LangTraditionalChinese: "本執行個體正在安裝 Bubblewrap，請稍後開啟 /protect 重新檢查本專案。",
		LangJapanese:           "Bubblewrap をインストール中です。しばらくしてから /protect で確認してください。",
		LangSpanish:            "Ya hay una instalación de Bubblewrap en curso. Vuelve a abrir /protect en unos momentos.",
	},
	MsgProtectInstallFailed: {
		LangEnglish:            "Could not confirm a complete Bubblewrap installation. Check package sources, permissions and locks, then retry with /protect.",
		LangChinese:            "未能确认 Bubblewrap 已完整安装。请检查系统软件源、安装权限和包管理器锁，再用 /protect 复检。",
		LangTraditionalChinese: "未能確認 Bubblewrap 已完整安裝。請檢查系統軟體來源、安裝權限和套件管理器鎖定狀態，再用 /protect 重新檢查。",
		LangJapanese:           "Bubblewrap のインストール完了を確認できません。リポジトリ、権限、ロックを確認して /protect で再試行してください。",
		LangSpanish:            "No se pudo confirmar la instalación completa de Bubblewrap. Comprueba los repositorios, permisos y bloqueos y reintenta con /protect.",
	},
	MsgProtectRecheck: {
		LangEnglish: "Recheck", LangChinese: "重新检查", LangTraditionalChinese: "重新檢查", LangJapanese: "再確認", LangSpanish: "Volver a comprobar",
	},
	MsgProtectInstallTimeout: {
		LangEnglish:            "Installation timed out. Check the package manager and reopen /protect to verify the result.",
		LangChinese:            "安装超时。请检查包管理器状态，再打开 /protect 确认结果。",
		LangTraditionalChinese: "安裝逾時。請檢查套件管理器狀態，再開啟 /protect 確認結果。",
		LangJapanese:           "インストールがタイムアウトしました。パッケージマネージャーを確認してから /protect を開いてください。",
		LangSpanish:            "La instalación agotó el tiempo de espera. Comprueba el gestor de paquetes y vuelve a abrir /protect.",
	},
	MsgProtectChecking: {
		LangEnglish:            "Checking protection. This card will update when finished.",
		LangChinese:            "正在处理凭据保护，完成后将更新此卡片。",
		LangTraditionalChinese: "正在處理憑證保護，完成後將更新此卡片。",
		LangJapanese:           "保護の設定を処理中です。完了後にこのカードを更新します。",
		LangSpanish:            "Comprobando la protección. Esta tarjeta se actualizará al terminar.",
	},
	"protect_title":                                   {LangEnglish: "Credential protection", LangChinese: "凭据保护", LangTraditionalChinese: "憑證保護", LangJapanese: "認証情報の保護", LangSpanish: "Protección de credenciales"},
	"protect_off":                                     {LangEnglish: "Credential protection is off", LangChinese: "凭据保护已关闭", LangTraditionalChinese: "憑證保護已關閉", LangJapanese: "認証情報の保護はオフです", LangSpanish: "Protección de credenciales desactivada"},
	"protect_on":                                      {LangEnglish: "Credential protection is on. Isolation check passed.", LangChinese: "凭据保护已开启，隔离检查已通过。", LangTraditionalChinese: "憑證保護已開啟，隔離檢查已通過。", LangJapanese: "認証情報の保護はオンです。隔離を確認しました。", LangSpanish: "Protección activada. Aislamiento verificado."},
	"protect_pending_on":                              {LangEnglish: "Protection requested. Current turns still use their previous permissions.", LangChinese: "已请求开启凭据保护，进行中的任务仍按原权限运行，结束后切换。", LangTraditionalChinese: "已要求開啟憑證保護，執行中的工作仍依原權限執行，結束後切換。", LangJapanese: "現在の処理の終了後に認証情報の保護を有効にします。", LangSpanish: "Protección solicitada. Los turnos actuales mantienen sus permisos hasta terminar."},
	"protect_pending_off":                             {LangEnglish: "Protection will turn off after current turns finish.", LangChinese: "凭据保护将在当前任务结束后关闭。", LangTraditionalChinese: "憑證保護將在目前工作結束後關閉。", LangJapanese: "現在の処理の終了後に保護を解除します。", LangSpanish: "La protección se desactivará al terminar los turnos actuales."},
	"protect_unavailable":                             {LangEnglish: "Protection requested. Startup blocked. Check Linux user namespaces, bubblewrap and project state.", LangChinese: "已请求保护，启动受阻。请检查 Linux 用户命名空间、bubblewrap 和项目状态文件。", LangTraditionalChinese: "已要求保護，啟動受阻。請檢查 Linux 使用者命名空間、bubblewrap 與專案狀態檔。", LangJapanese: "保護のため起動を停止しました。Linux のユーザー名前空間、bubblewrap、プロジェクト設定を確認してください。", LangSpanish: "Inicio bloqueado. Comprueba los espacios de nombres de Linux, bubblewrap y el estado del proyecto."},
	"protect_entrypoint":                              relayWords("The CLI failed its isolated --version check. Check its interpreter and dependencies or select the native executable.", "CLI 在隔离环境中运行 --version 失败。请检查解释器和依赖，或指定原生可执行文件。", "CLI 在隔離環境中執行 --version 失敗。請檢查直譯器和相依套件，或指定原生執行檔。", "隔離環境で CLI の --version を実行できません。インタープリターと依存関係を確認するか、ネイティブ実行ファイルを指定してください。", "La comprobación aislada de la CLI con --version falló. Revisa el intérprete y las dependencias o selecciona el ejecutable nativo."),
	"protect_unsupported":                             {LangEnglish: "Protection blocks startup with this agent or configuration.", LangChinese: "当前 Agent 或配置不支持凭据保护，已阻止启动。", LangTraditionalChinese: "目前 Agent 或設定不支援憑證保護，已阻止啟動。", LangJapanese: "このエージェントまたは設定では保護できないため起動を停止しました。", LangSpanish: "Inicio bloqueado. Agente o configuración incompatible."},
	"protect_provider":                                {LangEnglish: "Protection blocks startup. Select a supported HTTPS provider with an API key.", LangChinese: "凭据保护已阻止启动。请选择支持的 HTTPS 服务商并配置 API 密钥。", LangTraditionalChinese: "憑證保護已阻止啟動。請選擇支援的 HTTPS 服務商並設定 API 金鑰。", LangJapanese: "保護のため起動を停止しました。API キーを設定した HTTPS プロバイダーを選択してください。", LangSpanish: "Inicio bloqueado. Elige un proveedor HTTPS compatible con clave API."},
	"protect_workspace":                               {LangEnglish: "Protection blocks startup. Choose a dedicated code directory outside private data.", LangChinese: "凭据保护已阻止启动。请选择与敏感目录分开的代码工作区。", LangTraditionalChinese: "憑證保護已阻止啟動。請選擇與敏感目錄分開的程式碼工作區。", LangJapanese: "保護のため起動を停止しました。機密データとは別の作業ディレクトリを選択してください。", LangSpanish: "Inicio bloqueado. Separa el directorio del código de los datos privados."},
	"protect_session":                                 {LangEnglish: "Cannot switch this conversation safely. Select the original provider, complete any pending recovery or use /new.", LangChinese: "当前会话暂时无法安全切换，请切回原服务商、处理待恢复的上下文或用 /new 新建会话。", LangTraditionalChinese: "目前對話無法安全切換，請切回原服務商、處理待復原內容或用 /new 建立對話。", LangJapanese: "安全に切り替えられません。元のプロバイダーに戻すか、復元を完了するか、/new を使用してください。", LangSpanish: "No se puede cambiar esta conversación con seguridad. Vuelve al proveedor original, completa la recuperación o usa /new."},
	"protect_blocked":                                 {LangEnglish: "Protection blocked the next turn. Check /protect.", LangChinese: "凭据保护已阻止下一轮，请查看 /protect。", LangTraditionalChinese: "憑證保護已阻止下一輪，請查看 /protect。", LangJapanese: "保護のため次の処理を停止しました。/protect を確認してください。", LangSpanish: "Protección bloqueó el siguiente turno. Consulta /protect."},
	"protect_enable":                                  {LangEnglish: "Enable for this project", LangChinese: "为本项目开启", LangTraditionalChinese: "為本專案開啟", LangJapanese: "このプロジェクトで有効化", LangSpanish: "Activar en este proyecto"},
	"protect_disable":                                 {LangEnglish: "Disable protection", LangChinese: "关闭保护", LangTraditionalChinese: "關閉保護", LangJapanese: "保護を解除", LangSpanish: "Desactivar protección"},
	"protect_confirm":                                 {LangEnglish: "Confirm disable", LangChinese: "确认关闭", LangTraditionalChinese: "確認關閉", LangJapanese: "解除を確認", LangSpanish: "Confirmar desactivación"},
	"protect_cancel":                                  {LangEnglish: "Cancel", LangChinese: "取消", LangTraditionalChinese: "取消", LangJapanese: "キャンセル", LangSpanish: "Cancelar"},
	"protect_confirm_info":                            {LangEnglish: "New turns in this project will use the normal account environment and may read its credentials. Extra directory and scheduling grants will be revoked.", LangChinese: "关闭后，本项目后续任务会恢复常规账号环境，可能读取其中的凭据。额外目录和定时提问授权会一并撤销。", LangTraditionalChinese: "關閉後，本專案後續工作將恢復一般帳號環境，可能讀取其中的憑證。額外目錄和排程提問授權將一併撤銷。", LangJapanese: "解除後、このプロジェクトの新しい処理は通常の環境と認証情報を利用できます。追加ディレクトリと予約の許可は取り消されます。", LangSpanish: "Los próximos turnos usarán el entorno normal y podrán leer sus credenciales. Se revocarán los permisos de carpetas adicionales y programación."},
	"protect_stale":                                   {LangEnglish: "Action expired or invalid. Reopen /protect.", LangChinese: "操作已过期或无效，请重新打开 /protect。", LangTraditionalChinese: "操作已過期或無效，請重新開啟 /protect。", LangJapanese: "操作が無効または期限切れです。/protect を開き直してください。", LangSpanish: "Acción caducada o inválida. Abre /protect de nuevo."},
	"protect_save":                                    {LangEnglish: "Could not save the change. Previous policy retained.", LangChinese: "保存失败，保留原有保护设置。", LangTraditionalChinese: "儲存失敗，保留原有保護設定。", LangJapanese: "保存に失敗しました。以前の設定を維持します。", LangSpanish: "No se guardó el cambio. Se conserva la política anterior."},
	"protect_info":                                    {LangEnglish: "Applies only to this project. Each protected provider gets a separate native conversation and temporary token. The current workspace and internet remain available within /mode. Keep secrets out of code and prompts.", LangChinese: "仅影响本项目。受保护的服务商使用独立原生会话和临时凭据。工作区与联网仍受 /mode 约束，代码和提示词中的秘密仍可能外泄。", LangTraditionalChinese: "僅影響本專案。受保護的服務商使用獨立原生對話及臨時憑證。工作區與網路仍受 /mode 約束，程式碼和提示中的秘密仍可能外洩。", LangJapanese: "このプロジェクトのみ。保護中はプロバイダーごとに別の会話と一時認証情報を使います。作業領域と通信には /mode が適用されます。機密をコードや入力に含めないでください。", LangSpanish: "Solo este proyecto. Cada proveedor protegido usa una conversación separada y un token temporal. /mode sigue limitando el acceso al código y a Internet. Evita secretos en código e instrucciones."},
	"protect_usage":                                   {LangEnglish: "/protect on · /protect off", LangChinese: "/protect on · /protect off", LangTraditionalChinese: "/protect on · /protect off", LangJapanese: "/protect on · /protect off", LangSpanish: "/protect on · /protect off"},
	"result_file":                                     {LangEnglish: "Long reply (%d bytes). Sending the complete Markdown file. You can also read it here\n%s", LangChinese: "回复较长（%d 字节），将发送完整的 Markdown 附件。也可分页查看\n%s", LangTraditionalChinese: "回覆較長（%d 位元組），將傳送完整的 Markdown 附件。亦可分頁查看\n%s", LangJapanese: "長い返信（%d バイト）を Markdown ファイルで送信します。ページ表示もできます\n%s", LangSpanish: "Respuesta larga (%d bytes). Se enviará el archivo Markdown completo. También puedes leerlo por páginas\n%s"},
	"result_pages":                                    {LangEnglish: "Long reply (%d bytes). Attachments are disabled or unavailable. Read it by page\n%s", LangChinese: "回复较长（%d 字节）。附件发送已关闭或不可用，请分页查看\n%s", LangTraditionalChinese: "回覆較長（%d 位元組）。附件傳送已關閉或無法使用，請分頁查看\n%s", LangJapanese: "長い返信（%d バイト）です。添付できないためページごとに表示してください\n%s", LangSpanish: "Respuesta larga (%d bytes). Los adjuntos están desactivados o no están disponibles. Consulta por páginas\n%s"},
	"result_unconfirmed":                              {LangEnglish: "File delivery was not confirmed. Check the chat before retrying. Read by page\n%s", LangChinese: "附件投递未确认，请先核对聊天记录。可分页查看\n%s", LangTraditionalChinese: "附件投遞未確認，請先核對聊天記錄。可分頁查看\n%s", LangJapanese: "添付を確認できません。再送前にチャットを確認してください。ページ表示\n%s", LangSpanish: "Envío del archivo sin confirmar. Comprueba el chat antes de reintentar. Consulta por páginas\n%s"},
	"result_page":                                     {LangEnglish: "Result · %d/%d", LangChinese: "查看结果 · %d/%d", LangTraditionalChinese: "查看結果 · %d/%d", LangJapanese: "結果 · %d/%d", LangSpanish: "Resultado · %d/%d"},
	"result_preview":                                  {LangEnglish: "Long reply in progress…", LangChinese: "正在生成长回复…", LangTraditionalChinese: "正在產生長回覆…", LangJapanese: "長い返信を作成中…", LangSpanish: "Generando respuesta larga…"},
	"delivery_retry":                                  {LangEnglish: "Resend", LangChinese: "重新发送", LangTraditionalChinese: "重新傳送", LangJapanese: "再送", LangSpanish: "Reenviar"},
	"delivery_stop":                                   {LangEnglish: "Stop redelivery", LangChinese: "停止补发", LangTraditionalChinese: "停止補發", LangJapanese: "再送を停止", LangSpanish: "Detener reenvíos"},
	"delivery_unknown":                                {LangEnglish: "Receipt missing. Check the chat before resending to avoid duplicates.", LangChinese: "缺少回执，已暂停补发。请先核对聊天记录，避免重复发送。", LangTraditionalChinese: "缺少回執，已暫停補發。請先核對聊天記錄，避免重複傳送。", LangJapanese: "受領を確認できないため再送を停止しました。再送前にチャットを確認してください。", LangSpanish: "Falta la confirmación. Comprueba el chat antes de reenviar."},
	"delivery_paused":                                 {LangEnglish: "Automatic delivery paused. The saved result is available.", LangChinese: "自动补发已暂停，仍可查看已保存的结果。", LangTraditionalChinese: "自動補發已暫停，仍可查看已儲存的結果。", LangJapanese: "自動再送を一時停止しました。保存された結果を確認できます。", LangSpanish: "Reenvío pausado. El resultado guardado está disponible."},
	"delivery_confirm":                                {LangEnglish: "I checked the chat. Resend", LangChinese: "已核对，确认补发", LangTraditionalChinese: "已核對，確認補發", LangJapanese: "確認済み、再送する", LangSpanish: "Ya lo comprobé. Reenviar"},
	"delivery_progress":                               {LangEnglish: "Delivery · %s · %d/%d", LangChinese: "投递 · %s · %d/%d", LangTraditionalChinese: "投遞 · %s · %d/%d", LangJapanese: "配信 · %s · %d/%d", LangSpanish: "Envío · %s · %d/%d"},
	"delivery_suppressed":                             {LangEnglish: "Redelivery stopped", LangChinese: "已停止补发", LangTraditionalChinese: "已停止補發", LangJapanese: "再送を停止しました", LangSpanish: "Reenvíos detenidos"},
	"delivery_sent":                                   {LangEnglish: "Delivered", LangChinese: "已送达", LangTraditionalChinese: "已送達", LangJapanese: "配信済み", LangSpanish: "Entregado"},
	"delivery_pending":                                {LangEnglish: "Pending delivery", LangChinese: "等待投递", LangTraditionalChinese: "等待投遞", LangJapanese: "配信待ち", LangSpanish: "Pendiente"},
	"reply_updated_at":                                {LangEnglish: "Last updated: %s", LangChinese: "最近更新：%s", LangTraditionalChinese: "最近更新：%s", LangJapanese: "最終更新：%s", LangSpanish: "Ultima actualizacion: %s"},
	"relay_endpoint_cloudstudio_incomplete":           {LangEnglish: "The daemon's Cloud Studio environment is incomplete or invalid. Enter this workspace's public port URL; no certificate files are required.", LangChinese: "当前 daemon 的 Cloud Studio 环境变量缺失或无效。请补充本容器的公开端口地址，无需证书文件。", LangTraditionalChinese: "目前 daemon 的 Cloud Studio 環境變數缺失或無效。請補充本容器的公開連接埠位址，無需憑證檔案。", LangJapanese: "daemonのCloud Studio環境変数が不足または無効です。このワークスペースの公開ポートURLを入力してください。証明書ファイルは不要です。", LangSpanish: "El entorno Cloud Studio del daemon esta incompleto o no es valido. Introduce la URL publica de este espacio; no se necesitan certificados locales."},
	"relay_resume_draft":                              {LangEnglish: "Resume saved form", LangChinese: "继续已保存的表单", LangTraditionalChinese: "繼續已儲存的表單", LangJapanese: "保存したフォームを再開", LangSpanish: "Reanudar formulario guardado"},
	"relay_mode_proxy":                                {LangEnglish: "Existing HTTPS proxy", LangChinese: "已有 HTTPS 代理", LangTraditionalChinese: "已有 HTTPS 代理", LangJapanese: "既存のHTTPSプロキシ", LangSpanish: "Proxy HTTPS existente"},
	"relay_mode_cloudstudio":                          {LangEnglish: "Cloud Studio endpoint", LangChinese: "Cloud Studio 平台入口", LangTraditionalChinese: "Cloud Studio 平台入口", LangJapanese: "Cloud Studio の接続先", LangSpanish: "Destino Cloud Studio"},
	"relay_mode_certificate":                          {LangEnglish: "Existing certificate files", LangChinese: "使用已有证书文件", LangTraditionalChinese: "使用已有憑證檔案", LangJapanese: "既存の証明書ファイル", LangSpanish: "Archivos de certificado existentes"},
	"relay_grant_denied":                              {LangEnglish: "Explicitly denied", LangChinese: "明确拒绝", LangTraditionalChinese: "明確拒絕", LangJapanese: "明示的に拒否", LangSpanish: "Denegado explicitamente"},
	"relay_grant_exception_hint":                      {LangEnglish: "Removing a project pair also blocks it under an instance grant. Adding it again clears that exception. Other rules are retained.", LangChinese: "移除项目组合也会阻止该组合继承整实例权限；重新添加可解除该例外。其他规则保留。", LangTraditionalChinese: "移除專案組合亦會阻止該組合繼承整實例權限；重新加入可解除例外。其他規則保留。", LangJapanese: "プロジェクトの組合せを削除すると全体権限からも除外します。再追加で例外を解除できます。他の規則は保持します。", LangSpanish: "Eliminar un par tambien lo bloquea bajo permisos de instancia. Agregarlo de nuevo quita la excepcion. Se conservan otras reglas."},
	"relay_error_handshake_interrupted":               {LangEnglish: "The authenticated handshake was interrupted. Retrying within the request budget.", LangChinese: "身份握手中断，将在申请预算内重试。", LangTraditionalChinese: "身分握手中斷，將在申請預算內重試。", LangJapanese: "認証ハンドシェイクが中断しました。制限内で再試行します。", LangSpanish: "Se interrumpio la autenticacion. Reintentando dentro del limite."},
	"relay_error_authorization_rejected":              {LangEnglish: "The peer rejected this invitation or identity. Check its current request state.", LangChinese: "对端拒绝了此邀请或身份，请检查原申请的当前状态。", LangTraditionalChinese: "對端拒絕此邀請或身分，請檢查原申請狀態。", LangJapanese: "接続先が招待または身分を拒否しました。申請状態を確認してください。", LangSpanish: "El destino rechazo la invitacion o identidad. Comprueba el estado actual."},
	"relay_error_invalid_state":                       {LangEnglish: "The peer returned an unsupported pairing state. Attempts stopped.", LangChinese: "对端返回了不支持的配对状态，已停止尝试。", LangTraditionalChinese: "對端回傳不支援的配對狀態，已停止嘗試。", LangJapanese: "未対応の状態を受信しました。再試行を停止しました。", LangSpanish: "El destino devolvio un estado no admitido. Intentos detenidos."},
	"relay_bindable_projects":                         {LangEnglish: "Bindable projects", LangChinese: "可绑定项目", LangTraditionalChinese: "可綁定專案", LangJapanese: "バインド可能なプロジェクト", LangSpanish: "Proyectos vinculables"},
	"relay_no_bindable_projects":                      {LangEnglish: "No authorized private inbox is available. Register the target inbox and check its permissions.", LangChinese: "没有可用的已授权私聊收件箱，请先登记目标收件箱并检查权限。", LangTraditionalChinese: "沒有可用的已授權私聊收件匣，請先登記目標收件匣並檢查權限。", LangJapanese: "許可された個別受信先がありません。受信先登録と権限を確認してください。", LangSpanish: "No hay destinos privados autorizados. Registra el destino y comprueba permisos."},
	"relay_error_invitation_expired":                  {LangEnglish: "The unused invitation expired. If already requested, open the pending request instead.", LangChinese: "未使用的邀请已过期；如已提交申请，请打开原申请继续。", LangTraditionalChinese: "未使用邀請已過期；如已提交申請，請開啟原申請繼續。", LangJapanese: "未使用の招待は期限切れです。申請済みなら元の申請を開いてください。", LangSpanish: "La invitacion sin usar vencio. Si ya solicitaste, abre la solicitud existente."},
	"relay_error_invitation_malformed":                {LangEnglish: "Invitation format is invalid or incomplete.", LangChinese: "邀请码格式无效或内容不完整。", LangTraditionalChinese: "邀請碼格式無效或內容不完整。", LangJapanese: "招待の形式が無効か不完全です。", LangSpanish: "Formato de invitacion invalido o incompleto."},
	"relay_endpoint_prepare":                          {LangEnglish: "Prepare endpoint", LangChinese: "准备连接入口", LangTraditionalChinese: "準備連線入口", LangJapanese: "接続先を準備", LangSpanish: "Preparar destino"},
	"relay_endpoint_address":                          {LangEnglish: "Public HTTPS address", LangChinese: "公网 HTTPS 地址", LangTraditionalChinese: "公網 HTTPS 位址", LangJapanese: "公開HTTPSアドレス", LangSpanish: "Direccion HTTPS publica"},
	"relay_endpoint_email":                            {LangEnglish: "CA contact email (saved once)", LangChinese: "CA 联系邮箱（一次性保存）", LangTraditionalChinese: "CA 聯絡信箱（儲存一次）", LangJapanese: "CA連絡メール（初回保存）", LangSpanish: "Correo de contacto CA"},
	"relay_endpoint_terms":                            {LangEnglish: "Certificate authority terms", LangChinese: "证书颁发机构条款", LangTraditionalChinese: "憑證機構條款", LangJapanese: "認証局の利用規約", LangSpanish: "Condiciones de la autoridad"},
	"relay_endpoint_agree":                            {LangEnglish: "I agree to Let's Encrypt's subscriber agreement", LangChinese: "我同意 Let's Encrypt 订户协议", LangTraditionalChinese: "我同意 Let's Encrypt 訂戶協議", LangJapanese: "Let's Encrypt利用規約に同意します", LangSpanish: "Acepto el acuerdo de Let's Encrypt"},
	"relay_endpoint_ca_info":                          {LangEnglish: "Automatic certificates use Let's Encrypt: https://letsencrypt.org/repository/ . Public TCP 80 validation must reach this server; existing services are not replaced.", LangChinese: "自动证书使用 Let's Encrypt：https://letsencrypt.org/repository/ 。公网 TCP 80 验证必须能够到达本服务器，程序不会替换已有服务。", LangTraditionalChinese: "自動憑證使用 Let's Encrypt：https://letsencrypt.org/repository/ 。公網 TCP 80 驗證須能到達本伺服器，不會替換既有服務。", LangJapanese: "自動証明書はLet's Encryptを使用します：https://letsencrypt.org/repository/ 。公開TCP 80の検証経路が必要です。既存サービスは置換しません。", LangSpanish: "Los certificados automaticos usan Let's Encrypt: https://letsencrypt.org/repository/ . La validacion TCP 80 debe llegar al servidor."},
	"relay_endpoint_discovery_missing":                {LangEnglish: "No platform/public address was discovered. Enter only the missing inbound address; an instance without inbound access can connect to another instance instead.", LangChinese: "未发现平台或公网地址，只需补充缺失的入站地址；无入站条件的实例可改为连接另一实例。", LangTraditionalChinese: "未發現平台或公網位址，請補充缺失的入站位址；無入站條件的實例可連線另一實例。", LangJapanese: "公開アドレスを検出できません。不足するアドレスを入力するか、他のインスタンスへ接続してください。", LangSpanish: "No se detecto una direccion publica. Indicala o conecta esta instancia a otra."},
	"relay_endpoint_required":                         {LangEnglish: "A valid CA contact email and explicit agreement are required.", LangChinese: "请填写有效 CA 联系邮箱并明确同意条款。", LangTraditionalChinese: "請填寫有效 CA 聯絡信箱並明確同意條款。", LangJapanese: "有効な連絡メールと明示的な規約同意が必要です。", LangSpanish: "Se requiere correo valido y aceptacion explicita."},
	"relay_endpoint_preparing":                        {LangEnglish: "Preparing the certificate. The invitation will be sent when ready; its expiry starts then.", LangChinese: "正在准备证书，就绪后自动发送邀请，邀请有效期从就绪后开始计算。", LangTraditionalChinese: "正在準備憑證，就緒後自動傳送邀請，有效期限從就緒後開始。", LangJapanese: "証明書を準備しています。準備完了後に招待を送り、その時点から有効期限を計算します。", LangSpanish: "Preparando certificado. La invitacion se enviara cuando este listo; entonces comienza su validez."},
	"relay_project_missing":                           {LangEnglish: "Project %s does not exist on this instance.", LangChinese: "本实例不存在项目 %s。", LangTraditionalChinese: "本實例不存在專案 %s。", LangJapanese: "このインスタンスにプロジェクト %s はありません。", LangSpanish: "El proyecto %s no existe en esta instancia."},
	"relay_project_platform":                          {LangEnglish: "Project %s has no matching messaging platform.", LangChinese: "项目 %s 没有对应的消息平台。", LangTraditionalChinese: "專案 %s 沒有對應的訊息平台。", LangJapanese: "プロジェクト %s に該当プラットフォームがありません。", LangSpanish: "El proyecto %s no tiene la plataforma correspondiente."},
	"relay_project_administrator":                     {LangEnglish: "Current platform identity is not an administrator of project %s.", LangChinese: "当前平台身份不是项目 %s 的管理员。", LangTraditionalChinese: "目前平台身分不是專案 %s 的管理員。", LangJapanese: "現在の身元はプロジェクト %s の管理者ではありません。", LangSpanish: "La identidad actual no administra el proyecto %s."},
	"relay_project_bind":                              {LangEnglish: "Binding is disabled for project %s.", LangChinese: "项目 %s 已禁用绑定。", LangTraditionalChinese: "專案 %s 已停用綁定。", LangJapanese: "プロジェクト %s のバインドが無効です。", LangSpanish: "Vinculacion deshabilitada para %s."},
	"relay_project_relay":                             {LangEnglish: "Relay is disabled for project %s.", LangChinese: "项目 %s 已禁用 Relay。", LangTraditionalChinese: "專案 %s 已停用 Relay。", LangJapanese: "プロジェクト %s のRelayが無効です。", LangSpanish: "Relay deshabilitado para %s."},
	"relay_operation_submit":                          {LangEnglish: "Submit tasks", LangChinese: "派发任务", LangTraditionalChinese: "派發工作", LangJapanese: "タスク送信", LangSpanish: "Enviar tareas"},
	"relay_operation_query":                           {LangEnglish: "Query results", LangChinese: "查询结果", LangTraditionalChinese: "查詢結果", LangJapanese: "結果確認", LangSpanish: "Consultar resultados"},
	"relay_operation_stop":                            {LangEnglish: "Stop tasks", LangChinese: "停止任务", LangTraditionalChinese: "停止工作", LangJapanese: "タスク停止", LangSpanish: "Detener tareas"},
	"relay_operation_input":                           {LangEnglish: "Send task inputs", LangChinese: "发送任务输入", LangTraditionalChinese: "傳送工作輸入", LangJapanese: "入力を送信", LangSpanish: "Enviar entradas"},
	"relay_operation_artifact":                        {LangEnglish: "Retrieve task files", LangChinese: "获取任务文件", LangTraditionalChinese: "取得工作檔案", LangJapanese: "成果物を取得", LangSpanish: "Obtener archivos"},
	"relay_operation_read":                            {LangEnglish: "Read explicitly shared directories", LangChinese: "读取明确共享的目录", LangTraditionalChinese: "讀取明確共享的目錄", LangJapanese: "共有済みディレクトリを読む", LangSpanish: "Leer directorios compartidos"},
	"relay_field_scope_mode":                          {LangEnglish: "Authorization scope", LangChinese: "授权范围", LangTraditionalChinese: "授權範圍", LangJapanese: "権限範囲", LangSpanish: "Ambito"},
	"relay_field_direction":                           {LangEnglish: "Task direction", LangChinese: "任务方向", LangTraditionalChinese: "工作方向", LangJapanese: "タスク方向", LangSpanish: "Direccion"},
	"relay_field_future":                              {LangEnglish: "New projects (instance scope)", LangChinese: "新增项目（整实例模式）", LangTraditionalChinese: "新增專案（整實例模式）", LangJapanese: "新規プロジェクト（全体モード）", LangSpanish: "Proyectos nuevos (modo instancia)"},
	"relay_field_action":                              {LangEnglish: "Permission change", LangChinese: "权限操作", LangTraditionalChinese: "權限操作", LangJapanese: "権限操作", LangSpanish: "Cambio de permisos"},
	"relay_direction_forward":                         {LangEnglish: "This instance -> invited instance", LangChinese: "本实例 → 邀请端", LangTraditionalChinese: "本實例 → 邀請端", LangJapanese: "このインスタンス → 招待側", LangSpanish: "Esta instancia -> invitante"},
	"relay_direction_both":                            {LangEnglish: "Both directions", LangChinese: "双向任务", LangTraditionalChinese: "雙向工作", LangJapanese: "双方向", LangSpanish: "Ambas direcciones"},
	"relay_future_no":                                 {LangEnglish: "Only projects currently listed", LangChinese: "仅当前列出的项目", LangTraditionalChinese: "僅目前列出的專案", LangJapanese: "現在の一覧のみ", LangSpanish: "Solo proyectos actuales"},
	"relay_future_yes":                                {LangEnglish: "Include future projects", LangChinese: "包含今后新增项目", LangTraditionalChinese: "包含日後新增專案", LangJapanese: "今後のプロジェクトも含む", LangSpanish: "Incluir proyectos futuros"},
	"relay_grant_add":                                 {LangEnglish: "Add / update this rule", LangChinese: "新增 / 更新此规则", LangTraditionalChinese: "新增 / 更新此規則", LangJapanese: "この規則を追加・更新", LangSpanish: "Agregar / actualizar regla"},
	"relay_grant_remove":                              {LangEnglish: "Remove this rule", LangChinese: "移除此规则", LangTraditionalChinese: "移除此規則", LangJapanese: "この規則を削除", LangSpanish: "Eliminar regla"},
	"relay_error_instance_authority":                  {LangEnglish: "An instance administrator must authorize the entire-instance scope. Project administrators cannot grant it.", LangChinese: "整实例范围需要实例管理员授权，项目管理员不能直接授予。", LangTraditionalChinese: "整實例範圍需要實例管理員授權，專案管理員不能直接授予。", LangJapanese: "全体範囲にはインスタンス管理者の承認が必要です。", LangSpanish: "Se requiere un administrador de instancia para este ambito."},
	"relay_error_target_authority":                    {LangEnglish: "The invitation owner cannot authorize the requested target scope. This request ended; use the appropriate administrator.", LangChinese: "邀请所有者无权批准请求的目标范围，本次申请已结束，请使用对应管理员。", LangTraditionalChinese: "邀請擁有者無權核准要求的目標範圍，本次申請已結束，請使用對應管理員。", LangJapanese: "招待者に対象範囲の承認権限がありません。申請を終了しました。", LangSpanish: "El propietario no puede autorizar el destino. La solicitud termino."},
	"relay_error_scope_mismatch":                      {LangEnglish: "The approved permissions differ from the confirmed request.", LangChinese: "批准的权限与已确认申请不一致。", LangTraditionalChinese: "核准權限與已確認申請不一致。", LangJapanese: "承認された権限が確認済み申請と異なります。", LangSpanish: "Los permisos aprobados no coinciden con la solicitud."},
	"relay_pair_not_found":                            {LangEnglish: "This request is unavailable for this actor. Open instance connections.", LangChinese: "此申请不存在或不属于当前身份，请打开实例连接。", LangTraditionalChinese: "此申請不存在或不屬於目前身分，請開啟實例連線。", LangJapanese: "この操作対象の申請がありません。インスタンス接続を開いてください。", LangSpanish: "La solicitud no esta disponible para este usuario. Abre conexiones."},
	"relay_pair_refresh":                              {LangEnglish: "Refresh status", LangChinese: "刷新状态", LangTraditionalChinese: "重新整理狀態", LangJapanese: "状態を更新", LangSpanish: "Actualizar estado"},
	"relay_pair_pending":                              {LangEnglish: "Waiting for approval", LangChinese: "等待审批", LangTraditionalChinese: "等待核准", LangJapanese: "承認待ち", LangSpanish: "Pendiente de aprobacion"},
	"relay_pair_approved":                             {LangEnglish: "Approved; connecting", LangChinese: "已批准，正在连接", LangTraditionalChinese: "已核准，正在連線", LangJapanese: "承認済み、接続中", LangSpanish: "Aprobado; conectando"},
	"relay_pair_connected":                            {LangEnglish: "Connected", LangChinese: "已连接", LangTraditionalChinese: "已連線", LangJapanese: "接続済み", LangSpanish: "Conectado"},
	"relay_pair_rejected":                             {LangEnglish: "Request rejected; attempts stopped", LangChinese: "申请已拒绝，已停止尝试", LangTraditionalChinese: "申請已拒絕，已停止嘗試", LangJapanese: "拒否済み、再試行停止", LangSpanish: "Solicitud rechazada; intentos detenidos"},
	"relay_pair_cancelled":                            {LangEnglish: "Request cancelled; attempts stopped", LangChinese: "申请已取消，已停止尝试", LangTraditionalChinese: "申請已取消，已停止嘗試", LangJapanese: "キャンセル済み、再試行停止", LangSpanish: "Solicitud cancelada; intentos detenidos"},
	"relay_pair_failed":                               {LangEnglish: "Pairing failed; attempts stopped", LangChinese: "配对失败，已停止尝试", LangTraditionalChinese: "配對失敗，已停止嘗試", LangJapanese: "ペアリング失敗、再試行停止", LangSpanish: "Emparejamiento fallido; intentos detenidos"},
	"relay_pair_expired":                              {LangEnglish: "Pairing time limit reached; attempts stopped", LangChinese: "配对已超时，已停止尝试", LangTraditionalChinese: "配對已逾時，已停止嘗試", LangJapanese: "期限切れ、再試行停止", LangSpanish: "Tiempo agotado; intentos detenidos"},
	"relay_pair_needs_attention":                      {LangEnglish: "Action required; automatic progress paused", LangChinese: "需要处理，自动推进已暂停", LangTraditionalChinese: "需要處理，自動推進已暫停", LangJapanese: "対応が必要です。自動処理は一時停止中", LangSpanish: "Se requiere accion; proceso automatico pausado"},
	"relay_error_dns":                                 {LangEnglish: "Cannot resolve the target hostname. Check its address and DNS.", LangChinese: "无法解析对端域名，请检查地址和 DNS。", LangTraditionalChinese: "無法解析對端網域，請檢查位址和 DNS。", LangJapanese: "接続先の名前解決に失敗しました。DNSを確認してください。", LangSpanish: "No se puede resolver el destino. Comprueba DNS y direccion."},
	"relay_error_tcp":                                 {LangEnglish: "Cannot connect to the target. Check its listener and network route.", LangChinese: "无法连接对端，请检查监听与网络路径。", LangTraditionalChinese: "無法連線對端，請檢查監聽與網路。", LangJapanese: "接続できません。待受とネットワークを確認してください。", LangSpanish: "No se puede conectar. Comprueba servicio y red."},
	"relay_error_tls":                                 {LangEnglish: "TLS verification failed. Check the certificate and hostname.", LangChinese: "TLS 验证失败，请检查证书和域名。", LangTraditionalChinese: "TLS 驗證失敗，請檢查憑證和網域。", LangJapanese: "TLS検証に失敗しました。証明書とホスト名を確認してください。", LangSpanish: "Fallo TLS. Comprueba certificado y nombre."},
	"relay_error_proxy_connect":                       {LangEnglish: "The configured proxy could not reach the target.", LangChinese: "当前代理无法连接对端，请检查代理。", LangTraditionalChinese: "目前代理無法連線對端，請檢查代理。", LangJapanese: "設定したプロキシが接続先に到達できません。", LangSpanish: "El proxy configurado no llega al destino."},
	"relay_error_rate_limited":                        {LangEnglish: "Target rate limit reached; retry will use backoff.", LangChinese: "对端请求受限，将按退避间隔重试。", LangTraditionalChinese: "對端請求受限，將依退避間隔重試。", LangJapanese: "接続先の制限に達しました。間隔を空けて再試行します。", LangSpanish: "Limite del destino alcanzado; reintento con espera."},
	"relay_error_unavailable":                         {LangEnglish: "Target temporarily unavailable; retry is bounded.", LangChinese: "对端暂时不可用，将有限重试。", LangTraditionalChinese: "對端暫時無法使用，將有限重試。", LangJapanese: "接続先が一時的に利用できません。再試行には上限があります。", LangSpanish: "Destino no disponible temporalmente; reintentos limitados."},
	"relay_error_login_required":                      {LangEnglish: "Target requires login or denies WebSocket access.", LangChinese: "对端要求登录或禁止 WebSocket，请检查入口权限。", LangTraditionalChinese: "對端要求登入或禁止 WebSocket，請檢查入口權限。", LangJapanese: "接続先がログインを要求するかWebSocketを拒否しています。", LangSpanish: "El destino exige inicio de sesion o deniega WebSocket."},
	"relay_error_login_or_non_websocket":              {LangEnglish: "The endpoint returned a web page instead of a WebSocket upgrade.", LangChinese: "入口返回网页而非 WebSocket 升级，请检查登录限制或地址。", LangTraditionalChinese: "入口回傳網頁而非 WebSocket 升級，請檢查登入限制或位址。", LangJapanese: "接続先はWebSocketではなくWebページを返しました。", LangSpanish: "El destino devolvio una pagina en lugar de WebSocket."},
	"relay_error_upgrade_rejected":                    {LangEnglish: "WebSocket upgrade rejected. Check the reverse proxy configuration.", LangChinese: "WebSocket 升级被拒绝，请检查反向代理配置。", LangTraditionalChinese: "WebSocket 升級遭拒，請檢查反向代理。", LangJapanese: "WebSocketへの切替が拒否されました。プロキシ設定を確認してください。", LangSpanish: "WebSocket rechazado. Comprueba el proxy inverso."},
	"relay_error_budget_exhausted":                    {LangEnglish: "The waiting/retry budget ended. Start a new request when the target is ready.", LangChinese: "等待或重试预算已用完，对端就绪后可重新发起。", LangTraditionalChinese: "等待或重試額度已用完，對端就緒後可重新發起。", LangJapanese: "待機・再試行の上限です。準備できたら新しく申請してください。", LangSpanish: "Se agoto el limite de espera. Inicia una solicitud cuando el destino este listo."},
	"relay_error_network":                             {LangEnglish: "Temporary network failure; the same request is preserved.", LangChinese: "临时网络故障，已保留当前申请。", LangTraditionalChinese: "暫時網路故障，已保留目前申請。", LangJapanese: "一時的なネットワーク障害です。申請は保持されています。", LangSpanish: "Fallo temporal de red; se conserva la solicitud."},
	"relay_error_cancel_too_late":                     {LangEnglish: "Approval completed before cancellation. Revoke peer permissions to disconnect authorization.", LangChinese: "取消前对端已批准；如需撤权，请撤销连接权限。", LangTraditionalChinese: "取消前對端已核准；如需撤權，請撤銷連線權限。", LangJapanese: "キャンセル前に承認済みです。必要なら接続権限を取り消してください。", LangSpanish: "Se aprobo antes de cancelar. Revoca los permisos si corresponde."},
	"relay_error_identity_invalid":                    {LangEnglish: "Target identity or signed alias verification failed.", LangChinese: "对端身份或别名签名验证失败。", LangTraditionalChinese: "對端身分或別名簽章驗證失敗。", LangJapanese: "接続先の身元または名前の署名が無効です。", LangSpanish: "Fallo la identidad o firma del nombre del destino."},
	"relay_error_request_not_found":                   {LangEnglish: "Request record is unavailable; open the request list.", LangChinese: "申请记录不存在，请打开申请列表。", LangTraditionalChinese: "申請紀錄不存在，請開啟申請清單。", LangJapanese: "申請記録がありません。一覧を開いてください。", LangSpanish: "No existe la solicitud; abre la lista."},
	"relay_error_approval_expired":                    {LangEnglish: "The approval deadline has passed.", LangChinese: "审批期限已到。", LangTraditionalChinese: "核准期限已到。", LangJapanese: "承認期限を過ぎています。", LangSpanish: "Ha vencido el plazo de aprobacion."},
	"relay_error_approved":                            {LangEnglish: "This request is already approved.", LangChinese: "此申请已经批准。", LangTraditionalChinese: "此申請已核准。", LangJapanese: "この申請は承認済みです。", LangSpanish: "Esta solicitud ya fue aprobada."},
	"relay_error_rejected":                            {LangEnglish: "This request was already rejected.", LangChinese: "此申请已拒绝。", LangTraditionalChinese: "此申請已拒絕。", LangJapanese: "この申請は拒否済みです。", LangSpanish: "Esta solicitud ya fue rechazada."},
	"relay_error_cancelled":                           {LangEnglish: "This request was cancelled.", LangChinese: "此申请已取消。", LangTraditionalChinese: "此申請已取消。", LangJapanese: "この申請はキャンセル済みです。", LangSpanish: "Esta solicitud fue cancelada."},
	"relay_error_expired":                             {LangEnglish: "This request has expired.", LangChinese: "此申请已过期。", LangTraditionalChinese: "此申請已過期。", LangJapanese: "この申請は期限切れです。", LangSpanish: "Esta solicitud ha vencido."},
	"relay_error_failed":                              {LangEnglish: "This request ended with a failure.", LangChinese: "此申请已因失败结束。", LangTraditionalChinese: "此申請已因失敗結束。", LangJapanese: "この申請は失敗で終了しました。", LangSpanish: "Esta solicitud termino con un fallo."},
	"relay_pair_approve":                              {LangEnglish: "Approve", LangChinese: "批准", LangTraditionalChinese: "核准", LangJapanese: "承認", LangSpanish: "Aprobar"},
	"relay_pair_reject":                               {LangEnglish: "Reject", LangChinese: "拒绝", LangTraditionalChinese: "拒絕", LangJapanese: "拒否", LangSpanish: "Rechazar"},
	"relay_pair_summary":                              {LangEnglish: "%s -> %s\nPermissions: %s\nVerification code: %s\nDeadline: %s", LangChinese: "%s → %s\n权限：%s\n核对短码：%s\n截止时间：%s", LangTraditionalChinese: "%s → %s\n權限：%s\n核對短碼：%s\n截止時間：%s", LangJapanese: "%s → %s\n権限：%s\n確認コード：%s\n期限：%s", LangSpanish: "%s -> %s\nPermisos: %s\nCodigo: %s\nPlazo: %s"},
	"relay_pair_instance":                             {LangEnglish: "Entire instance", LangChinese: "整个实例", LangTraditionalChinese: "整個實例", LangJapanese: "インスタンス全体", LangSpanish: "Toda la instancia"},
	"relay_pair_projects":                             {LangEnglish: "Selected projects", LangChinese: "指定项目", LangTraditionalChinese: "指定專案", LangJapanese: "指定プロジェクト", LangSpanish: "Proyectos seleccionados"},
	"relay_pair_setup_auto":                           {LangEnglish: "Confirm this instance name. The endpoint will be prepared automatically where supported.", LangChinese: "确认本实例名称，将根据环境自动准备连接入口。", LangTraditionalChinese: "確認本實例名稱，將依環境自動準備連線入口。", LangJapanese: "インスタンス名を確認してください。環境に応じて接続先を自動準備します。", LangSpanish: "Confirma el nombre; el destino se preparara automaticamente cuando sea posible."},
	"relay_pair_read_note":                            {LangEnglish: "read grants access only to explicitly shared directories.", LangChinese: "read 仅允许读取明确共享的目录。", LangTraditionalChinese: "read 僅允許讀取明確共享的目錄。", LangJapanese: "readは明示的に共有したディレクトリのみ対象です。", LangSpanish: "read solo permite directorios compartidos explicitamente."},
	"relay_pair_incoming":                             {LangEnglish: "Incoming instance connection request", LangChinese: "收到实例连接申请", LangTraditionalChinese: "收到實例連線申請", LangJapanese: "インスタンス接続申請を受信", LangSpanish: "Solicitud de conexion recibida"},
	"relay_pair_alias_confirm":                        {LangEnglish: "Confirm instance name and generate", LangChinese: "确认实例名并生成", LangTraditionalChinese: "確認實例名稱並產生", LangJapanese: "インスタンス名を確認して生成", LangSpanish: "Confirmar nombre y generar"},
	"relay_error_invalid_decision":                    {LangEnglish: "This decision is not valid for the current request.", LangChinese: "此决定不适用于当前申请。", LangTraditionalChinese: "此決定不適用於目前申請。", LangJapanese: "この申請では無効な選択です。", LangSpanish: "Esta decision no es valida para la solicitud."},
	MsgUpgradeAuthChoose:                              {LangEnglish: "Update authentication", LangChinese: "升级认证方式", LangTraditionalChinese: "升級驗證方式", LangJapanese: "更新の認証方式", LangSpanish: "Autenticacion de actualizaciones"},
	MsgUpgradeAuthCurrent:                             {LangEnglish: "Current access: %s. This setting applies to this instance and survives restart.", LangChinese: "当前访问方式：%s。设置对本实例生效，重启后保留。", LangTraditionalChinese: "目前存取方式：%s。設定適用於本實例，重新啟動後保留。", LangJapanese: "現在のアクセス方式：%s。このインスタンスに適用され、再起動後も保持されます。", LangSpanish: "Acceso actual: %s. Se aplica a esta instancia y persiste tras reiniciar."},
	MsgUpgradeAnonymous:                               {LangEnglish: "Anonymous access", LangChinese: "匿名访问", LangTraditionalChinese: "匿名存取", LangJapanese: "匿名アクセス", LangSpanish: "Acceso anonimo"},
	MsgUpgradeToken:                                   {LangEnglish: "Use / replace GitHub token", LangChinese: "使用 / 更换 GitHub token", LangTraditionalChinese: "使用 / 更換 GitHub token", LangJapanese: "GitHub tokenを使用・変更", LangSpanish: "Usar / cambiar GitHub token"},
	MsgUpgradeClearToken:                              {LangEnglish: "Clear token and use anonymous access", LangChinese: "清除 token 并切回匿名", LangTraditionalChinese: "清除 token 並切回匿名", LangJapanese: "tokenを削除し匿名に戻す", LangSpanish: "Borrar token y usar acceso anonimo"},
	MsgUpgradeCheckButton:                             {LangEnglish: "Check for updates", LangChinese: "检查更新", LangTraditionalChinese: "檢查更新", LangJapanese: "更新を確認", LangSpanish: "Buscar actualizaciones"},
	MsgUpgradeInstallButton:                           {LangEnglish: "Confirm upgrade and restart", LangChinese: "确认升级并重启", LangTraditionalChinese: "確認升級並重新啟動", LangJapanese: "更新と再起動を確定", LangSpanish: "Confirmar actualizacion y reinicio"},
	MsgUpgradeAuthFailed:                              {LangEnglish: "Could not validate or save update authentication. Check the connection and credential storage, then retry; anonymous fallback is disabled.", LangChinese: "升级认证验证或保存失败。请检查连接与凭据存储后重试；不会自动回退匿名。", LangTraditionalChinese: "升級驗證或儲存失敗。請檢查連線與憑證儲存後重試；不會自動回退匿名。", LangJapanese: "更新認証の検証または保存に失敗しました。接続と保存先を確認してください。匿名への自動切替は行いません。", LangSpanish: "No se pudo validar o guardar la autenticacion. Comprueba conexion y almacenamiento; no se cambia automaticamente a acceso anonimo."},
	MsgUpgradeAuthUsage:                               {LangEnglish: "Use /upgrade auth and its buttons. Never send your token as a chat message.", LangChinese: "使用 /upgrade auth 的按钮设置，请勿把 token 作为聊天消息发送。", LangTraditionalChinese: "使用 /upgrade auth 的按鈕設定，請勿將 token 當作聊天訊息傳送。", LangJapanese: "/upgrade auth のボタンを使用してください。tokenをチャット本文に送信しないでください。", LangSpanish: "Usa los botones de /upgrade auth. No envies el token como mensaje."},
	MsgUpgradeAuthUnsupported:                         {LangEnglish: "This platform cannot collect a secret form. Use a supported private chat to configure update authentication.", LangChinese: "此平台不支持保密表单，请在支持交互卡片的私聊中设置升级认证。", LangTraditionalChinese: "此平台不支援保密表單，請在支援互動卡片的私聊設定。", LangJapanese: "このプラットフォームは秘密入力に対応していません。対応する個別チャットで設定してください。", LangSpanish: "Esta plataforma no admite formularios secretos. Configura la autenticacion en un chat privado compatible."},
	MsgUpgradeTokenHint:                               {LangEnglish: "Enter a GitHub token with read access to the release repository. It is used only for updates, is not sent to the agent, and is never shown again. Saving validates access first.", LangChinese: "填写可读取发布仓库的 GitHub token。仅用于升级，不发送给 Agent，也不回显。保存前会验证访问权限。", LangTraditionalChinese: "填入可讀取發佈倉庫的 GitHub token。僅用於升級，不傳給 Agent，也不回顯。儲存前會驗證權限。", LangJapanese: "リリースリポジトリを読めるGitHub tokenを入力してください。更新専用で、エージェントに渡さず再表示もしません。保存前に検証します。", LangSpanish: "Introduce un GitHub token con lectura del repositorio de versiones. Solo se usa para actualizar, no se envia al agente ni se vuelve a mostrar. Se valida antes de guardar."},
	MsgUpgradeTokenSave:                               {LangEnglish: "Validate and save", LangChinese: "验证并保存", LangTraditionalChinese: "驗證並儲存", LangJapanese: "検証して保存", LangSpanish: "Validar y guardar"},
	"upgrade_error_token_invalid":                     {LangEnglish: "GitHub rejected this token. Replace it or choose anonymous access.", LangChinese: "GitHub token 无效或已失效，请更换或选择匿名访问。", LangTraditionalChinese: "GitHub token 無效或已失效，請更換或選擇匿名存取。", LangJapanese: "GitHub tokenが無効です。変更するか匿名アクセスを選択してください。", LangSpanish: "GitHub rechazo el token. Sustituyelo o elige acceso anonimo."},
	"upgrade_error_access_denied":                     {LangEnglish: "GitHub denied access. Check this token's repository permissions.", LangChinese: "GitHub 拒绝访问，请检查 token 的仓库读取权限。", LangTraditionalChinese: "GitHub 拒絕存取，請檢查 token 的倉庫讀取權限。", LangJapanese: "GitHubがアクセスを拒否しました。リポジトリ権限を確認してください。", LangSpanish: "GitHub denego el acceso. Comprueba los permisos del repositorio."},
	"upgrade_error_rate_limited":                      {LangEnglish: "GitHub rate limit reached. Wait before checking again, or configure your own token.", LangChinese: "GitHub 请求限额已触发，请稍后检查，或配置自己的 token。", LangTraditionalChinese: "GitHub 請求限額已觸發，請稍後檢查，或設定自己的 token。", LangJapanese: "GitHubの制限に達しました。時間をおくか自分のtokenを設定してください。", LangSpanish: "Limite de GitHub alcanzado. Espera o configura tu propio token."},
	"upgrade_error_release_not_found_or_inaccessible": {LangEnglish: "Release not found or inaccessible with this token.", LangChinese: "发布版本不存在，或当前 token 无权访问。", LangTraditionalChinese: "發佈版本不存在，或目前 token 無權存取。", LangJapanese: "リリースが存在しないか、tokenにアクセス権がありません。", LangSpanish: "Version inexistente o inaccesible con este token."},
	"upgrade_error_service_unavailable":               {LangEnglish: "GitHub is temporarily unavailable. Retry later.", LangChinese: "GitHub 暂时不可用，请稍后重试。", LangTraditionalChinese: "GitHub 暫時無法使用，請稍後重試。", LangJapanese: "GitHubを一時的に利用できません。後で再試行してください。", LangSpanish: "GitHub no esta disponible temporalmente. Reintenta mas tarde."},
	"upgrade_error_request_failed":                    {LangEnglish: "GitHub update request failed. Check connectivity and access.", LangChinese: "GitHub 升级请求失败，请检查网络与访问权限。", LangTraditionalChinese: "GitHub 升級請求失敗，請檢查網路與存取權限。", LangJapanese: "GitHub更新要求に失敗しました。接続と権限を確認してください。", LangSpanish: "Fallo la solicitud de actualizacion. Comprueba conexion y permisos."},
	MsgRelayPeerOnline:                                {LangEnglish: "Connected", LangChinese: "已连接", LangTraditionalChinese: "已連接", LangJapanese: "接続済み", LangSpanish: "Conectado"},
	MsgRelayPeerOffline:                               {LangEnglish: "Disconnected", LangChinese: "未连接", LangTraditionalChinese: "未連接", LangJapanese: "未接続", LangSpanish: "Desconectado"},
	MsgRelayPeerApprovalUsage:                         {LangEnglish: "Use /relay peer approve|reject REQUEST_ID ALIAS.", LangChinese: "用法：/relay peer approve|reject 申请ID 对端别名。", LangTraditionalChinese: "用法：/relay peer approve|reject 申請ID 對端別名。", LangJapanese: "使用法: /relay peer approve|reject REQUEST_ID ALIAS。", LangSpanish: "Uso: /relay peer approve|reject REQUEST_ID ALIAS."},
	MsgRelayPeerOwner:                                 {LangEnglish: "Use the administrator chat that created the invitation.", LangChinese: "请在生成邀请的管理员原会话中操作。", LangTraditionalChinese: "請在產生邀請的管理員原會話中操作。", LangJapanese: "招待を作成した管理者のチャットで操作してください。", LangSpanish: "Use el chat del administrador que creó la invitación."},
	MsgRelayPeerRequestID:                             {LangEnglish: "Pairing request ID required.", LangChinese: "需要配对申请 ID。", LangTraditionalChinese: "需要配對申請 ID。", LangJapanese: "ペアリング申請 ID が必要です。", LangSpanish: "Se requiere el ID de solicitud."},
	MsgRelayPeerInvalidField:                          {LangEnglish: "Unexpected or oversized form field.", LangChinese: "表单字段无效或超出长度限制。", LangTraditionalChinese: "表單欄位無效或超出長度限制。", LangJapanese: "フォーム項目が無効、または長すぎます。", LangSpanish: "Campo no permitido o demasiado largo."},
	MsgRelayPeerInvalidAlias:                          {LangEnglish: "Alias: 1–64 ASCII letters, digits, _, . or -; start with a letter, digit or _.", LangChinese: "别名限 1–64 个英文字母、数字、_、. 或 -，以字母、数字或 _ 开头。", LangTraditionalChinese: "別名限 1–64 個英文字母、數字、_、. 或 -，以字母、數字或 _ 開頭。", LangJapanese: "別名は英数字・_・.・- の1～64文字。先頭は英数字か _。", LangSpanish: "Alias de 1–64 caracteres: letras ASCII, números, _, . o -; inicie con letra, número o _."},
	MsgRelayPeerDecision:                              {LangEnglish: "Decision must be approve or reject.", LangChinese: "决定须填写 approve 或 reject。", LangTraditionalChinese: "決定須填寫 approve 或 reject。", LangJapanese: "判断は approve または reject を指定してください。", LangSpanish: "La decisión debe ser approve o reject."},
	MsgRelayPeerPort:                                  {LangEnglish: "Port must be an integer from 1 to 65535.", LangChinese: "端口须为 1–65535 的整数。", LangTraditionalChinese: "連接埠須為 1–65535 的整數。", LangJapanese: "ポートは1～65535の整数です。", LangSpanish: "El puerto debe ser un entero entre 1 y 65535."},
	MsgRelayPeerMode:                                  {LangEnglish: "Mode must be cloudstudio, proxy or certificate.", LangChinese: "模式须为 cloudstudio、proxy 或 certificate。", LangTraditionalChinese: "模式須為 cloudstudio、proxy 或 certificate。", LangJapanese: "モードは cloudstudio、proxy または certificate です。", LangSpanish: "El modo debe ser cloudstudio, proxy o certificate."},
	MsgRelayPeerUnknown:                               {LangEnglish: "Instance not paired; select a paired alias.", LangChinese: "实例尚未配对，请填写已配对实例的别名。", LangTraditionalChinese: "實例尚未配對，請填寫已配對實例的別名。", LangJapanese: "未ペアリングのインスタンスです。接続済みの別名を指定してください。", LangSpanish: "Instancia no emparejada; elija un alias emparejado."},
	MsgRelayLocalInput:                                {LangEnglish: "--input requires a remote project@node target.", LangChinese: "--input 需要 project@node 格式的跨实例目标。", LangTraditionalChinese: "--input 需要 project@node 格式的跨實例目標。", LangJapanese: "--input には project@node 形式のリモート対象が必要です。", LangSpanish: "--input requiere un destino remoto project@node."},
	MsgRelayStateApproved:                             {LangEnglish: "Pairing approved", LangChinese: "配对已批准", LangTraditionalChinese: "配對已核准", LangJapanese: "ペアリング承認済み", LangSpanish: "Emparejamiento aprobado"},
	MsgRelayStateRejected:                             {LangEnglish: "Rejected", LangChinese: "已拒绝", LangTraditionalChinese: "已拒絕", LangJapanese: "拒否済み", LangSpanish: "Rechazado"},
	MsgRelayStatePending:                              {LangEnglish: "Awaiting approval", LangChinese: "等待批准", LangTraditionalChinese: "等待核准", LangJapanese: "承認待ち", LangSpanish: "Pendiente de aprobación"},
	MsgRelayStateAllocated:                            {LangEnglish: "Allocated", LangChinese: "已分配", LangTraditionalChinese: "已分配", LangJapanese: "割り当て済み", LangSpanish: "Asignado"},
	MsgRelayStateSubmitting:                           {LangEnglish: "Submitting", LangChinese: "正在提交", LangTraditionalChinese: "正在提交", LangJapanese: "送信中", LangSpanish: "Enviando"},
	MsgRelayStateAccepted:                             {LangEnglish: "Accepted", LangChinese: "已接单", LangTraditionalChinese: "已接單", LangJapanese: "受理済み", LangSpanish: "Aceptado"},
	MsgRelayStateRunning:                              {LangEnglish: "Running", LangChinese: "执行中", LangTraditionalChinese: "執行中", LangJapanese: "実行中", LangSpanish: "En ejecución"},
	MsgRelayStateChildren:                             {LangEnglish: "Waiting for child tasks", LangChinese: "等待子任务", LangTraditionalChinese: "等待子工作", LangJapanese: "子タスクの完了待ち", LangSpanish: "Esperando subtareas"},
	MsgRelayStateCompleted:                            {LangEnglish: "Completed", LangChinese: "执行完成", LangTraditionalChinese: "執行完成", LangJapanese: "実行完了", LangSpanish: "Completado"},
	MsgRelayStateInterrupted:                          {LangEnglish: "Interrupted", LangChinese: "执行中断", LangTraditionalChinese: "執行中斷", LangJapanese: "中断", LangSpanish: "Interrumpido"},
	MsgRelayStateUnknown:                              {LangEnglish: "Execution outcome unknown", LangChinese: "执行结果未知", LangTraditionalChinese: "執行結果未知", LangJapanese: "実行結果不明", LangSpanish: "Resultado desconocido"},
	MsgRelayStateFailedBeforeExec:                     {LangEnglish: "Failed before execution", LangChinese: "执行前失败", LangTraditionalChinese: "執行前失敗", LangJapanese: "実行前に失敗", LangSpanish: "Fallo antes de ejecutar"},
	MsgRelayStateFenced:                               {LangEnglish: "Fenced; not admitted", LangChinese: "已封禁，未接单", LangTraditionalChinese: "已封鎖，未接單", LangJapanese: "無効化済み・未受理", LangSpanish: "Bloqueado; no aceptado"},
	MsgRelayStateStopRequested:                        {LangEnglish: "Stop requested; awaiting outcome", LangChinese: "已请求停止，等待结果确认", LangTraditionalChinese: "已要求停止，等待結果確認", LangJapanese: "停止要求済み・結果待ち", LangSpanish: "Parada solicitada; resultado pendiente"},
	MsgRelayStateAwaitingCertificate:                  {LangEnglish: "Awaiting certificate", LangChinese: "等待证书", LangTraditionalChinese: "等待憑證", LangJapanese: "証明書待ち", LangSpanish: "Esperando certificado"},
	MsgRelayStateReady:                                {LangEnglish: "Certificate ready", LangChinese: "证书可用", LangTraditionalChinese: "憑證可用", LangJapanese: "証明書利用可能", LangSpanish: "Certificado disponible"},
	MsgRelayStateRenewalFailed:                        {LangEnglish: "Certificate renewal failed", LangChinese: "证书续期失败", LangTraditionalChinese: "憑證續期失敗", LangJapanese: "証明書更新失敗", LangSpanish: "Renovación fallida"},
	MsgRelayStateExpired:                              {LangEnglish: "Expired", LangChinese: "已过期", LangTraditionalChinese: "已過期", LangJapanese: "期限切れ", LangSpanish: "Vencido"},

	MsgRelayCertificate:              {LangEnglish: "HTTPS certificate %s: %s; expires %s. %s. Check relay peer status. Candidate address does not prove inbound reachability.", LangChinese: "HTTPS 证书 %s：%s；到期 %s。%s。详情见实例状态；候选地址不代表入站可达。", LangTraditionalChinese: "HTTPS 憑證 %s：%s；到期 %s。%s。請查看實例狀態；候選位址不代表入站可達。", LangJapanese: "HTTPS 証明書 %s: %s、有効期限 %s。%s。接続状態を確認してください。候補アドレスは外部からの到達性を保証しません。", LangSpanish: "Certificado HTTPS %s: %s; vence %s. %s. Consulte el estado; una dirección candidata no prueba acceso externo."},
	MsgKey("relay_field_request_id"): {LangEnglish: "Request ID", LangChinese: "配对申请 ID", LangTraditionalChinese: "配對申請 ID", LangJapanese: "申請 ID", LangSpanish: "ID de solicitud"},
	MsgKey("relay_field_decision"):   {LangEnglish: "Decision: approve / reject", LangChinese: "决定：approve 批准 / reject 拒绝", LangTraditionalChinese: "決定：approve / reject", LangJapanese: "判断: approve / reject", LangSpanish: "Decisión: approve / reject"},

	MsgRelayPeerTitle:                    {LangEnglish: "Instance connections", LangChinese: "实例连接", LangTraditionalChinese: "實例連接", LangJapanese: "インスタンス接続", LangSpanish: "Conexiones de instancia"},
	MsgRelayPeerCandidate:                {LangEnglish: "Candidate address only. Port publication and external WSS reachability require separate verification.", LangChinese: "候选地址已生成不代表端口已公开或 WSS 可达。", LangTraditionalChinese: "候選地址不代表埠已公開或 WSS 可達。", LangJapanese: "候補アドレスです。公開ポートと外部 WSS 接続は別途検証が必要です。", LangSpanish: "Dirección candidata; publique el puerto y verifique WSS externamente."},
	MsgRelayPeerSetupRequired:            {LangEnglish: "No connection endpoint configured. Choose Generate invitation to set one up, or connect using another instance's invitation.", LangChinese: "尚未设置连接入口。点击“生成配对邀请”开始配置，或使用其他实例的邀请连接。", LangTraditionalChinese: "尚未設定連接入口。點擊「生成配對邀請」開始設定，或使用其他實例的邀請連接。", LangJapanese: "接続先が未設定です。「招待を生成」から設定するか、他のインスタンスの招待で接続してください。", LangSpanish: "No hay un punto de conexión configurado. Genere una invitación para configurarlo o use la de otra instancia."},
	MsgRelayPeerSetupInvite:              {LangEnglish: "First configure this instance's connection endpoint. Confirming sends the invitation file. Cloud Studio can generate the HTTPS URL when left blank; publish the chosen port and verify external access before pairing.", LangChinese: "请先设置本实例的连接入口，确认后自动发送邀请文件。Cloud Studio 的 HTTPS 地址可留空自动生成；配对前请公开所选端口并确认外部可访问。", LangTraditionalChinese: "請先設定本實例的連接入口，確認後自動傳送邀請檔案。Cloud Studio 的 HTTPS 位址可留空自動產生；配對前請公開所選埠並確認外部可存取。", LangJapanese: "最初にこのインスタンスの接続先を設定してください。確認すると招待ファイルを送信します。Cloud Studio の HTTPS URL は空欄なら自動生成されます。ペアリング前に選んだポートを公開し、外部から接続できることを確認してください。", LangSpanish: "Configure primero el punto de conexión. Al confirmar se envía la invitación. Cloud Studio genera la URL HTTPS si se deja vacía; publique el puerto y compruebe el acceso externo antes de emparejar."},
	MsgRelayPeerListen:                   {LangEnglish: "Provide an endpoint", LangChinese: "提供连接入口", LangTraditionalChinese: "提供連接入口", LangJapanese: "接続入口を提供", LangSpanish: "Ofrecer conexión"},
	MsgRelayPeerConnect:                  {LangEnglish: "Connect another instance", LangChinese: "连接其他实例", LangTraditionalChinese: "連接其他實例", LangJapanese: "別のインスタンスに接続", LangSpanish: "Conectar otra instancia"},
	MsgRelayPeerInvite:                   {LangEnglish: "Create invitation", LangChinese: "生成配对邀请", LangTraditionalChinese: "產生配對邀請", LangJapanese: "招待を作成", LangSpanish: "Crear invitación"},
	MsgRelayPeerPermissions:              {LangEnglish: "Permissions", LangChinese: "权限设置", LangTraditionalChinese: "權限設定", LangJapanese: "権限", LangSpanish: "Permisos"},
	MsgRelayPeerShare:                    {LangEnglish: "Read-only shares", LangChinese: "只读共享", LangTraditionalChinese: "唯讀分享", LangJapanese: "読み取り専用共有", LangSpanish: "Recursos de solo lectura"},
	MsgRelayPeerAlias:                    {LangEnglish: "Project alias", LangChinese: "项目对外别名", LangTraditionalChinese: "專案別名", LangJapanese: "プロジェクト別名", LangSpanish: "Alias de proyecto"},
	MsgRelayPeerAddress:                  {LangEnglish: "Update address", LangChinese: "修改访问地址", LangTraditionalChinese: "修改存取位址", LangJapanese: "アドレス変更", LangSpanish: "Cambiar dirección"},
	MsgRelayPeerConfirm:                  {LangEnglish: "Confirm", LangChinese: "确认", LangTraditionalChinese: "確認", LangJapanese: "確認", LangSpanish: "Confirmar"},
	MsgRelayPeerCancel:                   {LangEnglish: "Cancel", LangChinese: "取消", LangTraditionalChinese: "取消", LangJapanese: "キャンセル", LangSpanish: "Cancelar"},
	MsgRelayPeerVerified:                 {LangEnglish: "Target identity verified. Select projects and operations before requesting approval.", LangChinese: "目标身份已核验。选定项目和操作后确认申请。", LangTraditionalChinese: "目標身分已驗證。選定專案與操作後確認申請。", LangJapanese: "対象を検証しました。プロジェクトと操作を選択してください。", LangSpanish: "Identidad verificada. Seleccione proyectos y operaciones."},
	MsgRelayPeerPending:                  {LangEnglish: "Pairing awaits approval. Compare the code in both administrator windows.", LangChinese: "配对待批准，请核对两端管理员窗口的短码。", LangTraditionalChinese: "配對待核准，請核對兩端短碼。", LangJapanese: "承認待ちです。両管理者画面のコードを確認してください。", LangSpanish: "Emparejamiento pendiente. Compare ambos códigos."},
	MsgRelayPeerInviteSent:               {LangEnglish: "Invitation attached. Expires in 10 minutes, single use. Keep it out of model prompts and chat messages.", LangChinese: "邀请已作为文件发送，10 分钟有效、单次使用。请粘贴到连接表单，不要发给模型或作为聊天消息。", LangTraditionalChinese: "邀請已附檔，10 分鐘有效、單次使用。請貼到連接表單，不要發給模型。", LangJapanese: "招待を添付しました。有効期限は10分です。モデルやチャットに貼らず接続フォームに入力してください。", LangSpanish: "Invitación adjunta: un uso, 10 minutos. Péguela en el formulario, no en el chat ni en un prompt."},
	MsgRelayPeerSecureCLI:                {LangEnglish: "Use the local CLI: cc-connect relay peer --request-file <protected.json>. Never paste invitation secrets into chat. See docs/relay-peers.md.", LangChinese: "请使用本机 CLI：cc-connect relay peer --request-file <受保护的.json>。邀请凭据不要发到聊天，见 docs/relay-peers.md。", LangTraditionalChinese: "請使用本機 CLI：cc-connect relay peer --request-file <受保護的.json>。邀請憑據不要發到聊天。", LangJapanese: "ローカル CLI を使用: cc-connect relay peer --request-file <protected.json>。招待はチャットに貼らないでください。", LangSpanish: "Use el CLI local: cc-connect relay peer --request-file <protected.json>. No envíe secretos por chat."},
	MsgRelayPeerFormExpired:              {LangEnglish: "Form expired or belongs to another actor/session. Open a new form.", LangChinese: "表单过期或不属于当前用户和会话，请重新打开。", LangTraditionalChinese: "表單過期或不屬於目前使用者與會話。", LangJapanese: "フォームが期限切れ、または別の利用者のものです。", LangSpanish: "Formulario vencido o de otro usuario/sesión."},
	MsgKey("relay_field_alias"):          {LangEnglish: "Instance/project alias", LangChinese: "实例/项目别名", LangTraditionalChinese: "實例/專案別名", LangJapanese: "別名", LangSpanish: "Alias"},
	MsgKey("relay_field_mode"):           {LangEnglish: "Mode: cloudstudio / proxy / certificate", LangChinese: "入口模式：cloudstudio / proxy / certificate", LangTraditionalChinese: "入口模式：cloudstudio / proxy / certificate", LangJapanese: "モード: cloudstudio / proxy / certificate", LangSpanish: "Modo: cloudstudio / proxy / certificate"},
	MsgKey("relay_field_port"):           {LangEnglish: "Listener port", LangChinese: "监听端口", LangTraditionalChinese: "監聽埠", LangJapanese: "待受ポート", LangSpanish: "Puerto"},
	MsgKey("relay_field_url"):            {LangEnglish: "Public HTTPS URL (optional for Cloud Studio)", LangChinese: "公网 HTTPS 地址（Cloud Studio 可自动生成）", LangTraditionalChinese: "公開 HTTPS 位址", LangJapanese: "公開 HTTPS URL", LangSpanish: "URL HTTPS pública"},
	MsgKey("relay_field_certificate"):    {LangEnglish: "Certificate file (certificate mode)", LangChinese: "证书文件（certificate 模式）", LangTraditionalChinese: "憑證檔案", LangJapanese: "証明書ファイル", LangSpanish: "Archivo de certificado"},
	MsgKey("relay_field_key"):            {LangEnglish: "Private key file (certificate mode)", LangChinese: "私钥文件（certificate 模式）", LangTraditionalChinese: "私鑰檔案", LangJapanese: "秘密鍵ファイル", LangSpanish: "Archivo de clave"},
	MsgKey("relay_field_invitation"):     {LangEnglish: "Invitation (secret)", LangChinese: "配对邀请（保密）", LangTraditionalChinese: "配對邀請（保密）", LangJapanese: "招待（秘密）", LangSpanish: "Invitación secreta"},
	MsgKey("relay_field_source_project"): {LangEnglish: "Source project", LangChinese: "来源项目", LangTraditionalChinese: "來源專案", LangJapanese: "送信元プロジェクト", LangSpanish: "Proyecto de origen"},
	MsgKey("relay_field_target_project"): {LangEnglish: "Target project", LangChinese: "目标项目", LangTraditionalChinese: "目標專案", LangJapanese: "対象プロジェクト", LangSpanish: "Proyecto de destino"},
	MsgKey("relay_field_operations"):     {LangEnglish: "Operations: submit,query,stop,input,artifact,read", LangChinese: "操作：submit,query,stop,input,artifact,read", LangTraditionalChinese: "操作：submit,query,stop,input,artifact,read", LangJapanese: "操作: submit,query,stop,input,artifact,read", LangSpanish: "Operaciones: submit,query,stop,input,artifact,read"},
	MsgKey("relay_field_peer"):           {LangEnglish: "Paired instance alias", LangChinese: "已配对实例别名", LangTraditionalChinese: "已配對實例別名", LangJapanese: "接続先別名", LangSpanish: "Alias emparejado"},
	MsgKey("relay_field_share"):          {LangEnglish: "Share name", LangChinese: "共享名称", LangTraditionalChinese: "分享名稱", LangJapanese: "共有名", LangSpanish: "Nombre compartido"},
	MsgKey("relay_field_path"):           {LangEnglish: "Absolute shared directory", LangChinese: "共享目录绝对路径", LangTraditionalChinese: "分享目錄絕對路徑", LangJapanese: "共有ディレクトリ", LangSpanish: "Directorio absoluto"},
	MsgKey("relay_field_project"):        {LangEnglish: "Local project name", LangChinese: "本机实际项目名", LangTraditionalChinese: "本機專案名", LangJapanese: "ローカルプロジェクト", LangSpanish: "Proyecto local"},
	MsgRelayTaskNotice: {
		LangEnglish:            "Relay task %s · %s · %s. Result saved; chat notification does not mean the model has resumed.",
		LangChinese:            "协作任务 %s · %s · %s。结果已保存；聊天通知不代表模型已继续处理。",
		LangTraditionalChinese: "協作任務 %s · %s · %s。結果已儲存；聊天通知不代表模型已繼續處理。",
		LangJapanese:           "連携タスク %s · %s · %s。結果を保存しました。チャット通知はモデルの処理再開を意味しません。",
		LangSpanish:            "Tarea %s · %s · %s. Resultado guardado; la notificación no significa que el modelo haya reanudado el trabajo.",
	},
	MsgRelayTaskQuery: {
		LangEnglish:            "Task ID: %s. Retrieve with cc-connect relay query <task-id>; pending results remain available after this tool returns.",
		LangChinese:            "任务 ID：%s。使用 cc-connect relay query <任务ID> 查询；工具返回后仍可收取结果。",
		LangTraditionalChinese: "任務 ID：%s。使用 cc-connect relay query <任務ID> 查詢；工具返回後仍可收取結果。",
		LangJapanese:           "タスク ID: %s。cc-connect relay query <task-id> で結果を取得できます。",
		LangSpanish:            "ID: %s. Consulte cc-connect relay query <task-id>; el resultado sigue disponible tras el retorno de la herramienta.",
	},
	MsgRelayTaskContext: {
		LangEnglish:            "[Relay task %s. Reply normally. Export deliverables explicitly with cc-connect relay artifact export --task <task-id> --file <path>.]",
		LangChinese:            "[协作任务 %s。请正常回复；用 cc-connect relay artifact export --task <任务ID> --file <路径> 显式导出交付文件。]",
		LangTraditionalChinese: "[協作任務 %s。請正常回覆；用 cc-connect relay artifact export --task <任務ID> --file <路徑> 明確匯出交付檔案。]",
		LangJapanese:           "[連携タスク %s。通常どおり返信し、cc-connect relay artifact export --task <task-id> --file <path> で成果物を明示的に出力してください。]",
		LangSpanish:            "[Tarea %s. Responda normalmente. Exporte archivos con cc-connect relay artifact export --task <task-id> --file <path>.]",
	},
	MsgAutoRetryUnavailable: {
		LangEnglish:            "Automatic retry stopped: the original backend session is unavailable or its ID no longer matches the selected conversation.",
		LangChinese:            "自动重试已停止：原后端会话不可用，或会话 ID 与当前选择不一致。",
		LangTraditionalChinese: "自動重試已停止：原後端會話無法使用，或會話 ID 與目前選擇不一致。",
		LangJapanese:           "元のバックエンドセッションが利用できないか、ID が選択中の会話と一致しないため、自動再試行を停止しました。",
		LangSpanish:            "Se detuvo el reintento: la sesión original no está disponible o su ID no coincide con la conversación seleccionada.",
	},
	MsgAutoRetryNotReady: {
		LangEnglish:            "Automatic retry stopped because the previous turn could not be confirmed ready for continuation. The original session was not replaced.",
		LangChinese:            "无法确认上一轮已结束并可安全续接，已停止自动重试，未替换原会话。",
		LangTraditionalChinese: "無法確認上一輪已結束且可安全續接，已停止自動重試，未替換原對話。",
		LangJapanese:           "前の実行を安全に続行できると確認できないため自動再試行を停止しました。元の会話は変更していません。",
		LangSpanish:            "Se detuvo el reintento porque no se pudo confirmar que el turno anterior estuviera listo. No se reemplazó la conversación original.",
	},
	MsgAutoRetryTitle: {
		LangEnglish:            "Automatic Rate-Limit Retry",
		LangChinese:            "限流自动续跑",
		LangTraditionalChinese: "限流自動續跑",
		LangJapanese:           "レート制限の自動再試行",
		LangSpanish:            "Reintento automático por límite de tasa",
	},
	MsgAutoRetryOn: {
		LangEnglish:            "On",
		LangChinese:            "开启",
		LangTraditionalChinese: "開啟",
		LangJapanese:           "オン",
		LangSpanish:            "Activado",
	},
	MsgAutoRetryOff: {
		LangEnglish:            "Off",
		LangChinese:            "关闭",
		LangTraditionalChinese: "關閉",
		LangJapanese:           "オフ",
		LangSpanish:            "Desactivado",
	},
	MsgAutoRetryRefresh: {
		LangEnglish:            "Refresh",
		LangChinese:            "刷新",
		LangTraditionalChinese: "重新整理",
		LangJapanese:           "更新",
		LangSpanish:            "Actualizar",
	},
	MsgAutoRetryStatus: {
		LangEnglish:            "Bot: **%s**\nAutomatic retry: **%s**\n\nAll conversations of this bot; separate counters per conversation. Retry immediately, then after 15s and 60s (server minimums take precedence). Genuine assistant output or a successful tool result resets the counter. Three retries without progress stop the loop. Supported by all agents for explicit rate-limit errors.",
		LangChinese:            "机器人：**%s**\n自动续跑：**%s**\n\n开关作用于本机器人所有会话，次数各自独立。首次立即重试，连续失败后等待 15 秒、60 秒；优先遵守服务端等待时间。真实助手输出或工具成功立即清零，连续三次重试无进展则停止。所有 Agent 均支持，仅对明确的限流错误重试。",
		LangTraditionalChinese: "機器人：**%s**\n自動續跑：**%s**\n\n開關套用於此機器人的所有對話，次數各自獨立。立即、15 秒、60 秒重試；優先遵守伺服器等待時間。助手輸出或工具成功立即歸零，連續三次無進展則停止。所有 Agent 均支援，僅對明確的限流錯誤重試。",
		LangJapanese:           "ボット: **%s**\n自動再試行: **%s**\n\n会話ごとに計数。即時、15秒、60秒で再試行し、サーバー指定時間を優先します。応答やツール成功でリセット。進展なしで3回失敗したら停止。すべてのエージェントの明確なレート制限エラーに対応。",
		LangSpanish:            "Bot: **%s**\nReintento: **%s**\n\nContadores por conversación. Reintentos inmediato, a los 15s y 60s; se respeta el mínimo del servidor. Una respuesta real o herramienta exitosa reinicia el contador. Se detiene tras 3 reintentos sin progreso. Compatible con todos los agentes para errores explícitos de límite de solicitudes.",
	},
	MsgAutoRetryUsage: {
		LangEnglish:            "/autoretry [on|off]. Admin-only changes persist across restarts. Off cancels pending retries, not running work. Restart never replays old retries.",
		LangChinese:            "/autoretry [on|off]。管理员可切换，重启后保留。关闭取消待执行重试，不打断正在运行的任务。重启不补跑旧重试。",
		LangTraditionalChinese: "/autoretry [on|off]。管理員可切換，重新啟動後保留。關閉取消待執行重試，不中斷工作；重新啟動不補跑舊重試。",
		LangJapanese:           "/autoretry [on|off]。変更は管理者のみ。設定は永続化。オフは待機中の再試行だけを取消し、再起動後に再実行しません。",
		LangSpanish:            "/autoretry [on|off]. Cambios solo para administradores y persistentes. Desactivar cancela reintentos pendientes, no el trabajo en curso. Reiniciar no repite reintentos.",
	},
	MsgAutoRetryCount: {
		LangEnglish:            "This conversation: %d/3 retries since the last progress.",
		LangChinese:            "当前会话：距上次有效输出已重试 %d/3 次。",
		LangTraditionalChinese: "目前對話：上次有效輸出後已重試 %d/3 次。",
		LangJapanese:           "この会話: 最後の進展以降 %d/3 回再試行。",
		LangSpanish:            "Esta conversación: %d/3 reintentos desde el último progreso.",
	},
	MsgAutoRetryNext: {
		LangEnglish:            "Next retry no earlier than: %s",
		LangChinese:            "下次重试不早于：%s",
		LangTraditionalChinese: "下次重試不早於：%s",
		LangJapanese:           "次の再試行はこの時刻以降: %s",
		LangSpanish:            "Próximo reintento no antes de: %s",
	},
	MsgAutoRetryScheduled: {
		LangEnglish:            "Rate limit: preparing retry %d/3 in %s, in the same conversation. New input, stop, or /autoretry off cancels the pending retry.",
		LangChinese:            "临时限流：准备第 %d/3 次原会话续跑，等待 %s。新输入、停止或关闭自动续跑可取消等待。",
		LangTraditionalChinese: "暫時限流：準備第 %d/3 次原對話續跑，等待 %s。新輸入、停止或關閉可取消等待。",
		LangJapanese:           "レート制限: 同じ会話で %d/3 回目を %s 後に再試行。新規入力、停止、オフで待機を取消します。",
		LangSpanish:            "Límite temporal: preparando reintento %d/3 en %s en la misma conversación. Una nueva entrada, parar o desactivar cancela la espera.",
	},
	MsgAutoRetryExhausted: {
		LangEnglish:            "Automatic retry stopped after three consecutive retries without effective output. You can continue manually.",
		LangChinese:            "连续三次自动重试均无有效输出，已停止本次自动续跑。可以手动继续。",
		LangTraditionalChinese: "連續三次自動重試均無有效輸出，已停止。可手動繼續。",
		LangJapanese:           "有効な出力なしで3回再試行したため停止しました。手動で続行できます。",
		LangSpanish:            "Se detuvo tras tres reintentos consecutivos sin salida efectiva. Puedes continuar manualmente.",
	},
	MsgAutoRetryPrompt: {
		LangEnglish:            "[Automatic continuation] The previous attempt was interrupted by a temporary rate limit. Keep the original task scope and authorization, and continue unfinished work using this conversation's context. Avoid repeating completed operations. If the task is complete or needs a user decision, stop and explain.",
		LangChinese:            "【自动续跑】上一轮因临时限流中断。请保持原任务范围和授权，基于本会话上下文继续未完成的工作，避免重复已完成的操作。若任务已完成或需要用户决定，请停止并说明。",
		LangTraditionalChinese: "【自動續跑】上一輪因暫時限流中斷。請保持原任務範圍和授權，基於此對話繼續未完成的工作，避免重複已完成的操作。若已完成或需使用者決定，請停止並說明。",
		LangJapanese:           "[自動続行] 前回は一時的なレート制限で中断しました。元の範囲と権限を守り、この会話の未完了作業を続けてください。完了済み操作は繰り返さず、完了またはユーザー判断が必要なら停止して説明してください。",
		LangSpanish:            "[Continuación automática] El intento anterior se interrumpió por un límite temporal. Mantén el alcance y autorización originales y continúa el trabajo pendiente en esta conversación. No repitas operaciones completadas. Si terminó o requiere decisión del usuario, detente y explica.",
	},
	MsgBuiltinCmdAutoRetry: {
		LangEnglish:            "Automatic rate-limit retry (/autoretry [on|off])",
		LangChinese:            "限流自动续跑开关（/autoretry [on|off]）",
		LangTraditionalChinese: "限流自動續跑開關（/autoretry [on|off]）",
		LangJapanese:           "レート制限の自動再試行（/autoretry [on|off]）",
		LangSpanish:            "Reintento automático por límite de tasa (/autoretry [on|off])",
	},
	MsgStarting: {
		LangEnglish:            "⏳ Processing...",
		LangChinese:            "⏳ 处理中...",
		LangTraditionalChinese: "⏳ 處理中...",
		LangJapanese:           "⏳ 処理中...",
		LangSpanish:            "⏳ Procesando...",
	},
	MsgThinking: {
		LangEnglish: "💭 %s",
		LangChinese: "💭 %s",
	},
	MsgTool: {
		LangEnglish:            "🔧 **Tool #%d: %s**\n---\n%s",
		LangChinese:            "🔧 **工具 #%d: %s**\n---\n%s",
		LangTraditionalChinese: "🔧 **工具 #%d: %s**\n---\n%s",
		LangJapanese:           "🔧 **ツール #%d: %s**\n---\n%s",
		LangSpanish:            "🔧 **Herramienta #%d: %s**\n---\n%s",
	},
	MsgToolResult: {
		LangEnglish:            "📤 **%s**\n---\n%s",
		LangChinese:            "📤 **%s**\n---\n%s",
		LangTraditionalChinese: "📤 **%s**\n---\n%s",
		LangJapanese:           "📤 **%s**\n---\n%s",
		LangSpanish:            "📤 **%s**\n---\n%s",
	},
	MsgToolResultFmtStatus: {
		LangEnglish:            "Status",
		LangChinese:            "状态",
		LangTraditionalChinese: "狀態",
		LangJapanese:           "ステータス",
		LangSpanish:            "Estado",
	},
	MsgToolResultFmtExit: {
		LangEnglish:            "Exit",
		LangChinese:            "退出码",
		LangTraditionalChinese: "結束代碼",
		LangJapanese:           "終了コード",
		LangSpanish:            "Salida",
	},
	MsgToolResultFmtNoOutput: {
		LangEnglish:            "No output",
		LangChinese:            "无输出",
		LangTraditionalChinese: "無輸出",
		LangJapanese:           "出力なし",
		LangSpanish:            "Sin salida",
	},
	MsgToolResultFmtOk: {
		LangEnglish:            "ok",
		LangChinese:            "ok",
		LangTraditionalChinese: "ok",
		LangJapanese:           "ok",
		LangSpanish:            "ok",
	},
	MsgToolResultFmtFailed: {
		LangEnglish:            "failed",
		LangChinese:            "failed",
		LangTraditionalChinese: "failed",
		LangJapanese:           "failed",
		LangSpanish:            "fallido",
	},
	MsgExecutionStopped: {
		LangEnglish:            "⏹ Execution stopped.",
		LangChinese:            "⏹ 执行已停止。",
		LangTraditionalChinese: "⏹ 執行已停止。",
		LangJapanese:           "⏹ 実行を停止しました。",
		LangSpanish:            "⏹ Ejecución detenida.",
	},
	MsgSessionCloseFailed: {
		LangEnglish:            "⚠️ Warning: the stopped session's background process could not be confirmed killed. It may still be running and using its old credentials.",
		LangChinese:            "⚠️ 警告：已停止会话的后台进程未能确认已终止，可能仍在运行并占用原有凭证。",
		LangTraditionalChinese: "⚠️ 警告：已停止會話的後台進程未能確認已終止，可能仍在運行並佔用原有憑證。",
		LangJapanese:           "⚠️ 警告：停止したセッションのバックグラウンドプロセスの終了を確認できませんでした。まだ実行中で、以前の認証情報を使用している可能性があります。",
		LangSpanish:            "⚠️ Advertencia: no se pudo confirmar que el proceso en segundo plano de la sesión detenida haya finalizado. Podría seguir en ejecución usando sus credenciales anteriores.",
	},
	MsgSessionResumeUnsafe: {
		LangEnglish:            "⚠️ The previous process could not be confirmed stopped, so this conversation was NOT resumed — a brand-new session was started instead (earlier context is not carried over). This avoids two agents acting on the same conversation.",
		LangChinese:            "⚠️ 上一个进程未能确认已停止，因此没有续接原会话，已为你开启全新会话（此前上下文未带入）。这是为了避免两个智能体同时操作同一个会话。",
		LangTraditionalChinese: "⚠️ 上一個行程未能確認已停止，因此沒有續接原會話，已為你開啟全新會話（先前上下文未帶入）。這是為了避免兩個智能體同時操作同一個會話。",
		LangJapanese:           "⚠️ 前のプロセスの停止を確認できなかったため、会話を再開せず新しいセッションを開始しました（以前の文脈は引き継がれません）。同じ会話を2つのエージェントが操作するのを防ぐためです。",
		LangSpanish:            "⚠️ No se pudo confirmar que el proceso anterior se detuviera, así que no se reanudó esta conversación: se inició una sesión nueva (sin el contexto anterior). Así se evita que dos agentes actúen sobre la misma conversación.",
	},
	MsgSessionCancelled: {
		LangEnglish:            "Session cancelled. Ready for new instructions.",
		LangChinese:            "会话已取消。可以继续新的对话。",
		LangTraditionalChinese: "會話已取消。可以繼續新的對話。",
		LangJapanese:           "セッションをキャンセルしました。新しい指示を受け付けます。",
		LangSpanish:            "Sesion cancelada. Listo para nuevas instrucciones.",
	},
	MsgNoExecution: {
		LangEnglish:            "No execution in progress.",
		LangChinese:            "没有正在执行的任务。",
		LangTraditionalChinese: "沒有正在執行的任務。",
		LangJapanese:           "実行中のタスクはありません。",
		LangSpanish:            "No hay ejecución en progreso.",
	},
	MsgPreviousProcessing: {
		LangEnglish:            "⏳ Previous request still processing. Use `/ps <message>` to send a P.S. to the running task.",
		LangChinese:            "⏳ 上一个请求仍在处理中。使用 `/ps <消息>` 可向正在执行的任务追加补充信息。",
		LangTraditionalChinese: "⏳ 上一個請求仍在處理中。使用 `/ps <訊息>` 可向正在執行的任務追加補充資訊。",
		LangJapanese:           "⏳ 前のリクエストを処理中です。`/ps <メッセージ>` で実行中のタスクに補足情報を送れます。",
		LangSpanish:            "⏳ La solicitud anterior aún se está procesando. Use `/ps <mensaje>` para enviar un P.S. a la tarea en curso.",
	},
	MsgMessageQueued: {
		LangEnglish:            "📬 Message received — will process after the current task finishes.",
		LangChinese:            "📬 消息已收到，将在当前任务完成后处理。",
		LangTraditionalChinese: "📬 訊息已收到，將在目前任務完成後處理。",
		LangJapanese:           "📬 メッセージを受信しました。現在のタスク完了後に処理します。",
		LangSpanish:            "📬 Mensaje recibido — se procesará después de que termine la tarea actual.",
	},
	MsgQueueFull: {
		LangEnglish:            "📬 Message queue is full (%d pending). Please wait for current tasks to complete.",
		LangChinese:            "📬 消息队列已满（%d 条待处理）。请等待当前任务完成。",
		LangTraditionalChinese: "📬 訊息佇列已滿（%d 則待處理）。請等待目前任務完成。",
		LangJapanese:           "📬 メッセージキューが満杯です（%d 件待ち）。現在のタスク完了をお待ちください。",
		LangSpanish:            "📬 La cola de mensajes está llena (%d pendientes). Espere a que las tareas actuales se completen.",
	},
	MsgNoToolsAllowed: {
		LangEnglish:            "No tools pre-allowed.\nUsage: `/allow <tool_name>`\nExample: `/allow Bash`",
		LangChinese:            "尚未预授权任何工具。\n用法: `/allow <工具名>`\n示例: `/allow Bash`",
		LangTraditionalChinese: "尚未預授權任何工具。\n用法: `/allow <工具名>`\n範例: `/allow Bash`",
		LangJapanese:           "事前許可されたツールはありません。\n使い方: `/allow <ツール名>`\n例: `/allow Bash`",
		LangSpanish:            "No hay herramientas pre-autorizadas.\nUso: `/allow <nombre_herramienta>`\nEjemplo: `/allow Bash`",
	},
	MsgCurrentTools: {
		LangEnglish:            "Pre-allowed tools: %s",
		LangChinese:            "预授权的工具: %s",
		LangTraditionalChinese: "預授權的工具: %s",
		LangJapanese:           "事前許可済みツール: %s",
		LangSpanish:            "Herramientas pre-autorizadas: %s",
	},
	MsgCurrentSession: {
		LangEnglish:            "📌 Current session\nName: %s\nSession ID: %s\nLocal messages: %d",
		LangChinese:            "📌 当前会话\n名称: %s\n会话 ID: %s\n本地消息数: %d",
		LangTraditionalChinese: "📌 目前工作階段\n名稱: %s\n工作階段 ID: %s\n本機訊息數: %d",
		LangJapanese:           "📌 現在のセッション\n名前: %s\nセッション ID: %s\nローカルメッセージ数: %d",
		LangSpanish:            "📌 Sesión actual\nNombre: %s\nID de sesión: %s\nMensajes locales: %d",
	},
	MsgToolAuthNotSupported: {
		LangEnglish:            "This agent does not support tool authorization.",
		LangChinese:            "此代理不支持工具授权。",
		LangTraditionalChinese: "此代理不支援工具授權。",
		LangJapanese:           "このエージェントはツール認可をサポートしていません。",
		LangSpanish:            "Este agente no soporta la autorización de herramientas.",
	},
	MsgToolAllowFailed: {
		LangEnglish:            "Failed to allow tool: %v",
		LangChinese:            "授权工具失败: %v",
		LangTraditionalChinese: "授權工具失敗: %v",
		LangJapanese:           "ツール許可に失敗しました: %v",
		LangSpanish:            "Error al autorizar herramienta: %v",
	},
	MsgToolAllowedNew: {
		LangEnglish:            "✅ Tool `%s` pre-allowed. Takes effect on next session.",
		LangChinese:            "✅ 工具 `%s` 已预授权。将在下次会话生效。",
		LangTraditionalChinese: "✅ 工具 `%s` 已預授權。將在下次會話生效。",
		LangJapanese:           "✅ ツール `%s` を事前許可しました。次のセッションから有効になります。",
		LangSpanish:            "✅ Herramienta `%s` pre-autorizada. Se aplicará en la próxima sesión.",
	},
	MsgError: {
		LangEnglish:            "❌ Error: %v",
		LangChinese:            "❌ 错误: %v",
		LangTraditionalChinese: "❌ 錯誤: %v",
		LangJapanese:           "❌ エラー: %v",
		LangSpanish:            "❌ Error: %v",
	},
	MsgHandoff: {
		LangEnglish:            "Offer a session work-log snapshot to a bound local or remote project",
		LangChinese:            "将会话工作记录快照转交给本机或跨实例已绑定项目",
		LangTraditionalChinese: "將會話工作記錄快照轉交給本機或跨實例已綁定專案",
		LangJapanese:           "セッションの作業ログを連携済みのローカルまたは別インスタンスのプロジェクトに引き継ぐ",
		LangSpanish:            "Transferir una instantánea del registro de trabajo a un proyecto vinculado local o remoto",
	},
	MsgHandoffUsage: {
		LangEnglish:            "/handoff <project[@instance]> [list number] offers a snapshot of the session work log (visible messages, tool progress/results and native summaries). The recipient must accept in private. Available projects: %s",
		LangChinese:            "/handoff <项目名[@实例]> [列表序号] 转交会话工作记录快照（含可见消息、工具进展/结果和原生摘要），默认当前会话。对方需在私聊中确认。可用项目：%s",
		LangTraditionalChinese: "/handoff <專案名[@實例]> [列表序號] 轉交會話工作記錄快照（含可見訊息、工具進展/結果和原生摘要），預設目前會話。對方需在私聊中確認。可用專案：%s",
		LangJapanese:           "/handoff <プロジェクト[@インスタンス]> [一覧番号] でセッションの作業ログのスナップショット（表示メッセージ、ツールの進捗/結果、ネイティブ要約を含む）を送信します。受信側の個別チャットで承認が必要です。候補：%s",
		LangSpanish:            "/handoff <proyecto[@instancia]> [número de lista] ofrece una instantánea del registro de trabajo de la sesión (mensajes visibles, progreso/resultados de herramientas y resúmenes nativos). El destinatario debe aceptar en privado. Proyectos: %s",
	},
	MsgHandoffSetup: {
		LangEnglish:            "To set up handoff:\n1. An admin sends `/relay on`.\n2. In the target project's private chat, send `/bind here`.\n3. In this source project's private chat, send `/bind <target project>`. Then use `/handoff` to choose a target.",
		LangChinese:            "配置会话转交：\n1. 管理员发送 `/relay on`。\n2. 在目标项目的私聊中发送 `/bind here`。\n3. 在当前来源项目（如 Codex）的私聊中发送 `/bind <目标项目名>`。完成后再发送 `/handoff` 选择目标。",
		LangTraditionalChinese: "設定會話轉交：\n1. 管理員傳送 `/relay on`。\n2. 在目標專案的私聊中傳送 `/bind here`。\n3. 在目前來源專案的私聊中傳送 `/bind <目標專案名>`。完成後再傳送 `/handoff` 選擇目標。",
		LangJapanese:           "引き継ぎの設定:\n1. 管理者が `/relay on` を送信します。\n2. 受信先プロジェクトの個別チャットで `/bind here` を送信します。\n3. 送信元プロジェクトの個別チャットで `/bind <受信先プロジェクト>` を送信します。その後 `/handoff` で選択します。",
		LangSpanish:            "Configura la transferencia:\n1. Un administrador envía `/relay on`.\n2. En el chat privado del proyecto receptor, envía `/bind here`.\n3. En el chat privado del proyecto de origen, envía `/bind <proyecto receptor>`. Después usa `/handoff` para elegir el destino.",
	},
	MsgHandoffUnavailable: {
		LangEnglish:            "Handoff unavailable. Check /relay, the private /bind route, permissions and the invitation. Request a new invitation if needed.",
		LangChinese:            "无法转交。请检查 /relay、私聊 /bind 绑定、权限和邀请是否有效，必要时重新发起。",
		LangTraditionalChinese: "無法轉交。請檢查 /relay、私聊 /bind 綁定、權限與邀請是否有效，必要時重新發起。",
		LangJapanese:           "引き継げません。/relay、個別の /bind、権限、招待を確認し、必要なら再送してください。",
		LangSpanish:            "Transferencia no disponible. Comprueba /relay, la vinculación privada /bind, los permisos y la invitación. Solicita otra si es necesario.",
	},
	MsgHandoffInvite: {
		LangEnglish:            "%s offers a session work-log snapshot. To prepare a new session, send the following within 10 minutes. No tasks start until your next message.\n/handoff accept %s",
		LangChinese:            "%s 请求转交会话工作记录快照。要在新会话中接手，请在 10 分钟内发送下列命令。确认后等待你的下一条消息，不自动执行任务。\n/handoff accept %s",
		LangTraditionalChinese: "%s 請求轉交會話工作記錄快照。要在新會話中接手，請在 10 分鐘內傳送下列命令。確認後等待你的下一則訊息，不自動執行任務。\n/handoff accept %s",
		LangJapanese:           "%s がセッションの作業ログのスナップショットを共有します。新しいセッションで受け取るには 10 分以内に次を送信してください。次のメッセージまで実行しません。\n/handoff accept %s",
		LangSpanish:            "%s ofrece una instantánea del registro de trabajo de la sesión. Envía lo siguiente en 10 minutos para preparar una sesión nueva. No se ejecutará nada hasta tu próximo mensaje.\n/handoff accept %s",
	},
	MsgHandoffInviteTitle: {
		LangEnglish:            "%s requests a conversation handoff",
		LangChinese:            "%s 请求交接会话",
		LangTraditionalChinese: "%s 請求交接會話",
		LangJapanese:           "%s から会話の引き継ぎ依頼",
		LangSpanish:            "%s solicita transferir una conversación",
	},
	MsgHandoffInviteBody: {
		LangEnglish:            "Click **Accept handoff** to approve this handoff. A new session containing the session work-log snapshot will be created and switched to immediately.\n\nNothing changes and no task runs until you click; every handoff requires your approval. The invitation expires in 10 minutes.",
		LangChinese:            "点击下方 **同意交接** 即同意本次交接：将立即新建并切换到包含会话工作记录快照的新会话。\n\n在你点击之前不会切换当前会话，也不会自动执行任务；每次交接都需要你单独同意。邀请 10 分钟内有效。",
		LangTraditionalChinese: "點擊下方 **同意交接** 即同意本次交接：將立即新建並切換到包含會話工作記錄快照的新會話。\n\n在你點擊之前不會切換目前會話，也不會自動執行任務；每次交接都需要你單獨同意。邀請 10 分鐘內有效。",
		LangJapanese:           "下の **引き継ぎを承認** を押すと今回の引き継ぎに同意します。セッションの作業ログのスナップショットを含む新しいセッションを作成し、すぐに切り替えます。\n\n押すまで現在のセッションは切り替わらず、タスクも自動実行されません。引き継ぎごとに承認が必要です。招待は 10 分間有効です。",
		LangSpanish:            "Pulsa **Aceptar transferencia** para aprobar esta transferencia: se creará una nueva sesión con la instantánea del registro de trabajo de la sesión y se activará de inmediato.\n\nNada cambia ni se ejecuta ninguna tarea hasta que pulses; cada transferencia requiere tu aprobación. La invitación caduca en 10 minutos.",
	},
	MsgHandoffAcceptButton: {
		LangEnglish:            "Accept handoff",
		LangChinese:            "同意交接",
		LangTraditionalChinese: "同意交接",
		LangJapanese:           "引き継ぎを承認",
		LangSpanish:            "Aceptar transferencia",
	},
	MsgHandoffSource: {
		LangEnglish: "Source session: %s", LangChinese: "来源会话：%s", LangTraditionalChinese: "來源會話：%s", LangJapanese: "送信元セッション：%s", LangSpanish: "Sesión de origen: %s",
	},
	MsgHandoffPickerHelp: {
		LangEnglish:            "Choose linked projects and send invitations. One readable snapshot is shared; each recipient must accept separately. No task runs automatically and the source conversation is unchanged.",
		LangChinese:            "选择已绑定的目标并发送邀请。同一份可读上下文快照分别交接，各接收方需单独同意；不会自动执行任务，原会话保持不变。",
		LangTraditionalChinese: "選擇已綁定的目標並傳送邀請。同一份可讀上下文快照分別交接，各接收方需單獨同意；不會自動執行工作，原會話保持不變。",
		LangJapanese:           "連携済みの宛先を選んで招待します。同じ読める履歴を共有し、各受信者が個別に承認します。タスクは自動実行せず、元の会話は変更しません。",
		LangSpanish:            "Selecciona proyectos vinculados y envía invitaciones. Se comparte una instantánea legible; cada destinatario debe aceptar. No se ejecuta ninguna tarea automáticamente ni cambia la conversación original.",
	},
	MsgHandoffPickerPage: {
		LangEnglish: "Page %d/%d; selected %d (maximum %d)", LangChinese: "第 %d/%d 页，已选 %d 个（最多 %d 个）", LangTraditionalChinese: "第 %d/%d 頁，已選 %d 個（最多 %d 個）", LangJapanese: "%d/%d ページ、%d 件選択（最大 %d 件）", LangSpanish: "Página %d/%d; seleccionados %d (máximo %d)",
	},
	MsgHandoffTargets: {
		LangEnglish: "Target projects (multiple)", LangChinese: "选择目标（可多选）", LangTraditionalChinese: "選擇目標（可多選）", LangJapanese: "宛先（複数選択）", LangSpanish: "Proyectos de destino (varios)",
	},
	MsgHandoffFilter: {
		LangEnglish: "Search targets; apply with Refresh", LangChinese: "搜索目标，点击刷新应用", LangTraditionalChinese: "搜尋目標，點擊重新整理套用", LangJapanese: "宛先を検索（更新で適用）", LangSpanish: "Buscar destinos; aplicar con Actualizar",
	},
	MsgHandoffSend: {
		LangEnglish: "Send handoff invitations", LangChinese: "发送交接邀请", LangTraditionalChinese: "傳送交接邀請", LangJapanese: "引き継ぎ招待を送信", LangSpanish: "Enviar invitaciones",
	},
	MsgHandoffClear: {
		LangEnglish: "Clear selection", LangChinese: "清空选择", LangTraditionalChinese: "清空選擇", LangJapanese: "選択を解除", LangSpanish: "Limpiar selección",
	},
	MsgHandoffRefresh: {
		LangEnglish: "Refresh targets / receipt", LangChinese: "刷新目标／回执", LangTraditionalChinese: "重新整理目標／回執", LangJapanese: "宛先／結果を更新", LangSpanish: "Actualizar destinos / resultado",
	},
	MsgHandoffCancel: {
		LangEnglish: "Cancel", LangChinese: "取消", LangTraditionalChinese: "取消", LangJapanese: "キャンセル", LangSpanish: "Cancelar",
	},
	MsgHandoffPrevious: {
		LangEnglish: "Previous page", LangChinese: "上一页", LangTraditionalChinese: "上一頁", LangJapanese: "前のページ", LangSpanish: "Página anterior",
	},
	MsgHandoffNext: {
		LangEnglish: "Next page", LangChinese: "下一页", LangTraditionalChinese: "下一頁", LangJapanese: "次のページ", LangSpanish: "Página siguiente",
	},
	MsgHandoffTextControls: {
		LangEnglish:            "Text controls: /handoff select toggle %s <number>; /handoff select send %s; /handoff select find %s <search text>. The single-target /handoff <project> command is unchanged.",
		LangChinese:            "文字操作：/handoff select toggle %s <目标编号> 切换选择；/handoff select send %s 发送；/handoff select find %s <关键词> 搜索。原有 /handoff <项目名> 单目标命令仍可用。",
		LangTraditionalChinese: "文字操作：/handoff select toggle %s <目標編號> 切換選擇；/handoff select send %s 傳送；/handoff select find %s <關鍵詞> 搜尋。原有 /handoff <專案名> 單目標命令仍可用。",
		LangJapanese:           "文字操作：/handoff select toggle %s <番号>、/handoff select send %s、/handoff select find %s <検索語>。/handoff <宛先> も従来どおり使えます。",
		LangSpanish:            "Controles: /handoff select toggle %s <número>; /handoff select send %s; /handoff select find %s <texto>. /handoff <proyecto> sigue disponible.",
	},
	MsgHandoffPickerStale: {
		LangEnglish:            "This picker expired, changed, or belongs to another conversation. Reopen /handoff before sending.",
		LangChinese:            "选择卡片已过期、来源会话已变化，或不属于当前聊天。请重新打开 /handoff 后再发送。",
		LangTraditionalChinese: "選擇卡片已過期、來源會話已變化，或不屬於目前聊天。請重新開啟 /handoff 後再傳送。",
		LangJapanese:           "選択画面が期限切れ、変更済み、または別の会話のものです。/handoff を開き直してください。",
		LangSpanish:            "El selector caducó, cambió o pertenece a otra conversación. Abre /handoff de nuevo.",
	},
	MsgHandoffCancelled: {
		LangEnglish: "Selection cancelled. No invitations were sent.", LangChinese: "已取消选择，没有发送邀请。", LangTraditionalChinese: "已取消選擇，沒有傳送邀請。", LangJapanese: "選択をキャンセルしました。招待は送信していません。", LangSpanish: "Selección cancelada. No se enviaron invitaciones.",
	},
	MsgHandoffChooseTargets: {
		LangEnglish: "Select 1-100 target projects before sending.", LangChinese: "请先选择 1-100 个目标再发送。", LangTraditionalChinese: "請先選擇 1-100 個目標再傳送。", LangJapanese: "送信前に 1-100 件の宛先を選択してください。", LangSpanish: "Selecciona entre 1 y 100 destinos antes de enviar.",
	},
	MsgHandoffNoFailed: {
		LangEnglish: "There are no confirmed failures to retry. Uncertain deliveries are never resent automatically.", LangChinese: "没有可重试的明确失败项；结果待确认的邀请不会自动重发。", LangTraditionalChinese: "沒有可重試的明確失敗項；結果待確認的邀請不會自動重傳。", LangJapanese: "再試行できる確定した失敗はありません。不明な送信は自動で再送しません。", LangSpanish: "No hay fallos confirmados para reintentar. No se reenvían resultados inciertos.",
	},
	MsgHandoffUnknownHelp: {
		LangEnglish: "Delivery is not confirmed. Check the recipient or refresh this receipt; do not send another invitation while the outcome is uncertain.", LangChinese: "发送结果待确认。请查看接收方或刷新回执，结果不明时不要另发邀请。", LangTraditionalChinese: "傳送結果待確認。請查看接收方或重新整理回執，結果不明時不要另發邀請。", LangJapanese: "送信結果は未確認です。受信側を確認するか結果を更新し、結果が不明な間は再送しないでください。", LangSpanish: "Entrega sin confirmar. Revisa al destinatario o actualiza el resultado; no envíes otra invitación mientras sea incierto.",
	},
	MsgHandoffReport: {
		LangEnglish: "Handoff results", LangChinese: "交接回执", LangTraditionalChinese: "交接回執", LangJapanese: "引き継ぎ結果", LangSpanish: "Resultados de transferencia",
	},
	MsgHandoffBatchSummary: {
		LangEnglish: "Sent: %d; failed: %d; uncertain: %d; pending: %d", LangChinese: "已发送 %d；失败 %d；待确认 %d；待发送 %d", LangTraditionalChinese: "已傳送 %d；失敗 %d；待確認 %d；待傳送 %d", LangJapanese: "送信済み %d、失敗 %d、未確認 %d、待機 %d", LangSpanish: "Enviados: %d; fallidos: %d; inciertos: %d; pendientes: %d",
	},
	MsgHandoffPendingState: {
		LangEnglish: "Pending", LangChinese: "待发送", LangTraditionalChinese: "待傳送", LangJapanese: "待機中", LangSpanish: "Pendiente",
	},
	MsgHandoffSentState: {
		LangEnglish: "Invitation sent", LangChinese: "邀请已发送", LangTraditionalChinese: "邀請已傳送", LangJapanese: "招待を送信済み", LangSpanish: "Invitación enviada",
	},
	MsgHandoffFailedState: {
		LangEnglish: "Confirmed failure", LangChinese: "明确失败", LangTraditionalChinese: "明確失敗", LangJapanese: "失敗を確認", LangSpanish: "Fallo confirmado",
	},
	MsgHandoffUnknownState: {
		LangEnglish: "Delivery unconfirmed", LangChinese: "结果待确认", LangTraditionalChinese: "結果待確認", LangJapanese: "送信結果が未確認", LangSpanish: "Entrega sin confirmar",
	},
	MsgHandoffSummary: {
		LangEnglish: "Back to summary", LangChinese: "返回汇总", LangTraditionalChinese: "返回彙總", LangJapanese: "概要に戻る", LangSpanish: "Volver al resumen",
	},
	MsgHandoffDetails: {
		LangEnglish: "View delivery details", LangChinese: "查看发送明细", LangTraditionalChinese: "查看傳送明細", LangJapanese: "送信の詳細を表示", LangSpanish: "Ver detalles de entrega",
	},
	MsgHandoffRetry: {
		LangEnglish: "Retry confirmed failures only", LangChinese: "仅重试失败项", LangTraditionalChinese: "僅重試失敗項", LangJapanese: "確定した失敗のみ再試行", LangSpanish: "Reintentar solo fallos confirmados",
	},
	MsgHandoffSent: {
		LangEnglish:            "Invitation card sent to %s. Waiting for the recipient to accept (10 minutes). The source conversation is unchanged.",
		LangChinese:            "邀请卡片已发送到 %s，等待对方点击同意（10 分钟内有效）。原会话保持不变。",
		LangTraditionalChinese: "邀請卡片已傳送到 %s，等待對方點擊同意（10 分鐘內有效）。原會話保持不變。",
		LangJapanese:           "%s に招待カードを送りました。受信側の承認を 10 分間待ちます。元の会話は変更されません。",
		LangSpanish:            "Tarjeta de invitación enviada a %s. Se espera la aceptación durante 10 minutos. La conversación original no cambia.",
	},
	MsgHandoffName: {
		LangEnglish:            "Handoff from %s",
		LangChinese:            "来自 %s 的转交",
		LangTraditionalChinese: "來自 %s 的轉交",
		LangJapanese:           "%s からの引き継ぎ",
		LangSpanish:            "Transferencia de %s",
	},
	MsgHandoffRemoteUpgrade: {
		LangEnglish:            "The receiving instance must be upgraded to support cross-instance /handoff. No session was changed.",
		LangChinese:            "对方实例需要升级后才能使用跨实例 /handoff。没有切换任何会话。",
		LangTraditionalChinese: "對方實例需要升級後才能使用跨實例 /handoff。沒有切換任何會話。",
		LangJapanese:           "別インスタンスへの /handoff には受信側の更新が必要です。セッションは変更されていません。",
		LangSpanish:            "Actualiza la instancia receptora para usar /handoff entre instancias. No se cambió ninguna sesión.",
	},
	MsgHandoffRemoteOffline: {
		LangEnglish:            "The handoff peer is offline or disconnected. Check the invitation and reconnect before retrying. No task starts automatically.",
		LangChinese:            "交接对方离线或连接中断。请核对邀请状态并恢复连接后再重试，不会自动执行任务。",
		LangTraditionalChinese: "交接對方離線或連線中斷。請核對邀請狀態並恢復連線後再重試，不會自動執行任務。",
		LangJapanese:           "引き継ぎ先がオフラインまたは切断されています。招待を確認し、再接続後に再試行してください。タスクは自動実行されません。",
		LangSpanish:            "La instancia está desconectada. Comprueba la invitación y vuelve a conectarla antes de reintentar. Ninguna tarea se inicia automáticamente.",
	},
	MsgHandoffRemoteTimeout: {
		LangEnglish:            "Handoff confirmation timed out. Check the invitation and connection before retrying. No task was started automatically.",
		LangChinese:            "交接确认超时。请先核对邀请和连接状态再重试，没有自动执行任务。",
		LangTraditionalChinese: "交接確認逾時。請先核對邀請和連線狀態再重試，沒有自動執行任務。",
		LangJapanese:           "引き継ぎの確認がタイムアウトしました。再試行前に招待と接続を確認してください。タスクは自動実行されていません。",
		LangSpanish:            "La confirmación agotó el tiempo. Comprueba la invitación y la conexión antes de reintentar. No se inició ninguna tarea automáticamente.",
	},
	MsgHandoffAccepted: {
		LangEnglish:            "%s accepted the handoff and prepared a new session. Your source conversation is unchanged.",
		LangChinese:            "%s 已同意交接并准备好新会话。你的来源会话保持不变。",
		LangTraditionalChinese: "%s 已同意交接並準備好新會話。你的來源會話保持不變。",
		LangJapanese:           "%s が引き継ぎを承認し、新しいセッションを準備しました。元の会話は変更されていません。",
		LangSpanish:            "%s aceptó la transferencia y preparó una sesión nueva. La conversación de origen no cambia.",
	},
	MsgCleanEncrypted: {
		LangEnglish:            "Clean encrypted history without changing the Codex thread",
		LangChinese:            "清理加密历史，保留原 Codex 会话",
		LangTraditionalChinese: "清理加密歷史，保留原 Codex 會話",
		LangJapanese:           "元の Codex セッションを保って暗号化履歴を除去",
		LangSpanish:            "Limpiar historial cifrado sin cambiar la sesión Codex",
	},
	MsgEncryptedCleanupButton: {
		LangEnglish:            "Clean Encrypted Fields",
		LangChinese:            "清理加密字段",
		LangTraditionalChinese: "清理加密欄位",
		LangJapanese:           "暗号化フィールドを除去",
		LangSpanish:            "Limpiar campos cifrados",
	},
	MsgEncryptedCleanupOffer: {
		LangEnglish:            "Encrypted history was rejected. Clean Encrypted Fields backs up and removes ALL historical reasoning ciphertext while keeping thread %s and readable history. Alternatively, recover into a fresh session while leaving the original file intact. Automatic cleanup and continuation are OFF by default; configure /clean-encrypted. No task is automatically replayed by the manual button.",
		LangChinese:            "后端拒绝了加密历史。点击“清理加密字段”将先备份，再删除全部历史推理密文，保留线程 %s 和可读上下文；也可保留原文件并恢复到新会话。自动清理并继续默认关闭，可用 /clean-encrypted 设置。手动按钮不会自动重跑任务。",
		LangTraditionalChinese: "後端拒絕了加密歷史。清理按鈕會先備份，再刪除全部歷史推理密文，保留執行緒 %s 與可讀上下文；也可保留原檔並恢復到新會話。自動清理並繼續預設關閉，使用 /clean-encrypted 設定。手動清理不會重跑任務。",
		LangJapanese:           "暗号化履歴が拒否されました。除去ボタンはバックアップ後に過去の推論暗号文をすべて削除し、スレッド %s と可読履歴を保持します。新規セッションへの復旧も選べます。自動除去と続行は初期状態で無効です。/clean-encrypted で設定できます。手動操作ではタスクを再実行しません。",
		LangSpanish:            "El servidor rechazó el historial cifrado. Limpiar crea una copia y elimina todo el texto cifrado de razonamiento, conservando el hilo %s y el historial legible. Recuperar crea una sesión nueva sin modificar el original. La limpieza y continuación automáticas están desactivadas por defecto; configure /clean-encrypted. El botón manual no repite tareas.",
	},
	MsgEncryptedCleanupUsage: {
		LangEnglish:            "Usage: /clean-encrypted opens the menu; /clean-encrypted now [current-thread-id] cleans immediately; on/off controls automatic cleanup and continuation (default OFF).",
		LangChinese:            "用法：/clean-encrypted 打开菜单；/clean-encrypted now [当前线程ID] 立即清理；on/off 设置自动清理并继续（默认关闭）。",
		LangTraditionalChinese: "用法：/clean-encrypted 開啟選單；now [目前執行緒ID] 立即清理；on/off 設定自動清理並繼續（預設關閉）。",
		LangJapanese:           "/clean-encrypted でメニュー、now [現在のID] で除去、on/off で自動除去と続行を設定します（初期状態は無効）。",
		LangSpanish:            "/clean-encrypted abre el menú; now [id-actual] limpia; on/off controla la limpieza y continuación automáticas (desactivadas por defecto).",
	},
	MsgEncryptedCleanupUnsupported: {
		LangEnglish:            "This agent does not support in-place encrypted-history cleanup. Use /recover if available.",
		LangChinese:            "当前 Agent 不支持原地清理加密历史，可使用 /recover 恢复到新会话。",
		LangTraditionalChinese: "目前 Agent 不支援原地清理加密歷史，可使用 /recover。",
		LangJapanese:           "このエージェントは暗号化履歴の直接修復に対応していません。/recover を使用してください。",
		LangSpanish:            "Este agente no admite limpieza cifrada en el mismo hilo. Use /recover si está disponible.",
	},
	MsgEncryptedCleanupNoSession: {
		LangEnglish:            "There is no native thread to clean. Automatic mode may be enabled for future conversations.",
		LangChinese:            "当前没有可清理的原生线程。可先设置自动开关，用于后续正常对话。",
		LangTraditionalChinese: "目前沒有可清理的原生執行緒，可設定後續對話的自動開關。",
		LangJapanese:           "除去対象のネイティブスレッドがありません。今後の会話用に自動設定は変更できます。",
		LangSpanish:            "No hay hilo nativo que limpiar. Puede configurar el modo automático para conversaciones futuras.",
	},
	MsgEncryptedCleanupStale: {
		LangEnglish:            "The active conversation or thread changed. No encrypted history was modified; reopen /clean-encrypted.",
		LangChinese:            "当前会话或线程已经改变，未修改历史。请重新打开 /clean-encrypted。",
		LangTraditionalChinese: "目前會話或執行緒已變更，未修改歷史。請重新開啟 /clean-encrypted。",
		LangJapanese:           "現在の会話が変わったため履歴を変更しませんでした。/clean-encrypted を開き直してください。",
		LangSpanish:            "La conversación cambió. No se modificó el historial; vuelva a abrir /clean-encrypted.",
	},
	MsgEncryptedCleanupSuccess: {
		LangEnglish:            "Removed %d encrypted reasoning fields. Original thread: %s. Readable history and record offsets are unchanged. Backup: %s. Continue in this chat; no task was replayed.",
		LangChinese:            "已清理 %d 个加密推理字段。原线程：%s。可读上下文和记录偏移未变。备份：%s。请在本窗口继续；未自动重跑任务。",
		LangTraditionalChinese: "已清理 %d 個加密推理欄位。原執行緒：%s。可讀上下文與偏移未變。備份：%s。請在本視窗繼續，未重跑任務。",
		LangJapanese:           "暗号化推論フィールド %d 件を除去しました。元のスレッド: %s。可読履歴とオフセットは保持されています。バックアップ: %s。このチャットで続けてください。タスクは再実行していません。",
		LangSpanish:            "Se eliminaron %d campos cifrados. Hilo original: %s. Historial legible y posiciones conservados. Copia: %s. Continúe en este chat; no se repitió la tarea.",
	},
	MsgEncryptedCleanupUnchanged: {
		LangEnglish:            "No encrypted reasoning fields remain. Thread %s is preserved and its runtime was refreshed. Continue in this chat.",
		LangChinese:            "未发现剩余加密推理字段。保留线程 %s，已刷新对应运行会话，请在本窗口继续。",
		LangTraditionalChinese: "沒有剩餘加密推理欄位。保留執行緒 %s 並刷新執行會話，請在本視窗繼續。",
		LangJapanese:           "暗号化推論フィールドは残っていません。スレッド %s を保持して実行状態を更新しました。このチャットで続けてください。",
		LangSpanish:            "No quedan campos cifrados. Se conservó el hilo %s y se renovó su proceso. Continúe en este chat.",
	},
	MsgEncryptedCleanupFailed: {
		LangEnglish:            "Encrypted-history cleanup failed: %s. The thread binding was not changed; do not automatically replay the task.",
		LangChinese:            "加密历史清理失败：%s。未更改线程绑定，不自动重跑任务。",
		LangTraditionalChinese: "加密歷史清理失敗：%s。未變更執行緒綁定，不重跑任務。",
		LangJapanese:           "暗号化履歴の修復に失敗しました: %s。スレッドの紐付けは変更していません。タスクを自動再実行しないでください。",
		LangSpanish:            "Falló la limpieza: %s. No se cambió el hilo; no repita la tarea automáticamente.",
	},
	MsgEncryptedCleanupTitle: {
		LangEnglish:            "Encrypted History Cleanup",
		LangChinese:            "加密字段清理",
		LangTraditionalChinese: "加密欄位清理",
		LangJapanese:           "暗号化履歴の除去",
		LangSpanish:            "Limpieza de historial cifrado",
	},
	MsgEncryptedCleanupBackup: {
		LangEnglish:            "Backup: %s",
		LangChinese:            "备份：%s",
		LangTraditionalChinese: "備份：%s",
		LangJapanese:           "バックアップ: %s",
		LangSpanish:            "Copia de seguridad: %s",
	},
	MsgEncryptedQueuePaused: {
		LangEnglish:            "Encrypted history blocked this conversation. Pending messages are retained in order and paused until cleanup succeeds; tasks you paused yourself stay paused.",
		LangChinese:            "加密历史错误已阻塞当前会话。待处理消息已按原顺序保留并暂停，清理成功后恢复；原本手动暂停的任务仍保持暂停。",
		LangTraditionalChinese: "加密歷史錯誤已阻塞目前會話。待處理訊息按原順序保留並暫停，清理成功後恢復；手動暫停的任務不受影響。",
		LangJapanese:           "暗号化履歴エラーで会話が停止しました。待機メッセージは順番を保持し、修復成功まで保留します。手動停止したタスクは再開しません。",
		LangSpanish:            "El historial cifrado bloqueó la conversación. Los mensajes pendientes conservan su orden hasta limpiar; las pausas manuales se mantienen.",
	},
	MsgEncryptedQueueHeld: {
		LangEnglish:            "Paused: encrypted history",
		LangChinese:            "已暂停：加密历史错误",
		LangTraditionalChinese: "已暫停：加密歷史錯誤",
		LangJapanese:           "暗号化履歴エラーで保留",
		LangSpanish:            "En pausa: historial cifrado",
	},
	MsgEncryptedQueueResumeFailed: {
		LangEnglish:            "The pending queue remains paused: %s. The original thread is preserved; reopen /clean-encrypted to finish recovery.",
		LangChinese:            "待处理队列仍保持暂停：%s。保留原线程，请重新打开 /clean-encrypted 完成修复。",
		LangTraditionalChinese: "待處理佇列仍暫停：%s。保留原執行緒，請重新開啟 /clean-encrypted 完成修復。",
		LangJapanese:           "待機キューは保留中です: %s。元のスレッドは保持されています。/clean-encrypted で修復を完了してください。",
		LangSpanish:            "La cola sigue en pausa: %s. Se conserva el hilo original; vuelva a abrir /clean-encrypted para completar la reparación.",
	},
	MsgEncryptedCleanupMenu: {
		LangEnglish:            "Immediate cleanup removes ALL reasoning ciphertext after a complete backup, preserving the current thread and readable history. Automatic cleanup and continuation: %s. When enabled, a matching error is repaired once and the original Codex receives a continuation request in this same chat.",
		LangChinese:            "立即清理会先完整备份，再删除全部推理密文，保留原线程和可读历史。自动清理并继续：%s。开启后遇到对应错误，每轮最多修复一次，并在原聊天窗口向原 Codex 发送“请继续之前的工作”。",
		LangTraditionalChinese: "立即清理會先完整備份，再刪除全部推理密文，保留原執行緒與可讀歷史。自動清理並繼續：%s。開啟後每輪最多修復一次，並在原視窗請原 Codex 繼續工作。",
		LangJapanese:           "完全バックアップ後に推論暗号文をすべて除去し、元のスレッドと履歴を保持します。自動除去と続行: %s。有効時は各ターンで一度だけ修復し、このチャットの元の Codex に続行を依頼します。",
		LangSpanish:            "La limpieza copia el historial y elimina todo el razonamiento cifrado, conservando el hilo. Limpieza y continuación automáticas: %s. Repara una vez por turno y pide continuar al Codex original en este mismo chat.",
	},
	MsgEncryptedCleanupEnable: {
		LangEnglish:            "Enable Auto Cleanup + Continue",
		LangChinese:            "开启自动清理并继续",
		LangTraditionalChinese: "開啟自動清理並繼續",
		LangJapanese:           "自動除去と続行を有効化",
		LangSpanish:            "Activar limpieza y continuación",
	},
	MsgEncryptedCleanupDisable: {
		LangEnglish:            "Disable Auto Cleanup + Continue",
		LangChinese:            "关闭自动清理并继续",
		LangTraditionalChinese: "關閉自動清理並繼續",
		LangJapanese:           "自動除去と続行を無効化",
		LangSpanish:            "Desactivar limpieza y continuación",
	},
	MsgEncryptedCleanupEnabled: {
		LangEnglish:            "ON",
		LangChinese:            "开启",
		LangTraditionalChinese: "開啟",
		LangJapanese:           "有効",
		LangSpanish:            "Activadas",
	},
	MsgEncryptedCleanupDisabled: {
		LangEnglish:            "OFF (default)",
		LangChinese:            "关闭（默认）",
		LangTraditionalChinese: "關閉（預設）",
		LangJapanese:           "無効（初期状態）",
		LangSpanish:            "Desactivadas (por defecto)",
	},
	MsgEncryptedCleanupAutoStart: {
		LangEnglish:            "Automatically backing up and cleaning the original thread. This chat and thread ID will not change.",
		LangChinese:            "正在自动备份并清理原线程，不改变当前聊天窗口和会话 ID。",
		LangTraditionalChinese: "正在自動備份並清理原執行緒，不變更聊天視窗或會話 ID。",
		LangJapanese:           "元のスレッドを自動バックアップ・修復中です。チャットとスレッド ID は変わりません。",
		LangSpanish:            "Copiando y limpiando automáticamente el hilo original. No cambiarán el chat ni su ID.",
	},
	MsgEncryptedCleanupAutoDone: {
		LangEnglish:            "Automatically removed %d encrypted fields from original thread %s. Continuing the previous work in this same chat.",
		LangChinese:            "已自动清理 %d 个加密字段，保留原线程 %s。将在原聊天窗口继续之前的工作。",
		LangTraditionalChinese: "已自動清理 %d 個加密欄位，保留原執行緒 %s，將在原視窗繼續工作。",
		LangJapanese:           "暗号化フィールド %d 件を自動除去しました。元のスレッド %s をこのチャットで続行します。",
		LangSpanish:            "Se limpiaron automáticamente %d campos del hilo original %s. Se continuará el trabajo en este mismo chat.",
	},
	MsgEncryptedCleanupAutoExhausted: {
		LangEnglish:            "The error persisted after one automatic cleanup and continuation. Automatic repair stopped for this turn; use the manual button or /recover.",
		LangChinese:            "自动清理并继续一次后仍然报错，本轮已停止自动修复。可使用手动清理按钮或 /recover。",
		LangTraditionalChinese: "自動清理並繼續一次後仍報錯，本輪已停止自動修復。可手動清理或 /recover。",
		LangJapanese:           "一度の自動修復と続行後もエラーが残りました。このターンの自動修復は停止しました。手動ボタンまたは /recover を使用してください。",
		LangSpanish:            "El error persiste tras una limpieza y continuación. Se detuvo la reparación de este turno; use el botón manual o /recover.",
	},
	MsgRecoveryTitle: {
		LangEnglish:            "Session Recovery",
		LangChinese:            "会话恢复",
		LangTraditionalChinese: "會話恢復",
		LangJapanese:           "セッションの復旧",
		LangSpanish:            "Recuperación de sesión",
	},
	MsgRecoveryDescription: {
		LangEnglish:            "Start fresh with readable context and preserve original records",
		LangChinese:            "保留原始记录，将可读上下文迁入新会话",
		LangTraditionalChinese: "保留原始記錄，將可讀上下文遷入新會話",
		LangJapanese:           "元の記録を保ち、読み取り可能な文脈で新規開始",
		LangSpanish:            "Iniciar con contexto legible y conservar los registros originales",
	},
	MsgRecoveryOffer: {
		LangEnglish:            "The backend rejected encrypted history. Retrying or forking may repeat this error. Use `/recover %s` or the button below to prepare a fresh session with readable context. Original records and encrypted content remain unchanged; old encrypted state is not replayed. No task is retried automatically.",
		LangChinese:            "后端拒绝了历史加密内容，重试或 fork 可能继续报错。发送 `/recover %s` 或点击按钮，保留可读上下文并切到全新会话。原始记录和密文不作修改，新请求不回传旧加密状态；不会自动重跑任务。",
		LangTraditionalChinese: "後端拒絕了歷史加密內容，重試或 fork 可能繼續報錯。傳送 `/recover %s` 或點擊按鈕，保留可讀上下文並切到全新會話。原始記錄和密文不作修改，新請求不回傳舊加密狀態；不會自動重跑任務。",
		LangJapanese:           "バックエンドが暗号化された履歴を拒否しました。再試行や fork でも同じエラーになる可能性があります。`/recover %s` または下のボタンで、読み取り可能な文脈を新しいセッションへ移します。元の記録と暗号文は変更せず、古い暗号化状態は再送しません。タスクは自動再実行しません。",
		LangSpanish:            "El servidor rechazó el historial cifrado. Reintentar o bifurcar puede repetir el error. Usa `/recover %s` o el botón para preparar una sesión nueva con contexto legible. Los registros y el contenido cifrado originales no se modifican ni se reenvía el estado cifrado anterior. No se repite ninguna tarea automáticamente.",
	},
	MsgRecoveryButton: {
		LangEnglish:            "Keep History and Start Fresh",
		LangChinese:            "保留历史并切新会话",
		LangTraditionalChinese: "保留歷史並切新會話",
		LangJapanese:           "履歴を保って新規開始",
		LangSpanish:            "Conservar historial e iniciar nueva",
	},
	MsgRecoveryUnsupported: {
		LangEnglish:            "This agent does not support readable-context recovery.",
		LangChinese:            "当前 Agent 不支持可读上下文恢复。",
		LangTraditionalChinese: "目前 Agent 不支援可讀上下文恢復。",
		LangJapanese:           "このエージェントは読み取り可能な文脈の復旧に対応していません。",
		LangSpanish:            "Este agente no admite recuperar el contexto legible.",
	},
	MsgRecoveryStale: {
		LangEnglish:            "The active session has changed. This recovery action was ignored. Use /recover for the current session.",
		LangChinese:            "当前会话已改变，本次恢复操作未执行。可发送 /recover 恢复当前会话。",
		LangTraditionalChinese: "目前會話已改變，本次恢復操作未執行。可傳送 /recover 恢復目前會話。",
		LangJapanese:           "現在のセッションが変わったため、この復旧操作は実行しませんでした。現在のセッションには /recover を使用してください。",
		LangSpanish:            "La sesión activa cambió; se ignoró esta recuperación. Usa /recover para la sesión actual.",
	},
	MsgRecoveryNoSession: {
		LangEnglish:            "There is no backend session to recover. Send your next message to start a fresh conversation.",
		LangChinese:            "当前没有可恢复的后端会话，直接发送下一条消息即可开启新对话。",
		LangTraditionalChinese: "目前沒有可恢復的後端會話，直接傳送下一則訊息即可開啟新對話。",
		LangJapanese:           "復旧するバックエンドセッションがありません。次のメッセージで新しい会話を開始できます。",
		LangSpanish:            "No hay sesión del servidor que recuperar. Envía el siguiente mensaje para iniciar una conversación nueva.",
	},
	MsgRecoveryFailed: {
		LangEnglish:            "Could not prepare recovery: %s. The current session and original records were not changed.",
		LangChinese:            "恢复准备失败：%s。当前会话及原始记录未作修改。",
		LangTraditionalChinese: "恢復準備失敗：%s。目前會話及原始記錄未作修改。",
		LangJapanese:           "復旧の準備に失敗しました: %s。現在のセッションと元の記録は変更していません。",
		LangSpanish:            "No se pudo preparar la recuperación: %s. La sesión actual y los registros originales no cambiaron.",
	},
	MsgRecoveryEmpty: {
		LangEnglish:            "No readable context was found. The current session was not changed; use /new if you want an empty conversation.",
		LangChinese:            "未找到可读上下文，当前会话未改变。如需空白对话，请使用 /new。",
		LangTraditionalChinese: "未找到可讀上下文，目前會話未改變。如需空白對話，請使用 /new。",
		LangJapanese:           "読み取り可能な文脈がないため、セッションは変更していません。空の会話には /new を使用してください。",
		LangSpanish:            "No se encontró contexto legible. La sesión no cambió; usa /new si quieres una conversación vacía.",
	},
	MsgRecoveryReady: {
		LangEnglish:            "A fresh session is prepared with readable context from %s. Original history and encrypted content are unchanged. Your next message will include the recovered context. No model request has been made yet; connectivity is not verified and later provider errors remain possible.",
		LangChinese:            "已准备全新会话，并保留来自 %s 的可读上下文。原始历史和密文未修改。下一条消息将携带恢复上下文；尚未发起模型请求或验证连通性，也不能保证中转以后不再报错。",
		LangTraditionalChinese: "已準備全新會話，並保留來自 %s 的可讀上下文。原始歷史和密文未修改。下一則訊息將攜帶恢復上下文；尚未發起模型請求或驗證連通性，也不能保證中轉以後不再報錯。",
		LangJapanese:           "%s の読み取り可能な文脈を含む新しいセッションを準備しました。元の履歴と暗号文は変更していません。次のメッセージに復旧した文脈を添付します。モデルへの要求と接続確認はまだ行っておらず、その後のプロバイダーエラーは起こり得ます。",
		LangSpanish:            "Se preparó una sesión nueva con contexto legible de %s. El historial y el contenido cifrado originales no cambiaron. El próximo mensaje incluirá el contexto recuperado. Aún no se hizo ninguna solicitud al modelo ni se verificó la conexión; pueden ocurrir errores posteriores del proveedor.",
	},
	MsgRecoveryChatOnly: {
		LangEnglish:            "Recovered readable chat only. Tool details, attachments, raw thinking, encrypted content and backend state may be missing; messages outside the available history cannot be restored.",
		LangChinese:            "本次恢复的是能读取到的聊天记录，可能不含工具执行详情、附件、原始思考、加密内容和 Agent 内部状态；没有保存下来的内容无法补回。",
		LangTraditionalChinese: "本次恢復的是能讀取到的聊天記錄，可能不含工具執行詳情、附件、原始思考、加密內容和 Agent 內部狀態；沒有儲存下來的內容無法補回。",
		LangJapanese:           "読み取れるチャットを復旧しました。ツールの詳細、添付ファイル、生の思考、暗号化された内容、内部状態は含まれない場合があります。記録のない内容は復旧できません。",
		LangSpanish:            "Se recuperó el chat legible. Pueden faltar detalles de herramientas, adjuntos, pensamiento sin procesar, contenido cifrado y estado interno; no se puede recuperar contenido sin registros.",
	},
	MsgRecoveryTruncated: {
		LangEnglish:            "The source history was compacted or exceeded the recovery limit. The initial request and recent readable context are prioritized; this is not a lossless copy. Existing source records are preserved; content absent from those records cannot be restored.",
		LangChinese:            "源历史曾被压缩或超过恢复大小限制，优先保留初始需求和近期可读上下文，并非无损复制；现有源记录保持不变，记录中已缺失的内容无法补回。",
		LangTraditionalChinese: "來源歷史曾被壓縮或超過恢復大小限制，優先保留初始需求和近期可讀上下文，並非無損複製；現有來源記錄保持不變，記錄中已缺失的內容無法補回。",
		LangJapanese:           "元の履歴は圧縮済み、または復旧サイズ上限を超えています。最初の依頼と最近の読み取り可能な文脈を優先しており、完全な複製ではありません。既存の元記録は変更しません。記録にない内容は復旧できません。",
		LangSpanish:            "El historial original fue compactado o superó el límite. Se priorizan la solicitud inicial y el contexto legible reciente; no es una copia sin pérdidas. Los registros existentes se conservan; el contenido ausente no se puede restaurar.",
	},
	MsgRecoveryTargetNotFound: {
		LangEnglish:            "No session matched `%s` in the current list. Send /list first, then use the row number or an ID prefix.",
		LangChinese:            "当前会话列表中没有匹配 `%s` 的会话。请先发送 /list，再用行号或 ID 前缀指定。",
		LangTraditionalChinese: "目前會話列表中沒有符合 `%s` 的會話。請先傳送 /list，再用列號或 ID 前綴指定。",
		LangJapanese:           "現在のセッション一覧に `%s` に一致するセッションがありません。先に /list を送信し、行番号または ID の先頭で指定してください。",
		LangSpanish:            "Ninguna sesión coincide con `%s` en la lista actual. Envía /list primero y usa el número de fila o un prefijo de ID.",
	},
	MsgRecoveryModeTitle: {
		LangEnglish:            "Recover Session — %s (%d)",
		LangChinese:            "恢复会话 — %s (%d)",
		LangTraditionalChinese: "恢復會話 — %s (%d)",
		LangJapanese:           "セッション復旧 — %s (%d)",
		LangSpanish:            "Recuperar sesión — %s (%d)",
	},
	MsgRecoveryModeTitlePaged: {
		LangEnglish:            "Recover Session — %s (%d) · %d/%d",
		LangChinese:            "恢复会话 — %s (%d) · 第 %d/%d 页",
		LangTraditionalChinese: "恢復會話 — %s (%d) · 第 %d/%d 頁",
		LangJapanese:           "セッション復旧 — %s (%d) · %d/%d ページ",
		LangSpanish:            "Recuperar sesión — %s (%d) · Página %d/%d",
	},
	MsgRecoveryModeDesc: {
		LangEnglish:            "Recovery mode",
		LangChinese:            "恢复模式",
		LangTraditionalChinese: "恢復模式",
		LangJapanese:           "復旧モード",
		LangSpanish:            "Modo de recuperación",
	},
	MsgRecoveryModeEnter: {
		LangEnglish:            "Recovery mode: pick the session whose readable context should move into a fresh session",
		LangChinese:            "恢复模式：选择要把可读上下文迁入全新会话的源会话",
		LangTraditionalChinese: "恢復模式：選擇要把可讀上下文遷入全新會話的來源會話",
		LangJapanese:           "復旧モード: 読み取り可能な文脈を新しいセッションへ移す元セッションを選択",
		LangSpanish:            "Modo de recuperación: elige la sesión cuyo contexto legible se moverá a una sesión nueva",
	},
	MsgRecoveryModeExit: {
		LangEnglish:            "Back to session list",
		LangChinese:            "返回会话列表",
		LangTraditionalChinese: "返回會話列表",
		LangJapanese:           "セッション一覧に戻る",
		LangSpanish:            "Volver a la lista de sesiones",
	},
	MsgRecoveryModeButton: {
		LangEnglish:            "Recover",
		LangChinese:            "恢复",
		LangTraditionalChinese: "恢復",
		LangJapanese:           "復旧",
		LangSpanish:            "Recuperar",
	},
	MsgRecoveryModeHint: {
		LangEnglish:            "Original records and encrypted content stay untouched; a brand-new session is created and no task is retried.",
		LangChinese:            "原始记录与密文保持不变；会创建全新会话，且不会自动重跑任务。",
		LangTraditionalChinese: "原始記錄與密文保持不變；會建立全新會話，且不會自動重跑任務。",
		LangJapanese:           "元の記録と暗号文は変更せず、新しいセッションを作成します。タスクは自動再実行しません。",
		LangSpanish:            "Los registros y el contenido cifrado no se modifican; se crea una sesión nueva y no se repite ninguna tarea.",
	},
	MsgErrorResumeNext: {
		LangEnglish:            "🔁 Your next message will continue this same session; if it cannot be resumed, a new session will start automatically.",
		LangChinese:            "🔁 下一条消息会接着本会话继续；若续接不上，会自动开启新会话。",
		LangTraditionalChinese: "🔁 下一則訊息會接著本會話繼續；若續接不上，會自動開啟新會話。",
		LangJapanese:           "🔁 次のメッセージはこのセッションを継続します。再開できない場合は自動的に新しいセッションを開始します。",
		LangSpanish:            "🔁 Tu próximo mensaje continuará en esta misma sesión; si no se puede reanudar, se iniciará una nueva automáticamente.",
	},
	MsgErrorFreshNext: {
		LangEnglish:            "🆕 This session is no longer resumable, so your next message will start a new session automatically.",
		LangChinese:            "🆕 该会话已无法续接，下一条消息会自动开启新会话。",
		LangTraditionalChinese: "🆕 該會話已無法續接，下一則訊息會自動開啟新會話。",
		LangJapanese:           "🆕 このセッションは再開できないため、次のメッセージで自動的に新しいセッションを開始します。",
		LangSpanish:            "🆕 Esta sesión ya no se puede reanudar, así que tu próximo mensaje iniciará una nueva sesión automáticamente.",
	},
	MsgBackgroundAutoDenied: {
		LangEnglish:            "⚠️ Background task requested permission for `%s` but was auto-denied (no active user turn). Send a message or use `/yolo` to approve future requests.",
		LangChinese:            "⚠️ 后台任务请求使用工具 `%s` 的权限，但已自动拒绝（当前无活跃会话）。请发送消息或使用 `/yolo` 授权后续请求。",
		LangTraditionalChinese: "⚠️ 後台任務請求使用工具 `%s` 的權限，但已自動拒絕（目前無活躍會話）。請發送訊息或使用 `/yolo` 授權後續請求。",
		LangJapanese:           "⚠️ バックグラウンドタスクがツール `%s` の権限を要求しましたが、自動的に拒否されました（アクティブなユーザーターンなし）。メッセージを送信するか `/yolo` を使用して今後のリクエストを承認してください。",
		LangSpanish:            "⚠️ Una tarea en segundo plano solicitó permiso para `%s` pero se denegó automáticamente (sin turno de usuario activo). Envía un mensaje o usa `/yolo` para aprobar solicitudes futuras.",
	},
	MsgNotifyTitle: {
		LangEnglish:            "Attention Alerts",
		LangChinese:            "主动提醒",
		LangTraditionalChinese: "主動提醒",
		LangJapanese:           "通知設定",
		LangSpanish:            "Avisos de atención",
	},
	MsgBuiltinCmdRelay: {
		LangEnglish:            "Instance-wide live delegation (/relay [on|off])",
		LangChinese:            "整个实例的实时协作开关（/relay [on|off]）",
		LangTraditionalChinese: "整個實例的即時協作開關（/relay [on|off]）",
		LangJapanese:           "インスタンス全体のリアルタイム委任（/relay [on|off]）",
		LangSpanish:            "Delegación en vivo de toda la instancia (/relay [on|off])",
	},
	MsgRelayLiveTitle: {
		LangEnglish:            "Live Agent Delegation",
		LangChinese:            "Agent 实时协作",
		LangTraditionalChinese: "Agent 即時協作",
		LangJapanese:           "エージェントのリアルタイム委任",
		LangSpanish:            "Delegación de agentes en vivo",
	},
	MsgRelayLiveOn: {
		LangEnglish: "On", LangChinese: "开启", LangTraditionalChinese: "開啟", LangJapanese: "オン", LangSpanish: "Activada",
	},
	MsgRelayLiveOff: {
		LangEnglish: "Off", LangChinese: "关闭", LangTraditionalChinese: "關閉", LangJapanese: "オフ", LangSpanish: "Desactivada",
	},
	MsgRelayLiveStatus: {
		LangEnglish:            "Live delegation: **%s**\n\nApplies to every bot in this cc-connect instance. On: private-chat binding, idle targets only, normal live output in the target's own chat. Off: legacy Relay. Existing tasks keep their accepted mode.",
		LangChinese:            "实时协作：**%s**\n\n作用于当前 cc-connect 实例的全部机器人。开启：私聊绑定，仅空闲目标接单，在目标自己的窗口正常输出进度。关闭：原有 Relay。已接下的任务按原模式完成。",
		LangTraditionalChinese: "即時協作：**%s**\n\n作用於目前 cc-connect 實例的全部機器人。開啟：私聊綁定，僅空閒目標接單，在目標自己的視窗正常輸出進度。關閉：原有 Relay。已接下的任務按原模式完成。",
		LangJapanese:           "リアルタイム委任: **%s**\n\nこの cc-connect インスタンスの全ボットが対象です。オン: 個別チャットを関連付け、待機中の相手だけが受信し、自分のチャットに進捗を表示します。オフ: 従来の Relay。実行中のタスクのモードは変わりません。",
		LangSpanish:            "Delegación en vivo: **%s**\n\nAfecta a todos los bots de esta instancia. Activada: vinculación privada, solo destinos inactivos y progreso en su propio chat. Desactivada: Relay anterior. Las tareas aceptadas conservan su modo.",
	},
	MsgRelayLiveUsage: {
		LangEnglish:            "/relay [on|off]. Admin only for changes; saved across restarts. In B: /bind here. In A: /bind <B-project>.",
		LangChinese:            "/relay [on|off]。修改需管理员，重启后保留。在 B 私聊：/bind here；在 A 私聊：/bind <B项目名>。",
		LangTraditionalChinese: "/relay [on|off]。修改需管理員，重新啟動後保留。在 B 私聊：/bind here；在 A 私聊：/bind <B專案名>。",
		LangJapanese:           "/relay [on|off]。変更は管理者のみ。再起動後も保持。B の個別チャット: /bind here。A: /bind <B-project>。",
		LangSpanish:            "/relay [on|off]. Los cambios requieren administrador y persisten. En B: /bind here. En A: /bind <B-project>.",
	},
	MsgRelayLiveSaved: {
		LangEnglish:            "Saved for all bots in this instance. Only future dispatches use the new mode.",
		LangChinese:            "已对本实例全部机器人生效，仅影响之后的派发。",
		LangTraditionalChinese: "已對本實例全部機器人生效，僅影響之後的派發。",
		LangJapanese:           "このインスタンスの全ボットに保存しました。次の委任から適用されます。",
		LangSpanish:            "Guardado para todos los bots de esta instancia. Solo afecta a las próximas delegaciones.",
	},
	MsgRelayLiveBusy: {
		LangEnglish:            "Target is busy or still stopping. Task rejected; nothing was interrupted or queued. Retry only after it is idle.",
		LangChinese:            "目标正在执行任务或尚未停止完成。本次派发已拒绝，未打断、未排队；请等目标空闲后重试。",
		LangTraditionalChinese: "目標正在執行任務或尚未停止完成。本次派發已拒絕，未打斷、未排隊；請等目標空閒後重試。",
		LangJapanese:           "相手は実行中または停止処理中です。委任は拒否され、中断もキュー登録もされていません。待機状態になってから再試行してください。",
		LangSpanish:            "El destino está ocupado o deteniéndose. Tarea rechazada, sin interrupción ni cola. Reintenta cuando esté inactivo.",
	},
	MsgRelayLiveInterrupted: {
		LangEnglish:            "Delegated turn stopped or failed before a final reply. Check the target chat before retrying.",
		LangChinese:            "派发任务在最终回复前停止或失败，请先检查目标窗口再决定是否重试。",
		LangTraditionalChinese: "派發任務在最終回覆前停止或失敗，請先檢查目標視窗再決定是否重試。",
		LangJapanese:           "最終応答の前に委任タスクが停止または失敗しました。再試行前に相手のチャットを確認してください。",
		LangSpanish:            "La tarea se detuvo o falló antes de la respuesta final. Revisa el chat de destino antes de reintentar.",
	},
	MsgRelayLiveWaiting: {
		LangEnglish:            "Task accepted by %s. Waiting timed out; execution and live output continue in its own chat. Do not dispatch the same task again.",
		LangChinese:            "%s 已接单。等待回复已超时，任务仍在其自己的窗口执行并持续输出；请勿重复派发。",
		LangTraditionalChinese: "%s 已接單。等待回覆已逾時，任務仍在其自己的視窗執行並持續輸出；請勿重複派發。",
		LangJapanese:           "%s が受信済みです。応答待ちはタイムアウトしましたが、相手のチャットで実行と進捗表示は続きます。重複して委任しないでください。",
		LangSpanish:            "%s aceptó la tarea. La espera agotó el plazo; la ejecución y el progreso continúan en su chat. No dupliques la delegación.",
	},
	MsgRelayLiveReceived: {
		LangEnglish:            "Task from %s:\n%s",
		LangChinese:            "收到 %s 派发的任务：\n%s",
		LangTraditionalChinese: "收到 %s 派發的任務：\n%s",
		LangJapanese:           "%s からのタスク:\n%s",
		LangSpanish:            "Tarea de %s:\n%s",
	},
	MsgRelayLivePrivateOnly: {
		LangEnglish:            "Live delegation bindings require a supported private chat. Open the bot's private chat and use /bind there.",
		LangChinese:            "实时协作绑定需要在支持的机器人私聊中操作，请打开机器人私聊再使用 /bind。",
		LangTraditionalChinese: "即時協作綁定需要在支援的機器人私聊中操作，請開啟機器人私聊再使用 /bind。",
		LangJapanese:           "リアルタイム委任の関連付けは対応する個別チャットで行ってください。ボットの個別チャットで /bind を使用します。",
		LangSpanish:            "Los vínculos en vivo requieren un chat privado compatible. Abre el chat privado del bot y usa /bind allí.",
	},
	MsgRelayLiveBindUsage: {
		LangEnglish:            "B: /bind here registers its inbox. A: /bind <project> binds B, /bind lists targets, /bind -<project> removes one, /bind remove clears this chat's live bindings.",
		LangChinese:            "B：/bind here 登记收件窗口。A：/bind <项目名> 绑定 B，/bind 查看目标，/bind -<项目名> 解绑一个，/bind remove 清除本窗口的实时协作绑定。",
		LangTraditionalChinese: "B：/bind here 登記收件視窗。A：/bind <專案名> 綁定 B，/bind 查看目標，/bind -<專案名> 解綁一個，/bind remove 清除本視窗的即時協作綁定。",
		LangJapanese:           "B: /bind here で受信先登録。A: /bind <project> で関連付け、/bind で一覧、/bind -<project> で解除、/bind remove でこのチャットの関連付けを全解除。",
		LangSpanish:            "B: /bind here registra el destino. A: /bind <project> vincula B, /bind lista destinos, /bind -<project> elimina uno, /bind remove elimina los vínculos de este chat.",
	},
	MsgRelayLiveBindings: {
		LangEnglish:            "Live delegation targets: %s\nUse /bind help for setup.",
		LangChinese:            "实时协作目标：%s\n使用 /bind help 查看设置方法。",
		LangTraditionalChinese: "即時協作目標：%s\n使用 /bind help 查看設定方法。",
		LangJapanese:           "リアルタイム委任先: %s\n設定方法: /bind help。",
		LangSpanish:            "Destinos en vivo: %s\nConsulta /bind help para configurarlos.",
	},
	MsgRelayLiveBound: {
		LangEnglish:            "Private delegation binding saved. The target accepts tasks only when idle and replies in its registered chat.",
		LangChinese:            "私聊协作绑定已保存。目标仅在空闲时接单，并在登记的窗口输出。",
		LangTraditionalChinese: "私聊協作綁定已儲存。目標僅在空閒時接單，並在登記的視窗輸出。",
		LangJapanese:           "個別チャットの関連付けを保存しました。相手は待機中のみ受信し、登録したチャットに応答します。",
		LangSpanish:            "Vínculo privado guardado. El destino solo acepta tareas estando inactivo y responde en su chat registrado.",
	},
	MsgRelayLiveUnbound: {
		LangEnglish:            "Live binding removed. Accepted tasks continue.",
		LangChinese:            "实时协作绑定已移除，已接下的任务继续执行。",
		LangTraditionalChinese: "即時協作綁定已移除，已接下的任務繼續執行。",
		LangJapanese:           "関連付けを解除しました。受信済みのタスクは続行します。",
		LangSpanish:            "Vínculo eliminado. Las tareas aceptadas continúan.",
	},
	MsgRelayLiveInboxSaved: {
		LangEnglish:            "This private chat is registered as this bot's delegation inbox. If the inbox moved, bind again from A. The global switch is unchanged.",
		LangChinese:            "已将此私聊登记为本机器人的任务收件窗口。如果更换了窗口，请在 A 重新绑定。全局开关未改变。",
		LangTraditionalChinese: "已將此私聊登記為本機器人的任務收件視窗。如果更換了視窗，請在 A 重新綁定。全域開關未改變。",
		LangJapanese:           "この個別チャットを受信先として登録しました。受信先を変更した場合は A で再登録してください。全体設定は変わりません。",
		LangSpanish:            "Este chat privado es el destino registrado del bot. Si cambió, vuelve a vincular desde A. El interruptor global no cambia.",
	},
	MsgRelayLiveNeedInbox: {
		LangEnglish:            "Project %s is unavailable or has no inbox. In that bot's private chat, an admin must first send /bind here.",
		LangChinese:            "项目 %s 未运行或尚未登记收件窗口。请先由管理员在该机器人的私聊发送 /bind here。",
		LangTraditionalChinese: "專案 %s 未執行或尚未登記收件視窗。請先由管理員在該機器人的私聊發送 /bind here。",
		LangJapanese:           "プロジェクト %s は利用不可または受信先未登録です。管理者が相手の個別チャットで /bind here を送信してください。",
		LangSpanish:            "El proyecto %s no está disponible o no tiene destino. Un administrador debe enviar /bind here en su chat privado.",
	},
	MsgRelayLiveNotBound: {
		LangEnglish:            "No valid private binding to this target. Use /bind <project> in the source chat. Available targets: %s",
		LangChinese:            "此目标没有有效的私聊绑定，请在来源窗口使用 /bind <项目名>。可用目标：%s",
		LangTraditionalChinese: "此目標沒有有效的私聊綁定，請在來源視窗使用 /bind <專案名>。可用目標：%s",
		LangJapanese:           "相手への有効な個別チャット関連付けがありません。送信元で /bind <project> を使用してください。利用可能: %s",
		LangSpanish:            "No hay vínculo privado válido al destino. Usa /bind <project> en el chat de origen. Destinos disponibles: %s",
	},
	MsgNotifyStatus: {
		LangEnglish:            "Bot/project: **%s**\nAttention alerts: **%s**\n\nApplies to all conversations of this bot only. Controls the extra completion, question, permission, error and timeout/interruption notices; normal replies, permission buttons and questions are unchanged.",
		LangChinese:            "机器人/项目：**%s**\n主动提醒：**%s**\n\n仅影响该机器人的所有会话，其他机器人不受影响。控制完成、提问、权限请求、报错、超时或中断时的额外提醒；普通回复、权限按钮和提问不变。",
		LangTraditionalChinese: "機器人/專案：**%s**\n主動提醒：**%s**\n\n僅影響此機器人的所有對話，其他機器人不受影響。控制完成、提問、權限請求、錯誤、逾時或中斷時的額外提醒；一般回覆、權限按鈕和提問不變。",
		LangJapanese:           "ボット/プロジェクト: **%s**\n通知: **%s**\n\nこのボットの全会話にのみ適用。他のボットには影響しません。完了・質問・権限リクエスト・エラー・タイムアウト/中断の追加通知を制御し、通常の応答・承認ボタン・質問は変更しません。",
		LangSpanish:            "Bot/proyecto: **%s**\nAvisos: **%s**\n\nSolo afecta a todas las conversaciones de este bot. Controla los avisos adicionales de finalización, pregunta, permiso, error y tiempo agotado/interrupción; no cambia las respuestas, los permisos ni las preguntas.",
	},
	MsgNotifyOn: {
		LangEnglish:            "On",
		LangChinese:            "开启提醒",
		LangTraditionalChinese: "開啟提醒",
		LangJapanese:           "通知オン",
		LangSpanish:            "Activados",
	},
	MsgNotifyOff: {
		LangEnglish:            "Off",
		LangChinese:            "关闭提醒",
		LangTraditionalChinese: "關閉提醒",
		LangJapanese:           "通知オフ",
		LangSpanish:            "Desactivados",
	},
	MsgNotifyUsage: {
		LangEnglish:            "Usage: /notify or /notify on|off. Pick categories in the form and save; changes require an admin, apply immediately, and survive restarts.",
		LangChinese:            "用法：/notify 或 /notify on|off。在卡片中勾选需要的通知类别后保存；修改需管理员操作，即时生效，重启后保留。",
		LangTraditionalChinese: "用法：/notify 或 /notify on|off。在卡片中勾選需要的通知類別後儲存；修改需管理員操作，即時生效，重新啟動後保留。",
		LangJapanese:           "使い方: /notify または /notify on|off。フォームでカテゴリを選択して保存します。変更は管理者のみ。即時反映され、再起動後も保持します。",
		LangSpanish:            "Uso: /notify o /notify on|off. Elige las categorías en el formulario y guarda; solo un administrador puede cambiarlo, se aplica al instante y persiste tras reinicios.",
	},
	MsgNotifyTriggerTurnComplete: {
		LangEnglish:            "Completion notices",
		LangChinese:            "完成通知",
		LangTraditionalChinese: "完成通知",
		LangJapanese:           "完了通知",
		LangSpanish:            "Avisos de finalización",
	},
	MsgNotifyTriggerQuestion: {
		LangEnglish:            "Question notices",
		LangChinese:            "提问通知",
		LangTraditionalChinese: "提問通知",
		LangJapanese:           "質問通知",
		LangSpanish:            "Avisos de pregunta",
	},
	MsgNotifyTriggerPermission: {
		LangEnglish:            "Permission request notices",
		LangChinese:            "权限请求通知",
		LangTraditionalChinese: "權限請求通知",
		LangJapanese:           "権限リクエスト通知",
		LangSpanish:            "Avisos de solicitud de permiso",
	},
	MsgNotifyTriggerError: {
		LangEnglish:            "Error notices",
		LangChinese:            "报错通知",
		LangTraditionalChinese: "錯誤通知",
		LangJapanese:           "エラー通知",
		LangSpanish:            "Avisos de error",
	},
	MsgNotifyTriggerInterrupted: {
		LangEnglish:            "Timeout or interruption notices",
		LangChinese:            "超时或中断通知",
		LangTraditionalChinese: "逾時或中斷通知",
		LangJapanese:           "タイムアウト/中断通知",
		LangSpanish:            "Avisos de tiempo agotado o interrupción",
	},
	MsgNotifyStateLine: {
		LangEnglish:            "- %s: **%s**",
		LangChinese:            "- %s：**%s**",
		LangTraditionalChinese: "- %s：**%s**",
		LangJapanese:           "- %s: **%s**",
		LangSpanish:            "- %s: **%s**",
	},
	MsgNotifyStateOn: {
		LangEnglish: "On", LangChinese: "开启", LangTraditionalChinese: "開啟", LangJapanese: "オン", LangSpanish: "Activado",
	},
	MsgNotifyStateOff: {
		LangEnglish: "Off", LangChinese: "关闭", LangTraditionalChinese: "關閉", LangJapanese: "オフ", LangSpanish: "Desactivado",
	},
	MsgNotifyTriggersLabel: {
		LangEnglish:            "Notification categories (checked = on)",
		LangChinese:            "通知类别（勾选 = 开启）",
		LangTraditionalChinese: "通知類別（勾選 = 開啟）",
		LangJapanese:           "通知カテゴリ（チェック = オン）",
		LangSpanish:            "Categorías de aviso (marcar = activar)",
	},
	MsgNotifyTriggersPlaceholder: {
		LangEnglish:            "Select the categories to notify",
		LangChinese:            "选择需要提醒的通知类别",
		LangTraditionalChinese: "選擇需要提醒的通知類別",
		LangJapanese:           "通知するカテゴリを選択",
		LangSpanish:            "Selecciona las categorías a avisar",
	},
	MsgNotifySave: {
		LangEnglish: "Save", LangChinese: "保存", LangTraditionalChinese: "儲存", LangJapanese: "保存", LangSpanish: "Guardar",
	},
	MsgNotifyAllOn: {
		LangEnglish: "All on", LangChinese: "全部开启", LangTraditionalChinese: "全部開啟", LangJapanese: "すべてオン", LangSpanish: "Todo activado",
	},
	MsgNotifyAllOff: {
		LangEnglish: "All off", LangChinese: "全部关闭", LangTraditionalChinese: "全部關閉", LangJapanese: "すべてオフ", LangSpanish: "Todo desactivado",
	},
	MsgNotifyClose: {
		LangEnglish: "Close", LangChinese: "关闭", LangTraditionalChinese: "關閉", LangJapanese: "閉じる", LangSpanish: "Cerrar",
	},
	MsgNotifyMentionHint: {
		LangEnglish:            "Enabled notices @-mention you by default; setting mention_user = false sends them without a mention.",
		LangChinese:            "开启的提醒默认 @ 提及你；将 mention_user 设为 false 时改为普通消息，不带 @。",
		LangTraditionalChinese: "開啟的提醒預設 @ 提及你；將 mention_user 設為 false 時改為一般訊息，不帶 @。",
		LangJapanese:           "有効な通知は既定で @ メンションされます。mention_user = false にするとメンションなしの通常メッセージになります。",
		LangSpanish:            "Los avisos activados te @-mencionan por defecto; con mention_user = false se envían sin mención.",
	},
	MsgNotifySaved: {
		LangEnglish:            "Saved and applied to this bot only.",
		LangChinese:            "已保存并生效，仅影响当前机器人。",
		LangTraditionalChinese: "已儲存並生效，僅影響目前機器人。",
		LangJapanese:           "保存して適用しました。このボットのみが対象です。",
		LangSpanish:            "Guardado y aplicado solo a este bot.",
	},
	MsgNotifySaveFailed: {
		LangEnglish:            "Could not save the setting. The previous state is unchanged; check the service logs.",
		LangChinese:            "设置保存失败，原状态未改变，请检查服务日志。",
		LangTraditionalChinese: "設定儲存失敗，原狀態未改變，請檢查服務日誌。",
		LangJapanese:           "保存に失敗しました。元の設定は変更されていません。サービスログを確認してください。",
		LangSpanish:            "No se pudo guardar. El estado anterior no ha cambiado; consulta los registros del servicio.",
	},
	MsgBuiltinCmdNotify: {
		LangEnglish:            "Manage this bot's attention alerts (/notify [on|off])",
		LangChinese:            "当前机器人主动提醒设置（/notify [on|off]）",
		LangTraditionalChinese: "目前機器人主動提醒設定（/notify [on|off]）",
		LangJapanese:           "このボットの通知設定（/notify [on|off]）",
		LangSpanish:            "Gestionar avisos de este bot (/notify [on|off])",
	},
	MsgAttentionTurnComplete: {
		LangEnglish:            "🔔 Done — the agent finished this round of work.",
		LangChinese:            "🔔 完成 —— Agent 已结束本轮工作。",
		LangTraditionalChinese: "🔔 完成 —— Agent 已結束本輪工作。",
		LangJapanese:           "🔔 完了 —— エージェントが今回の作業を終了しました。",
		LangSpanish:            "🔔 Listo — el agente terminó esta ronda de trabajo.",
	},
	MsgAttentionWorkCard: {
		LangEnglish: "View this work card", LangChinese: "查看本次工作卡片",
		LangTraditionalChinese: "檢視本次工作卡片", LangJapanese: "今回の作業カードを見る",
		LangSpanish: "Ver la tarjeta de este trabajo",
	},
	MsgAttentionTurnFailed: {
		LangEnglish:            "Stopped: the agent encountered an error. Check the conversation for details.",
		LangChinese:            "异常停止：Agent 本轮执行失败，请查看会话中的错误信息。",
		LangTraditionalChinese: "異常停止：Agent 本輪執行失敗，請查看對話中的錯誤訊息。",
		LangJapanese:           "停止: エージェントでエラーが発生しました。会話のエラー内容を確認してください。",
		LangSpanish:            "Detenido: el agente encontró un error. Revisa los detalles en la conversación.",
	},
	MsgAttentionStartFailed: {
		LangEnglish:            "Stopped: the agent session could not be started.",
		LangChinese:            "启动失败：未能启动 Agent 会话，需要你检查。",
		LangTraditionalChinese: "啟動失敗：未能啟動 Agent 工作階段，需要你檢查。",
		LangJapanese:           "起動失敗: エージェントのセッションを開始できませんでした。",
		LangSpanish:            "Fallo de inicio: no se pudo iniciar la sesión del agente.",
	},
	MsgAttentionSendFailed: {
		LangEnglish:            "Stopped: the request could not be sent to the agent. Check the conversation for details.",
		LangChinese:            "异常停止：请求未能发送给 Agent，请查看会话中的错误信息。",
		LangTraditionalChinese: "異常停止：請求未能傳送給 Agent，請查看對話中的錯誤訊息。",
		LangJapanese:           "停止: リクエストをエージェントに送信できませんでした。会話を確認してください。",
		LangSpanish:            "Detenido: no se pudo enviar la solicitud al agente. Revisa la conversación.",
	},
	MsgAttentionIdleTimeout: {
		LangEnglish:            "Timed out: the agent stopped responding and the session was terminated.",
		LangChinese:            "超时停止：Agent 长时间没有响应，会话已终止。",
		LangTraditionalChinese: "逾時停止：Agent 長時間沒有回應，工作階段已終止。",
		LangJapanese:           "タイムアウト: エージェントの応答がなく、セッションを終了しました。",
		LangSpanish:            "Tiempo de espera agotado: el agente dejó de responder y la sesión terminó.",
	},
	MsgAttentionTurnTimeout: {
		LangEnglish:            "Stopping: this turn reached its maximum allowed duration.",
		LangChinese:            "超时停止：本轮执行已达到最长运行时间，正在终止。",
		LangTraditionalChinese: "逾時停止：本輪執行已達到最長執行時間，正在終止。",
		LangJapanese:           "停止中: 今回の実行が最大許容時間に達しました。",
		LangSpanish:            "Deteniendo: este turno alcanzó la duración máxima permitida.",
	},
	MsgAttentionProcessExited: {
		LangEnglish:            "Stopped unexpectedly: the agent process exited before returning a final result.",
		LangChinese:            "意外停止：Agent 进程在返回最终结果前退出了。",
		LangTraditionalChinese: "意外停止：Agent 程序在回傳最終結果前結束了。",
		LangJapanese:           "予期しない停止: 最終結果を返す前にエージェントのプロセスが終了しました。",
		LangSpanish:            "Detención inesperada: el proceso del agente terminó sin devolver un resultado final.",
	},
	MsgAttentionStopped: {
		LangEnglish:            "Stopped: the current agent turn was interrupted.",
		LangChinese:            "已停止：Agent 本轮工作被中断。",
		LangTraditionalChinese: "已停止：Agent 本輪工作被中斷。",
		LangJapanese:           "停止: エージェントの今回の実行は中断されました。",
		LangSpanish:            "Detenido: el turno actual del agente fue interrumpido.",
	},
	MsgAttentionDeliveryFailed: {
		LangEnglish:            "The agent finished, but its final reply could not be delivered. Check the conversation or service logs.",
		LangChinese:            "Agent 已结束本轮工作，但最终回复发送失败，请检查会话或服务日志。",
		LangTraditionalChinese: "Agent 已結束本輪工作，但最終回覆傳送失敗，請檢查對話或服務日誌。",
		LangJapanese:           "エージェントの実行は終了しましたが、最終回答を送信できませんでした。会話やログを確認してください。",
		LangSpanish:            "El agente terminó, pero no se pudo entregar la respuesta final. Revisa la conversación o los registros.",
	},
	MsgAttentionBlockedPermission: {
		LangEnglish:            "🔔 Waiting for you — the agent needs permission to use `%s`.",
		LangChinese:            "🔔 等待你处理 —— Agent 请求使用工具 `%s` 的权限。",
		LangTraditionalChinese: "🔔 等待你處理 —— Agent 請求使用工具 `%s` 的權限。",
		LangJapanese:           "🔔 対応待ち —— エージェントがツール `%s` の権限を要求しています。",
		LangSpanish:            "🔔 Te espera — el agente necesita permiso para usar `%s`.",
	},
	MsgAttentionBlockedQuestion: {
		LangEnglish:            "🔔 Waiting for you — the agent asked a question.",
		LangChinese:            "🔔 等待你处理 —— Agent 向你提问了。",
		LangTraditionalChinese: "🔔 等待你處理 —— Agent 向你提問了。",
		LangJapanese:           "🔔 対応待ち —— エージェントから質問があります。",
		LangSpanish:            "🔔 Te espera — el agente te hizo una pregunta.",
	},
	MsgSessionNotFound: {
		LangEnglish:            "⚠️ Session expired. Use /new to start a fresh conversation.",
		LangChinese:            "⚠️ 会话已过期，请发送 /new 开始新会话",
		LangTraditionalChinese: "⚠️ 會話已過期，請發送 /new 開始新會話",
		LangJapanese:           "⚠️ セッションが期限切れです。/new で新しい会話を開始してください。",
		LangSpanish:            "⚠️ Sesión expirada. Usa /new para iniciar una nueva conversación.",
	},
	MsgFailedToStartAgentSession: {
		LangEnglish:            "❌ Error: failed to start agent session",
		LangChinese:            "❌ 错误: 启动 Agent 会话失败",
		LangTraditionalChinese: "❌ 錯誤: 啟動 Agent 會話失敗",
		LangJapanese:           "❌ エラー: Agentセッションの起動に失敗しました",
		LangSpanish:            "❌ Error: error al iniciar la sesión del agente",
	},
	MsgFailedToDeleteSession: {
		LangEnglish:            "❌ %s: %v",
		LangChinese:            "❌ %s: %v",
		LangTraditionalChinese: "❌ %s: %v",
		LangJapanese:           "❌ %s: %v",
		LangSpanish:            "❌ %s: %v",
	},
	MsgEmptyResponse: {
		LangEnglish:            "(empty response)",
		LangChinese:            "(空响应)",
		LangTraditionalChinese: "(空回應)",
		LangJapanese:           "（空のレスポンス）",
		LangSpanish:            "(respuesta vacía)",
	},
	MsgPermissionPrompt: {
		LangEnglish:            "⚠️ **Permission Request**\n\nAgent wants to use **%s**:\n\n```\n%s\n```\n\nReply **allow** / **deny** / **allow all** (skip all future prompts this session).",
		LangChinese:            "⚠️ **权限请求**\n\nAgent 想要使用 **%s**:\n\n```\n%s\n```\n\n回复 **允许** / **拒绝** / **允许所有**（本次会话不再提醒）。",
		LangTraditionalChinese: "⚠️ **權限請求**\n\nAgent 想要使用 **%s**:\n\n```\n%s\n```\n\n回覆 **允許** / **拒絕** / **允許所有**（本次會話不再提醒）。",
		LangJapanese:           "⚠️ **権限リクエスト**\n\nエージェントが **%s** を使用しようとしています:\n\n```\n%s\n```\n\n**allow** / **deny** / **allow all**（このセッション中は全て自動許可）で返信してください。",
		LangSpanish:            "⚠️ **Solicitud de permiso**\n\nEl agente quiere usar **%s**:\n\n```\n%s\n```\n\nResponda **allow** / **deny** / **allow all** (omitir futuras solicitudes en esta sesión).",
	},
	MsgPermissionAllowed: {
		LangEnglish:            "✅ Allowed, continuing...",
		LangChinese:            "✅ 已允许，继续执行...",
		LangTraditionalChinese: "✅ 已允許，繼續執行...",
		LangJapanese:           "✅ 許可しました。続行中...",
		LangSpanish:            "✅ Permitido, continuando...",
	},
	MsgPermissionApproveAll: {
		LangEnglish:            "✅ All permissions auto-approved for this session.",
		LangChinese:            "✅ 本次会话已开启自动批准，后续权限请求将自动允许。",
		LangTraditionalChinese: "✅ 本次會話已開啟自動批准，後續權限請求將自動允許。",
		LangJapanese:           "✅ このセッションの全ての権限を自動承認に設定しました。",
		LangSpanish:            "✅ Todos los permisos se aprobarán automáticamente en esta sesión.",
	},
	MsgPermissionDenied: {
		LangEnglish:            "❌ Denied. Agent will stop this tool use.",
		LangChinese:            "❌ 已拒绝。Agent 将停止此工具使用。",
		LangTraditionalChinese: "❌ 已拒絕。Agent 將停止此工具使用。",
		LangJapanese:           "❌ 拒否しました。エージェントはこのツールの使用を中止します。",
		LangSpanish:            "❌ Denegado. El agente detendrá el uso de esta herramienta.",
	},
	MsgPermissionHint: {
		LangEnglish:            "⚠️ Waiting for permission response. Reply **allow** / **deny** / **allow all**.",
		LangChinese:            "⚠️ 等待权限响应。请回复 **允许** / **拒绝** / **允许所有**。",
		LangTraditionalChinese: "⚠️ 等待權限回應。請回覆 **允許** / **拒絕** / **允許所有**。",
		LangJapanese:           "⚠️ 権限の応答を待っています。**allow** / **deny** / **allow all** で返信してください。",
		LangSpanish:            "⚠️ Esperando respuesta de permiso. Responda **allow** / **deny** / **allow all**.",
	},
	MsgQuietOn: {
		LangEnglish:            "🔇 Quiet mode ON — thinking and tool progress messages will be hidden.",
		LangChinese:            "🔇 安静模式已开启 — 将不再推送思考和工具调用进度消息。",
		LangTraditionalChinese: "🔇 安靜模式已開啟 — 將不再推送思考和工具調用進度訊息。",
		LangJapanese:           "🔇 静音モード ON — 思考とツール実行の進捗メッセージを非表示にします。",
		LangSpanish:            "🔇 Modo silencioso activado — los mensajes de progreso se ocultarán.",
	},
	MsgQuietOff: {
		LangEnglish:            "🔔 Quiet mode OFF — thinking and tool progress messages will be shown.",
		LangChinese:            "🔔 安静模式已关闭 — 将恢复推送思考和工具调用进度消息。",
		LangTraditionalChinese: "🔔 安靜模式已關閉 — 將恢復推送思考和工具調用進度訊息。",
		LangJapanese:           "🔔 静音モード OFF — 思考とツール実行の進捗メッセージを表示します。",
		LangSpanish:            "🔔 Modo silencioso desactivado — los mensajes de progreso se mostrarán.",
	},
	MsgDisplayModeCompact: {
		LangEnglish:            "📋 Compact mode — thinking/tool hidden, each text segment sent separately.",
		LangChinese:            "📋 紧凑模式 — 隐藏思考和工具消息，每段文本独立发送。",
		LangTraditionalChinese: "📋 緊湊模式 — 隱藏思考和工具訊息，每段文字獨立發送。",
		LangJapanese:           "📋 コンパクトモード — 思考・ツール非表示、テキストは個別に送信。",
		LangSpanish:            "📋 Modo compacto — pensamiento/herramientas ocultos, cada segmento de texto enviado por separado.",
	},
	MsgQuietGlobalOn: {
		LangEnglish:            "🔇 Global quiet mode ON — all sessions will hide thinking and tool progress.",
		LangChinese:            "🔇 全局安静模式已开启 — 所有会话将不再推送思考和工具调用进度消息。",
		LangTraditionalChinese: "🔇 全域安靜模式已開啟 — 所有會話將不再推送思考和工具調用進度訊息。",
		LangJapanese:           "🔇 グローバル静音モード ON — 全セッションで思考とツール進捗を非表示にします。",
		LangSpanish:            "🔇 Modo silencioso global activado — todas las sesiones ocultarán los mensajes de progreso.",
	},
	MsgQuietGlobalOff: {
		LangEnglish:            "🔔 Global quiet mode OFF — all sessions will show thinking and tool progress.",
		LangChinese:            "🔔 全局安静模式已关闭 — 所有会话将恢复推送思考和工具调用进度消息。",
		LangTraditionalChinese: "🔔 全域安靜模式已關閉 — 所有會話將恢復推送思考和工具調用進度訊息。",
		LangJapanese:           "🔔 グローバル静音モード OFF — 全セッションで思考とツール進捗を表示します。",
		LangSpanish:            "🔔 Modo silencioso global desactivado — todas las sesiones mostrarán los mensajes de progreso.",
	},
	MsgModeChanged: {
		LangEnglish:            "Permission mode switched to **%s**. The conversation is preserved. The mode takes effect after pending work finishes.",
		LangChinese:            "权限模式已切换为 **%s**，保留原会话。当前任务和排队消息处理完后生效。",
		LangTraditionalChinese: "權限模式已切換為 **%s**，保留原會話。目前任務和排隊訊息處理完後生效。",
		LangJapanese:           "権限モードを **%s** に切り替えました。会話は保持され、処理中と待機中のタスクが完了した後に有効になります。",
		LangSpanish:            "Modo de permisos cambiado a **%s**. La conversación se conserva. El cambio se aplicará al terminar las tareas pendientes.",
	},
	MsgModeChangedLive: {
		LangEnglish:            "Permission mode switched to **%s**. Current session updated immediately.",
		LangChinese:            "权限模式已切换为 **%s**，已在当前会话中立即生效。",
		LangTraditionalChinese: "權限模式已切換為 **%s**，已在目前會話中立即生效。",
		LangJapanese:           "権限モードを **%s** に切り替え、現在の会話にすぐに適用しました。",
		LangSpanish:            "Modo de permisos cambiado a **%s**. El cambio se aplicó de inmediato a la conversación actual.",
	},
	MsgModeNotSupported: {
		LangEnglish:            "This agent does not support permission mode switching.",
		LangChinese:            "当前 Agent 不支持权限模式切换。",
		LangTraditionalChinese: "當前 Agent 不支援權限模式切換。",
		LangJapanese:           "このエージェントは権限モードの切り替えをサポートしていません。",
		LangSpanish:            "Este agente no soporta el cambio de modo de permisos.",
	},
	MsgSessionRestarting: {
		LangEnglish:            "🔄 Session process exited, restarting...",
		LangChinese:            "🔄 会话进程已退出，正在重启...",
		LangTraditionalChinese: "🔄 會話進程已退出，正在重啟...",
		LangJapanese:           "🔄 セッションプロセスが終了しました。再起動中...",
		LangSpanish:            "🔄 El proceso de sesión finalizó, reiniciando...",
	},
	MsgSessionNotStarted: {
		LangEnglish:            "(new — not yet started)",
		LangChinese:            "(新会话 — 尚未开始)",
		LangTraditionalChinese: "(新會話 — 尚未開始)",
		LangJapanese:           "(新規 — まだ開始されていません)",
		LangSpanish:            "(nuevo — aún no iniciado)",
	},
	MsgUntitled: {
		LangEnglish:            "(untitled)",
		LangChinese:            "(未命名)",
		LangTraditionalChinese: "(未命名)",
		LangJapanese:           "(無題)",
		LangSpanish:            "(sin título)",
	},
	MsgLangChanged: {
		LangEnglish:            "🌐 Language switched to **%s**.",
		LangChinese:            "🌐 语言已切换为 **%s**。",
		LangTraditionalChinese: "🌐 語言已切換為 **%s**。",
		LangJapanese:           "🌐 言語を **%s** に切り替えました。",
		LangSpanish:            "🌐 Idioma cambiado a **%s**.",
	},
	MsgLangInvalid: {
		LangEnglish:            "Unknown language. Supported: `en`, `zh`, `zh-TW`, `ja`, `es`, `auto`.",
		LangChinese:            "未知语言。支持: `en`, `zh`, `zh-TW`, `ja`, `es`, `auto`。",
		LangTraditionalChinese: "未知語言。支援: `en`, `zh`, `zh-TW`, `ja`, `es`, `auto`。",
		LangJapanese:           "不明な言語です。対応: `en`, `zh`, `zh-TW`, `ja`, `es`, `auto`。",
		LangSpanish:            "Idioma desconocido. Soportados: `en`, `zh`, `zh-TW`, `ja`, `es`, `auto`.",
	},
	MsgLangCurrent: {
		LangEnglish:            "🌐 Current language: **%s**\n\nUsage: /lang <en|zh|zh-TW|ja|es|auto>",
		LangChinese:            "🌐 当前语言: **%s**\n\n用法: /lang <en|zh|zh-TW|ja|es|auto>",
		LangTraditionalChinese: "🌐 當前語言: **%s**\n\n用法: /lang <en|zh|zh-TW|ja|es|auto>",
		LangJapanese:           "🌐 現在の言語: **%s**\n\n使い方: /lang <en|zh|zh-TW|ja|es|auto>",
		LangSpanish:            "🌐 Idioma actual: **%s**\n\nUso: /lang <en|zh|zh-TW|ja|es|auto>",
	},
	MsgUnknownCommand: {
		LangEnglish:            "`%s` is not a cc-connect command, forwarding to agent...",
		LangChinese:            "`%s` 不是 cc-connect 命令，已转发给 Agent 处理...",
		LangTraditionalChinese: "`%s` 不是 cc-connect 命令，已轉發給 Agent 處理...",
		LangJapanese:           "`%s` は cc-connect のコマンドではありません。エージェントに転送します...",
		LangSpanish:            "`%s` no es un comando de cc-connect, reenviando al agente...",
	},
	MsgWelcome: {
		LangEnglish:            "👋 Hi! I'm cc-connect, bridging you to **%s**.\n\nJust send a message to chat with the agent. Type /help to see built-in commands.",
		LangChinese:            "👋 你好！我是 cc-connect，已为你连接到 **%s**。\n\n直接发送消息即可与 Agent 对话。输入 /help 查看内置命令。",
		LangTraditionalChinese: "👋 你好！我是 cc-connect，已為你連接到 **%s**。\n\n直接發送訊息即可與 Agent 對話。輸入 /help 查看內建命令。",
		LangJapanese:           "👋 こんにちは！cc-connect が **%s** に接続しました。\n\nメッセージを送信すればエージェントと会話できます。/help で組み込みコマンド一覧を確認できます。",
		LangSpanish:            "👋 ¡Hola! Soy cc-connect, conectándote con **%s**.\n\nEnvía un mensaje para chatear con el agente. Usa /help para ver los comandos integrados.",
	},
	MsgHelp: {
		LangEnglish: "📖 Available Commands\n\n" +
			"/new [name]\n  Start a new session\n\n" +
			"/recover [number|id-prefix|current-session-id]\n  Start fresh with readable context from that session; preserve original records\n\n" +
			"/clean-encrypted [now|on|off]\n  Clean all reasoning ciphertext in the same Codex thread; optional auto cleanup + continue (default OFF, admin only)\n\n" +
			"/clean-context\n  Preview and confirm safe history cleanup in the original thread (admin only); exhausted context pauses queues until explicit resume\n\n" +
			"/handoff <project[@instance]> [#]\n  Offer a recorded conversation to a bound local or remote project\n\n" +
			"/list\n  List agent sessions\n\n" +
			"/search <keyword>\n  Search sessions by name or ID\n\n" +
			"/switch <number>\n  Resume a session by its list number\n\n" +
			"/delete <number>|1,2,3|3-7|1,3-5,8\n  Delete sessions by list number(s)\n\n" +
			"/name [number] <text>\n  Name a session for easy identification\n\n" +
			"/current\n  Show current active session\n\n" +
			"/history [n]\n  Show last n messages (default 10)\n\n" +
			"/provider [list|add|remove|switch|clear|export|import]\n  Manage API providers\n\n" +
			"/memory [add|global|global add]\n  View/edit agent memory files\n\n" +
			"/allow <tool>\n  Pre-allow a tool (next session)\n\n" +
			"/model [switch <name>]\n  View/switch model\n\n" +
			"/reasoning [level]\n  View/switch reasoning effort\n\n" +
			"/mode [name]\n  View/switch permission mode\n\n" +
			"/lang [en|zh|zh-TW|ja|es|auto]\n  View/switch language\n\n" +
			"/compress\n  Compress conversation context\n\n" +
			"/tts [always|voice_only]\n  View/switch text-to-speech mode\n\n" +
			"/shell [--timeout <sec>] <command>\n  Run a shell command and return the output (! prefix shortcut: !cmd)\n\n" +
			"/show <ref>\n  View a file, directory, or code snippet by reference\n\n" +
			"/dir [ls [page]|path|reset]\n  Browse folders, show, switch, or reset agent working directory\n\n" +
			"/stop\n  Stop current execution\n\n" +
			"/cron [add|list|exec|del|enable|disable]\n  Manage scheduled tasks\n\n" +
			"/timer [add|list|del|mute|unmute]\n  Manage one-shot timers\n\n" +
			"/heartbeat [status|pause|resume|run|interval]\n  Manage heartbeat\n\n" +
			"/notify [on|off]\n  Manage the five attention alert categories for this bot (form on card platforms)\n\n" +
			"/autoretry [on|off]\n  Automatic rate-limit continuation for this bot\n\n" +
			"/commands [add|del]\n  Manage custom slash commands\n\n" +
			"/alias [add|del]\n  Manage command aliases (e.g. 帮助 → /help)\n\n" +
			"/skills\n  List agent skills (from SKILL.md)\n\n" +
			"/config [get|set|reload] [key] [value]\n  View/update runtime configuration\n\n" +
			"/bind [project|remove]\n  Manage relay binding in group chats\n\n" +
			"/workspace [init]\n  Manage workspace\n\n" +
			"/doctor\n  Run system diagnostics\n\n" +
			"/usage [refresh|quota]\n  Show native usage and provider quota; configure footer refresh\n\n" +
			"/queue settings\n  Configure default-OFF retry cleanup after success (Claude Code/Codex)\n\n" +
			"/sum\n  View recorded token usage and turns\n\n" +
			"/upgrade [confirm|URL]\n  Check for updates and self-update\n\n" +
			"/restart\n  Restart cc-connect service\n\n" +
			"/status\n  Show system status\n\n" +
			"/version\n  Show cc-connect version\n\n" +
			"/whoami\n  Show your User ID (for allow_from / admin_from)\n\n" +
			"/help\n  Show this help\n\n" +
			"Tip: Commands support prefix matching, e.g. `/pro l` = `/provider list`, `/sw 2` = `/switch 2`.\n\n" +
			"Custom commands: define via `/commands add` or `[[commands]]` in config.toml.\n\n" +
			"Command aliases: use `/alias add <trigger> <command>` or `[[aliases]]` in config.toml.\n\n" +
			"Agent skills: auto-discovered from .claude/skills/<name>/SKILL.md etc.\n\n" +
			"Permission modes: default / edit / plan / yolo",
		LangChinese: "📖 可用命令\n\n" +
			"/new [名称]\n  创建新会话\n\n" +
			"/recover [序号|ID前缀|当前会话ID]\n  保留原始记录，将该会话的可读上下文迁入新会话\n\n" +
			"/clean-encrypted [now|on|off]\n  清理全部推理密文并保留原 Codex 线程；可设置自动清理并继续（默认关闭，仅管理员）\n\n" +
			"/clean-context\n  原线程上下文清理：先分析、预览确认、备份再修改（仅管理员）；上下文耗尽会暂停队列，修复后手动恢复\n\n" +
			"/handoff <project[@instance]> [#]\n  将已记录的会话转交给本机或跨实例已绑定项目\n\n" +
			"/list\n  列出 Agent 会话列表\n\n" +
			"/search <关键词>\n  搜索会话名称或 ID\n\n" +
			"/switch <序号>\n  按列表序号切换会话\n\n" +
			"/delete <序号>|1,2,3|3-7|1,3-5,8\n  按列表序号批量/单个删除会话\n\n" +
			"/name [序号] <名称>\n  给会话命名，方便识别\n\n" +
			"/current\n  查看当前活跃会话\n\n" +
			"/history [n]\n  查看最近 n 条消息（默认 10）\n\n" +
			"/provider [list|add|remove|switch|clear|export|import]\n  管理 API Provider\n\n" +
			"/memory [add|global|global add]\n  查看/编辑 Agent 记忆文件\n\n" +
			"/allow <工具名>\n  预授权工具（下次会话生效）\n\n" +
			"/model [switch <名称>]\n  查看/切换模型\n\n" +
			"/reasoning [级别]\n  查看/切换推理强度\n\n" +
			"/mode [名称]\n  查看/切换权限模式\n\n" +
			"/lang [en|zh|zh-TW|ja|es|auto]\n  查看/切换语言\n\n" +
			"/compress\n  压缩会话上下文\n\n" +
			"/tts [always|voice_only]\n  查看/切换语音合成模式\n\n" +
			"/shell [--timeout <秒>] <命令>\n  执行 Shell 命令并返回结果（快捷方式：!命令）\n\n" +
			"/show <引用>\n  按引用查看文件、目录或代码片段\n\n" +
			"/dir [ls [页码]|路径|reset]\n  浏览文件夹，查看、切换或重置 Agent 工作目录\n\n" +
			"/stop\n  停止当前执行\n\n" +
			"/cron [add|list|exec|del|enable|disable]\n  管理定时任务\n\n" +
			"/timer [add|list|del|mute|unmute]\n  管理一次性定时器\n\n" +
			"/heartbeat [status|pause|resume|run|interval]\n  管理心跳\n\n" +
			"/notify [on|off]\n  设置当前机器人的五类主动提醒（卡片平台提供勾选表单）\n\n" +
			"/autoretry [on|off]\n  当前机器人限流自动续跑开关\n\n" +
			"/commands [add|del]\n  管理自定义命令\n\n" +
			"/alias [add|del]\n  管理命令别名（如 帮助 → /help）\n\n" +
			"/skills\n  列出 Agent Skills（来自 SKILL.md）\n\n" +
			"/config [get|set|reload] [key] [value]\n  查看/修改运行时配置\n\n" +
			"/bind [项目名|remove]\n  管理群聊中继绑定\n\n" +
			"/workspace [init]\n  管理工作区\n\n" +
			"/doctor\n  运行系统诊断\n\n" +
			"/usage [refresh|quota]\n  查看原生用量和供应商额度，设置富文本刷新\n\n" +
			"/queue settings\n  设置默认关闭的成功后重试清理（Claude Code/Codex）\n\n" +
			"/sum\n  查看 Token 用量和轮次统计\n\n" +
			"/upgrade [confirm|URL]\n  检查更新并自动升级\n\n" +
			"/restart\n  重启 cc-connect 服务\n\n" +
			"/status\n  查看系统状态\n\n" +
			"/version\n  查看 cc-connect 版本\n\n" +
			"/whoami\n  查看你的 User ID（用于 allow_from / admin_from 配置）\n\n" +
			"/help\n  显示此帮助\n\n" +
			"提示：命令支持前缀匹配，如 `/pro l` = `/provider list`，`/sw 2` = `/switch 2`。\n\n" +
			"自定义命令：通过 `/commands add` 添加，或在 config.toml 中配置 `[[commands]]`。\n\n" +
			"命令别名：使用 `/alias add <触发词> <命令>` 或在 config.toml 中配置 `[[aliases]]`。\n\n" +
			"Agent Skills：自动发现自 .claude/skills/<name>/SKILL.md 等目录。\n\n" +
			"权限模式：default / edit / plan / yolo",
		LangTraditionalChinese: "📖 可用命令\n\n" +
			"/new [名稱]\n  建立新會話\n\n" +
			"/recover [序號|ID前綴|目前會話ID]\n  保留原始記錄，將該會話的可讀上下文遷入新會話\n\n" +
			"/clean-encrypted [now|on|off]\n  清理全部推理密文並保留原 Codex 執行緒；可自動清理並繼續（預設關閉，僅管理員）\n\n" +
			"/clean-context\n  原執行緒上下文清理：先分析、預覽確認、備份再修改（僅管理員）；上下文耗盡會暫停佇列，修復後手動恢復\n\n" +
			"/handoff <project[@instance]> [#]\n  將已記錄的會話轉交給本機或跨實例已綁定專案\n\n" +
			"/list\n  列出 Agent 會話列表\n\n" +
			"/search <關鍵詞>\n  搜尋會話名稱或 ID\n\n" +
			"/switch <序號>\n  按列表序號切換會話\n\n" +
			"/delete <序號>|1,2,3|3-7|1,3-5,8\n  按列表序號批量/單筆刪除會話\n\n" +
			"/name [序號] <名稱>\n  為會話命名，方便辨識\n\n" +
			"/current\n  查看當前活躍會話\n\n" +
			"/history [n]\n  查看最近 n 條訊息（預設 10）\n\n" +
			"/provider [list|add|remove|switch|clear|export|import]\n  管理 API Provider\n\n" +
			"/memory [add|global|global add]\n  查看/編輯 Agent 記憶檔案\n\n" +
			"/allow <工具名>\n  預授權工具（下次會話生效）\n\n" +
			"/model [switch <名稱>]\n  查看/切換模型\n\n" +
			"/reasoning [級別]\n  查看/切換推理強度\n\n" +
			"/mode [名稱]\n  查看/切換權限模式\n\n" +
			"/lang [en|zh|zh-TW|ja|es|auto]\n  查看/切換語言\n\n" +
			"/compress\n  壓縮會話上下文\n\n" +
			"/tts [always|voice_only]\n  查看/切換語音合成模式\n\n" +
			"/shell [--timeout <秒>] <命令>\n  執行 Shell 命令並返回結果（快捷方式：!命令）\n\n" +
			"/dir [ls [頁碼]|路徑|reset]\n  瀏覽資料夾，查看、切換或重置 Agent 工作目錄\n\n" +
			"/stop\n  停止當前執行\n\n" +
			"/cron [add|list|exec|del|enable|disable]\n  管理定時任務\n\n" +
			"/timer [add|list|del|mute|unmute]\n  管理一次性定時器\n\n" +
			"/heartbeat [status|pause|resume|run|interval]\n  管理心跳\n\n" +
			"/notify [on|off]\n  設定目前機器人的五類主動提醒（卡片平台提供勾選表單）\n\n" +
			"/autoretry [on|off]\n  目前機器人限流自動續跑開關\n\n" +
			"/commands [add|del]\n  管理自訂命令\n\n" +
			"/alias [add|del]\n  管理命令別名（如 幫助 → /help）\n\n" +
			"/skills\n  列出 Agent Skills（來自 SKILL.md）\n\n" +
			"/config [get|set|reload] [key] [value]\n  查看/修改執行階段配置\n\n" +
			"/bind [項目名|remove]\n  管理群聊中繼綁定\n\n" +
			"/workspace [init]\n  管理工作區\n\n" +
			"/doctor\n  執行系統診斷\n\n" +
			"/usage [refresh|quota]\n  查看原生用量和供應商額度，設定富文字刷新\n\n" +
			"/queue settings\n  設定預設關閉的成功後重試整理（Claude Code/Codex）\n\n" +
			"/sum\n  查看 Token 用量和輪次統計\n\n" +
			"/upgrade [confirm|URL]\n  檢查更新並自動升級\n\n" +
			"/restart\n  重啟 cc-connect 服務\n\n" +
			"/status\n  查看系統狀態\n\n" +
			"/version\n  查看 cc-connect 版本\n\n" +
			"/whoami\n  查看你的 User ID（用於 allow_from / admin_from 設定）\n\n" +
			"/help\n  顯示此說明\n\n" +
			"提示：命令支持前綴匹配，如 `/pro l` = `/provider list`，`/sw 2` = `/switch 2`。\n\n" +
			"自訂命令：透過 `/commands add` 新增，或在 config.toml 中配置 `[[commands]]`。\n\n" +
			"命令別名：使用 `/alias add <觸發詞> <命令>` 或在 config.toml 中配置 `[[aliases]]`。\n\n" +
			"Agent Skills：自動發現自 .claude/skills/<name>/SKILL.md 等目錄。\n\n" +
			"權限模式：default / edit / plan / yolo",
		LangJapanese: "📖 利用可能なコマンド\n\n" +
			"/new [名前]\n  新しいセッションを開始\n\n" +
			"/recover [番号|ID接頭辞|現在のセッションID]\n  そのセッションの読み取り可能な文脈で、元の記録を保って新規開始\n\n" +
			"/clean-encrypted [now|on|off]\n  元の Codex スレッドの推論暗号文をすべて除去。自動除去と続行は初期状態で無効（管理者のみ）\n\n" +
			"/clean-context\n  元のスレッドを分析し、確認とバックアップ後に安全な履歴整理（管理者のみ）。上限到達時はキューを停止し、修復後に手動再開\n\n" +
			"/handoff <project[@instance]> [#]\n  記録した会話を連携済みのローカルまたは別インスタンスのプロジェクトに引き継ぐ\n\n" +
			"/list\n  エージェントセッション一覧\n\n" +
			"/switch <番号>\n  リスト番号でセッションを切り替え\n\n" +
			"/delete <番号>|1,2,3|3-7|1,3-5,8\n  リスト番号でセッションを単体/複数削除\n\n" +
			"/name [番号] <名前>\n  セッションに名前を付ける\n\n" +
			"/current\n  現在のアクティブセッションを表示\n\n" +
			"/history [n]\n  直近 n 件のメッセージを表示（デフォルト 10）\n\n" +
			"/provider [list|add|remove|switch|clear|export|import]\n  API プロバイダ管理\n\n" +
			"/memory [add|global|global add]\n  エージェントメモリの表示/編集\n\n" +
			"/allow <ツール名>\n  ツールを事前許可（次のセッションで有効）\n\n" +
			"/model [switch <名前>]\n  モデルの表示/切り替え\n\n" +
			"/reasoning [レベル]\n  推論レベルの表示/切り替え\n\n" +
			"/mode [名前]\n  権限モードの表示/切り替え\n\n" +
			"/lang [en|zh|zh-TW|ja|es|auto]\n  言語の表示/切り替え\n\n" +
			"/compress\n  会話コンテキストを圧縮\n\n" +
			"/tts [always|voice_only]\n  音声合成モードの表示/切り替え\n\n" +
			"/shell [--timeout <秒>] <コマンド>\n  シェルコマンドを実行して結果を返す（ショートカット：!コマンド）\n\n" +
			"/dir [ls [ページ]|パス|reset]\n  フォルダー一覧、作業ディレクトリの表示/切り替え/リセット\n\n" +
			"/stop\n  現在の実行を停止\n\n" +
			"/cron [add|list|exec|del|enable|disable]\n  スケジュールタスク管理\n\n" +
			"/timer [add|list|del|mute|unmute]\n  ワンショットタイマー管理\n\n" +
			"/heartbeat [status|pause|resume|run|interval]\n  ハートビート管理\n\n" +
			"/notify [on|off]\n  このボットの 5 種類の通知カテゴリを設定（カード対応環境ではフォームで選択）\n\n" +
			"/autoretry [on|off]\n  レート制限の自動再試行\n\n" +
			"/commands [add|del]\n  カスタムコマンド管理\n\n" +
			"/alias [add|del]\n  コマンドエイリアス管理（例: ヘルプ → /help）\n\n" +
			"/skills\n  エージェントスキル一覧（SKILL.md から）\n\n" +
			"/config [get|set|reload] [key] [value]\n  ランタイム設定の表示/変更\n\n" +
			"/bind [プロジェクト|remove]\n  グループチャットのリレー管理\n\n" +
			"/workspace [init]\n  ワークスペース管理\n\n" +
			"/doctor\n  システム診断を実行\n\n" +
			"/usage [refresh|quota]\n  使用量とプロバイダー残高、カード更新を設定\n\n" +
			"/queue settings\n  成功後の再試行履歴整理（初期無効、Claude Code/Codex）\n\n" +
			"/sum\n  トークンとターンの集計\n\n" +
			"/upgrade [confirm|URL]\n  アップデートを確認して自動更新\n\n" +
			"/restart\n  cc-connect サービスを再起動\n\n" +
			"/status\n  システム状態を表示\n\n" +
			"/version\n  cc-connect のバージョンを表示\n\n" +
			"/whoami\n  あなたの User ID を表示（allow_from / admin_from 設定用）\n\n" +
			"/help\n  このヘルプを表示\n\n" +
			"ヒント：コマンドはプレフィックスマッチに対応しています。例: `/pro l` = `/provider list`、`/sw 2` = `/switch 2`。\n\n" +
			"カスタムコマンド: `/commands add` または config.toml の `[[commands]]` で定義。\n\n" +
			"コマンドエイリアス: `/alias add <トリガー> <コマンド>` または config.toml の `[[aliases]]` で定義。\n\n" +
			"エージェントスキル: .claude/skills/<name>/SKILL.md などから自動検出。\n\n" +
			"権限モード: default / edit / plan / yolo",
		LangSpanish: "📖 Comandos disponibles\n\n" +
			"/new [nombre]\n  Iniciar una nueva sesión\n\n" +
			"/recover [número|prefijo-de-id|id-de-sesión-actual]\n  Iniciar con contexto legible de esa sesión y conservar los registros originales\n\n" +
			"/clean-encrypted [now|on|off]\n  Limpiar todo el razonamiento cifrado en el hilo Codex original; modo automático desactivado por defecto (solo administrador)\n\n" +
			"/clean-context\n  Analizar, confirmar y respaldar la limpieza en la sesión original (administrador); el contexto agotado pausa la cola hasta la reanudación explícita\n\n" +
			"/handoff <project[@instance]> [#]\n  Transferir una conversación registrada a un proyecto vinculado local o remoto\n\n" +
			"/list\n  Listar sesiones del agente\n\n" +
			"/switch <número>\n  Reanudar sesión por su número en la lista\n\n" +
			"/delete <número>|1,2,3|3-7|1,3-5,8\n  Eliminar una o varias sesiones por número de lista\n\n" +
			"/name [número] <texto>\n  Nombrar una sesión para fácil identificación\n\n" +
			"/current\n  Mostrar sesión activa actual\n\n" +
			"/history [n]\n  Mostrar últimos n mensajes (por defecto 10)\n\n" +
			"/provider [list|add|remove|switch|clear|export|import]\n  Gestionar proveedores API\n\n" +
			"/memory [add|global|global add]\n  Ver/editar archivos de memoria del agente\n\n" +
			"/allow <herramienta>\n  Pre-autorizar herramienta (próxima sesión)\n\n" +
			"/model [switch <nombre>]\n  Ver/cambiar modelo\n\n" +
			"/reasoning [nivel]\n  Ver/cambiar nivel de razonamiento\n\n" +
			"/mode [nombre]\n  Ver/cambiar modo de permisos\n\n" +
			"/lang [en|zh|zh-TW|ja|es|auto]\n  Ver/cambiar idioma\n\n" +
			"/compress\n  Comprimir contexto de conversación\n\n" +
			"/tts [always|voice_only]\n  Ver/cambiar modo de síntesis de voz\n\n" +
			"/shell [--timeout <seg>] <comando>\n  Ejecutar un comando shell y devolver la salida (atajo: !comando)\n\n" +
			"/dir [ls [página]|ruta|reset]\n  Listar carpetas, ver, cambiar o restablecer el directorio de trabajo\n\n" +
			"/stop\n  Detener ejecución actual\n\n" +
			"/cron [add|list|exec|del|enable|disable]\n  Gestionar tareas programadas\n\n" +
			"/timer [add|list|del|mute|unmute]\n  Gestionar temporizadores de uso único\n\n" +
			"/heartbeat [status|pause|resume|run|interval]\n  Gestionar heartbeat\n\n" +
			"/notify [on|off]\n  Gestionar las cinco categorías de avisos de este bot (formulario en plataformas con tarjetas)\n\n" +
			"/autoretry [on|off]\n  Reintento automático por límite de tasa\n\n" +
			"/commands [add|del]\n  Gestionar comandos personalizados\n\n" +
			"/alias [add|del]\n  Gestionar alias de comandos (ej. ayuda → /help)\n\n" +
			"/skills\n  Listar skills del agente (desde SKILL.md)\n\n" +
			"/config [get|set|reload] [key] [value]\n  Ver/actualizar configuración en tiempo de ejecución\n\n" +
			"/bind [proyecto|remove]\n  Gestionar retransmisión en chats de grupo\n\n" +
			"/workspace [init]\n  Gestionar workspace\n\n" +
			"/doctor\n  Ejecutar diagnósticos del sistema\n\n" +
			"/usage [refresh|quota]\n  Uso nativo y cuota del proveedor; ajustes de tarjeta\n\n" +
			"/queue settings\n  Limpieza tras éxito, desactivada por defecto (Claude Code/Codex)\n\n" +
			"/sum\n  Ver tokens y turnos registrados\n\n" +
			"/upgrade [confirm|URL]\n  Buscar actualizaciones y auto-actualizar\n\n" +
			"/restart\n  Reiniciar el servicio cc-connect\n\n" +
			"/status\n  Mostrar estado del sistema\n\n" +
			"/version\n  Mostrar versión de cc-connect\n\n" +
			"/whoami\n  Mostrar tu User ID (para allow_from / admin_from)\n\n" +
			"/help\n  Mostrar esta ayuda\n\n" +
			"Consejo: Los comandos admiten coincidencia por prefijo, ej. `/pro l` = `/provider list`, `/sw 2` = `/switch 2`.\n\n" +
			"Comandos personalizados: use `/commands add` o defina `[[commands]]` en config.toml.\n\n" +
			"Alias de comandos: use `/alias add <trigger> <comando>` o `[[aliases]]` en config.toml.\n\n" +
			"Skills del agente: descubiertos de .claude/skills/<name>/SKILL.md etc.\n\n" +
			"Modos de permisos: default / edit / plan / yolo",
	},
	MsgHelpTitle: {
		LangEnglish:            "cc-connect Help",
		LangChinese:            "cc-connect 帮助",
		LangTraditionalChinese: "cc-connect 說明",
		LangJapanese:           "cc-connect ヘルプ",
		LangSpanish:            "cc-connect Ayuda",
	},
	MsgHelpSessionSection: {
		LangEnglish: "**Session Management**\n" +
			"/new [name] — Start a new session\n" +
			"/list — List agent sessions\n" +
			"/search <keyword> — Search sessions\n" +
			"/switch <number> — Resume a session\n" +
			"/delete <number>|1,2,3|3-7|1,3-5,8 — Delete session(s)\n" +
			"/name [number] <text> — Name a session\n" +
			"/current — Show active session\n" +
			"/history [n] — Show last n messages",
		LangChinese: "**会话管理**\n" +
			"/new [名称] — 创建新会话\n" +
			"/list — 列出会话列表\n" +
			"/search <关键词> — 搜索会话\n" +
			"/switch <序号> — 切换会话\n" +
			"/delete <序号>|1,2,3|3-7|1,3-5,8 — 删除会话\n" +
			"/name [序号] <名称> — 命名会话\n" +
			"/current — 查看当前会话\n" +
			"/history [n] — 查看最近 n 条消息",
		LangTraditionalChinese: "**會話管理**\n" +
			"/new [名稱] — 建立新會話\n" +
			"/list — 列出會話列表\n" +
			"/search <關鍵詞> — 搜尋會話\n" +
			"/switch <序號> — 切換會話\n" +
			"/delete <序號>|1,2,3|3-7|1,3-5,8 — 刪除會話\n" +
			"/name [序號] <名稱> — 命名會話\n" +
			"/current — 查看當前會話\n" +
			"/history [n] — 查看最近 n 條訊息",
		LangJapanese: "**セッション管理**\n" +
			"/new [名前] — 新しいセッションを開始\n" +
			"/list — セッション一覧\n" +
			"/search <キーワード> — セッション検索\n" +
			"/switch <番号> — セッション切り替え\n" +
			"/delete <番号>|1,2,3|3-7|1,3-5,8 — セッション削除\n" +
			"/name [番号] <名前> — セッションに名前を付ける\n" +
			"/current — 現在のセッションを表示\n" +
			"/history [n] — 直近 n 件のメッセージを表示",
		LangSpanish: "**Gestión de sesiones**\n" +
			"/new [nombre] — Iniciar nueva sesión\n" +
			"/list — Listar sesiones\n" +
			"/search <keyword> — Buscar sesiones\n" +
			"/switch <número> — Reanudar sesión\n" +
			"/delete <número>|1,2,3|3-7|1,3-5,8 — Eliminar sesión(es)\n" +
			"/name [número] <texto> — Nombrar sesión\n" +
			"/current — Mostrar sesión activa\n" +
			"/history [n] — Mostrar últimos n mensajes",
	},
	MsgHelpAgentSection: {
		LangEnglish: "**Agent Configuration**\n" +
			"/model [switch <name>] — View/switch model\n" +
			"/mode [name] — View/switch permission mode\n" +
			"/provider [list|add|...] — Manage API providers\n" +
			"/memory [add|global|...] — View/edit memory files\n" +
			"/allow <tool> — Pre-allow a tool\n" +
			"/lang [en|zh|...] — View/switch language",
		LangChinese: "**Agent 配置**\n" +
			"/model [switch <名称>] — 查看/切换模型\n" +
			"/mode [名称] — 查看/切换权限模式\n" +
			"/provider [list|add|...] — 管理 API Provider\n" +
			"/memory [add|global|...] — 查看/编辑记忆文件\n" +
			"/allow <工具名> — 预授权工具\n" +
			"/lang [en|zh|...] — 查看/切换语言",
		LangTraditionalChinese: "**Agent 配置**\n" +
			"/model [switch <名稱>] — 查看/切換模型\n" +
			"/mode [名稱] — 查看/切換權限模式\n" +
			"/provider [list|add|...] — 管理 API Provider\n" +
			"/memory [add|global|...] — 查看/編輯記憶檔案\n" +
			"/allow <工具名> — 預授權工具\n" +
			"/lang [en|zh|...] — 查看/切換語言",
		LangJapanese: "**エージェント設定**\n" +
			"/model [switch <名前>] — モデルの表示/切り替え\n" +
			"/mode [名前] — 権限モードの表示/切り替え\n" +
			"/provider [list|add|...] — API プロバイダ管理\n" +
			"/memory [add|global|...] — メモリの表示/編集\n" +
			"/allow <ツール名> — ツールを事前許可\n" +
			"/lang [en|zh|...] — 言語の表示/切り替え",
		LangSpanish: "**Configuración del agente**\n" +
			"/model [switch <nombre>] — Ver/cambiar modelo\n" +
			"/mode [nombre] — Ver/cambiar modo de permisos\n" +
			"/provider [list|add|...] — Gestionar proveedores\n" +
			"/memory [add|global|...] — Ver/editar memoria\n" +
			"/allow <herramienta> — Pre-autorizar herramienta\n" +
			"/lang [en|zh|...] — Ver/cambiar idioma",
	},
	MsgHelpToolsSection: {
		LangEnglish: "**Tools & Automation**\n" +
			"/shell <command> — Run a shell command (! shortcut)\n" +
			"/show <ref> — View file / directory / snippet by reference\n" +
			"/dir [ls [page]|path|reset] — Browse folders or change work directory\n" +
			"/cron [add|list|exec|del|...] — Scheduled tasks\n" +
			"/timer [add|list|del|...] — One-shot timers\n" +
			"/commands [add|del] — Custom commands\n" +
			"/alias [add|del] — Command aliases\n" +
			"/skills — List agent skills\n" +
			"/compress — Compress context\n" +
			"/stop — Stop current execution",
		LangChinese: "**工具与自动化**\n" +
			"/shell <命令> — 执行 Shell 命令（!快捷方式）\n" +
			"/show <引用> — 按引用查看文件、目录或代码片段\n" +
			"/dir [ls [页码]|路径|reset] — 浏览文件夹或切换工作目录\n" +
			"/cron [add|list|exec|del|...] — 定时任务\n" +
			"/timer [add|list|del|...] — 一次性定时器\n" +
			"/commands [add|del] — 自定义命令\n" +
			"/alias [add|del] — 命令别名\n" +
			"/skills — 列出 Agent Skills\n" +
			"/compress — 压缩上下文\n" +
			"/stop — 停止当前执行",
		LangTraditionalChinese: "**工具與自動化**\n" +
			"/shell <命令> — 執行 Shell 命令（!快捷方式）\n" +
			"/show <引用> — 按引用查看檔案、目錄或程式碼片段\n" +
			"/dir [ls [頁碼]|路徑|reset] — 瀏覽資料夾或切換工作目錄\n" +
			"/cron [add|list|exec|del|...] — 定時任務\n" +
			"/timer [add|list|del|...] — 一次性定時器\n" +
			"/commands [add|del] — 自訂命令\n" +
			"/alias [add|del] — 命令別名\n" +
			"/skills — 列出 Agent Skills\n" +
			"/compress — 壓縮上下文\n" +
			"/stop — 停止當前執行",
		LangJapanese: "**ツール・自動化**\n" +
			"/shell <コマンド> — シェルコマンド実行（!ショートカット）\n" +
			"/show <参照> — ファイル/ディレクトリ/スニペットを参照で表示\n" +
			"/dir [ls [ページ]|パス|reset] — フォルダー一覧と作業ディレクトリの切り替え\n" +
			"/cron [add|list|exec|del|...] — スケジュールタスク\n" +
			"/timer [add|list|del|...] — ワンショットタイマー\n" +
			"/commands [add|del] — カスタムコマンド\n" +
			"/alias [add|del] — コマンドエイリアス\n" +
			"/skills — エージェントスキル一覧\n" +
			"/compress — コンテキスト圧縮\n" +
			"/stop — 現在の実行を停止",
		LangSpanish: "**Herramientas y automatización**\n" +
			"/shell <comando> — Ejecutar comando shell (! atajo)\n" +
			"/show <ref> — Ver archivo/directorio/fragmento por referencia\n" +
			"/dir [ls [página]|ruta|reset] — Listar carpetas o cambiar directorio de trabajo\n" +
			"/cron [add|list|exec|del|...] — Tareas programadas\n" +
			"/timer [add|list|del|...] — Temporizadores de uso único\n" +
			"/commands [add|del] — Comandos personalizados\n" +
			"/alias [add|del] — Alias de comandos\n" +
			"/skills — Listar skills del agente\n" +
			"/compress — Comprimir contexto\n" +
			"/stop — Detener ejecución actual",
	},
	MsgHelpSystemSection: {
		LangEnglish: "**System**\n" +
			"/config [get|set|reload] — Runtime configuration\n" +
			"/doctor — System diagnostics\n" +
			"/usage [refresh|quota] — Native usage, provider quota and footer settings\n" +
			"/sum — Token and turn summary\n" +
			"/whoami — Show your User ID\n" +
			"/upgrade — Check for updates\n" +
			"/restart — Restart service\n" +
			"/status — System status\n" +
			"/version — Show version",
		LangChinese: "**系统**\n" +
			"/config [get|set|reload] — 运行时配置\n" +
			"/doctor — 系统诊断\n" +
			"/usage [refresh|quota] — 原生用量、供应商额度和富文本设置\n" +
			"/sum — 用量统计\n" +
			"/whoami — 查看你的 User ID\n" +
			"/upgrade — 检查更新\n" +
			"/restart — 重启服务\n" +
			"/status — 系统状态\n" +
			"/version — 查看版本",
		LangTraditionalChinese: "**系統**\n" +
			"/config [get|set|reload] — 執行階段配置\n" +
			"/doctor — 系統診斷\n" +
			"/usage [refresh|quota] — 原生用量、供應商額度和富文字設定\n" +
			"/sum — 用量統計\n" +
			"/whoami — 查看你的 User ID\n" +
			"/upgrade — 檢查更新\n" +
			"/restart — 重啟服務\n" +
			"/status — 系統狀態\n" +
			"/version — 查看版本",
		LangJapanese: "**システム**\n" +
			"/config [get|set|reload] — ランタイム設定\n" +
			"/doctor — システム診断\n" +
			"/usage [refresh|quota] — 使用量・残高・カード設定\n" +
			"/sum — 使用量集計\n" +
			"/whoami — User ID を表示\n" +
			"/upgrade — アップデート確認\n" +
			"/restart — サービス再起動\n" +
			"/status — システム状態\n" +
			"/version — バージョン表示",
		LangSpanish: "**Sistema**\n" +
			"/config [get|set|reload] — Configuración\n" +
			"/doctor — Diagnósticos del sistema\n" +
			"/usage [refresh|quota] — Uso nativo, cuota y ajustes de tarjeta\n" +
			"/sum — Resumen de uso\n" +
			"/whoami — Mostrar tu User ID\n" +
			"/upgrade — Buscar actualizaciones\n" +
			"/restart — Reiniciar servicio\n" +
			"/status — Estado del sistema\n" +
			"/version — Mostrar versión",
	},
	MsgHelpTip: {
		LangEnglish:            "Tip: Commands support prefix matching, e.g. /pro l = /provider list",
		LangChinese:            "提示：命令支持前缀匹配，如 /pro l = /provider list",
		LangTraditionalChinese: "提示：命令支持前綴匹配，如 /pro l = /provider list",
		LangJapanese:           "ヒント：コマンドはプレフィックスマッチに対応、例: /pro l = /provider list",
		LangSpanish:            "Consejo: Los comandos admiten coincidencia por prefijo, ej. /pro l = /provider list",
	},
	MsgListTitle: {
		LangEnglish:            "**%s Sessions** (%d)\n\n",
		LangChinese:            "**%s 会话列表** (%d)\n\n",
		LangTraditionalChinese: "**%s 會話列表** (%d)\n\n",
		LangJapanese:           "**%s セッション** (%d)\n\n",
		LangSpanish:            "**Sesiones de %s** (%d)\n\n",
	},
	MsgListTitlePaged: {
		LangEnglish:            "**%s Sessions** (%d) · Page %d/%d\n\n",
		LangChinese:            "**%s 会话列表** (%d) · 第 %d/%d 页\n\n",
		LangTraditionalChinese: "**%s 會話列表** (%d) · 第 %d/%d 頁\n\n",
		LangJapanese:           "**%s セッション** (%d) · %d/%d ページ\n\n",
		LangSpanish:            "**Sesiones de %s** (%d) · Página %d/%d\n\n",
	},
	MsgListEmpty: {
		LangEnglish:            "No sessions found for this project.",
		LangChinese:            "未找到此项目的会话。",
		LangTraditionalChinese: "未找到此項目的會話。",
		LangJapanese:           "このプロジェクトのセッションが見つかりません。",
		LangSpanish:            "No se encontraron sesiones para este proyecto.",
	},
	MsgListMore: {
		LangEnglish:            "\n... and %d more\n",
		LangChinese:            "\n... 还有 %d 条\n",
		LangTraditionalChinese: "\n... 還有 %d 條\n",
		LangJapanese:           "\n... 他 %d 件\n",
		LangSpanish:            "\n... y %d más\n",
	},
	MsgListPageHint: {
		LangEnglish:            "\n\nPage %d/%d \n\n`/list <page>` for more\n",
		LangChinese:            "\n\n第 %d/%d 页 \n\n`/list <页码>` 翻页\n",
		LangTraditionalChinese: "\n\n第 %d/%d 頁 \n\n`/list <頁碼>` 翻頁\n",
		LangJapanese:           "\n\n%d/%d ページ \n\n`/list <ページ>` で移動\n",
		LangSpanish:            "\n\nPágina %d/%d \n\n`/list <página>` para más\n",
	},
	MsgListSwitchHint: {
		LangEnglish:            "\n`/switch <number>` to switch session",
		LangChinese:            "\n`/switch <序号>` 切换会话",
		LangTraditionalChinese: "\n`/switch <序號>` 切換會話",
		LangJapanese:           "\n`/switch <番号>` でセッション切替",
		LangSpanish:            "\n`/switch <número>` para cambiar sesión",
	},
	MsgListError: {
		LangEnglish:            "❌ Failed to list sessions: %v",
		LangChinese:            "❌ 获取会话列表失败: %v",
		LangTraditionalChinese: "❌ 取得會話列表失敗: %v",
		LangJapanese:           "❌ セッション一覧の取得に失敗しました: %v",
		LangSpanish:            "❌ Error al listar sesiones: %v",
	},
	MsgHistoryEmpty: {
		LangEnglish:            "No history in current session.",
		LangChinese:            "当前会话暂无历史消息。",
		LangTraditionalChinese: "當前會話暫無歷史訊息。",
		LangJapanese:           "現在のセッションに履歴がありません。",
		LangSpanish:            "No hay historial en la sesión actual.",
	},
	MsgHistoryReadFailed: {
		LangEnglish:            "Failed to read session history.",
		LangChinese:            "读取会话历史失败。",
		LangTraditionalChinese: "讀取會話歷史失敗。",
		LangJapanese:           "セッション履歴の読み取りに失敗しました。",
		LangSpanish:            "No se pudo leer el historial de la sesión.",
	},
	MsgNameUsage: {
		LangEnglish:            "Usage:\n`/name <text>` — name the current session\n`/name <number> <text>` — name a session by list number",
		LangChinese:            "用法：\n`/name <名称>` — 命名当前会话\n`/name <序号> <名称>` — 按列表序号命名会话",
		LangTraditionalChinese: "用法：\n`/name <名稱>` — 命名當前會話\n`/name <序號> <名稱>` — 按列表序號命名會話",
		LangJapanese:           "使い方：\n`/name <名前>` — 現在のセッションに名前を付ける\n`/name <番号> <名前>` — リスト番号でセッションに名前を付ける",
		LangSpanish:            "Uso:\n`/name <texto>` — nombrar la sesión actual\n`/name <número> <texto>` — nombrar una sesión por número de lista",
	},
	MsgNameSet: {
		LangEnglish:            "✅ Session named: **%s** (%s)",
		LangChinese:            "✅ 会话已命名：**%s** (%s)",
		LangTraditionalChinese: "✅ 會話已命名：**%s** (%s)",
		LangJapanese:           "✅ セッション名設定：**%s** (%s)",
		LangSpanish:            "✅ Sesión nombrada: **%s** (%s)",
	},
	MsgNameNoSession: {
		LangEnglish:            "❌ No active session. Send a message first or switch to a session.",
		LangChinese:            "❌ 没有活跃会话，请先发送消息或切换到一个会话。",
		LangTraditionalChinese: "❌ 沒有活躍會話，請先傳送訊息或切換到一個會話。",
		LangJapanese:           "❌ アクティブなセッションがありません。メッセージを送信するかセッションに切り替えてください。",
		LangSpanish:            "❌ No hay sesión activa. Envía un mensaje primero o cambia a una sesión.",
	},
	MsgProviderNewButton: {
		LangEnglish:            "New",
		LangChinese:            "New",
		LangTraditionalChinese: "New",
		LangJapanese:           "New",
		LangSpanish:            "New",
	},
	MsgProviderFormTitle: {
		LangEnglish:            "New Provider",
		LangChinese:            "新增 Provider",
		LangTraditionalChinese: "新增 Provider",
		LangJapanese:           "プロバイダーを作成",
		LangSpanish:            "Nuevo proveedor",
	},
	MsgProviderFormHint: {
		LangEnglish:            "Fill in the fields, then save. You can select the new provider from the Provider menu.",
		LangChinese:            "填写以下配置后保存，即可在 Provider 列表中选择。",
		LangTraditionalChinese: "填寫以下設定後儲存，即可在 Provider 清單中選擇。",
		LangJapanese:           "入力して保存すると、Provider メニューから選択できます。",
		LangSpanish:            "Completa los campos y guarda. Después podrás seleccionarlo en el menú Provider.",
	},
	MsgProviderFormName: {
		LangEnglish:            "Provider name",
		LangChinese:            "Provider 名称",
		LangTraditionalChinese: "Provider 名稱",
		LangJapanese:           "プロバイダー名",
		LangSpanish:            "Nombre del proveedor",
	},
	MsgProviderFormURL: {
		LangEnglish:            "API address (Base URL)",
		LangChinese:            "API 地址（Base URL）",
		LangTraditionalChinese: "API 位址（Base URL）",
		LangJapanese:           "API アドレス（Base URL）",
		LangSpanish:            "Dirección de API (Base URL)",
	},
	MsgProviderFormKey: {
		LangEnglish:            "API Key",
		LangChinese:            "API Key",
		LangTraditionalChinese: "API Key",
		LangJapanese:           "API Key",
		LangSpanish:            "API Key",
	},
	MsgProviderFormModel: {
		LangEnglish:            "Model (optional)",
		LangChinese:            "模型（可选）",
		LangTraditionalChinese: "模型（選填）",
		LangJapanese:           "モデル（任意）",
		LangSpanish:            "Modelo (opcional)",
	},
	MsgProviderFormModelHint: {
		LangEnglish:            "Leave blank to use the default model",
		LangChinese:            "留空使用默认模型",
		LangTraditionalChinese: "留空使用預設模型",
		LangJapanese:           "空欄なら既定のモデルを使用",
		LangSpanish:            "Vacío para usar el modelo predeterminado",
	},
	MsgProviderFormSave: {
		LangEnglish:            "Save",
		LangChinese:            "保存",
		LangTraditionalChinese: "儲存",
		LangJapanese:           "保存",
		LangSpanish:            "Guardar",
	},
	MsgProviderFormCancel: {
		LangEnglish:            "Cancel",
		LangChinese:            "取消",
		LangTraditionalChinese: "取消",
		LangJapanese:           "キャンセル",
		LangSpanish:            "Cancelar",
	},
	MsgProviderFormUnsupported: {
		LangEnglish:            "This platform does not support input forms. Use /provider add to add a provider.",
		LangChinese:            "当前平台不支持输入表单，请使用 /provider add 添加。",
		LangTraditionalChinese: "目前平台不支援輸入表單，請使用 /provider add 新增。",
		LangJapanese:           "このプラットフォームでは入力フォームを使用できません。/provider add を使用してください。",
		LangSpanish:            "Esta plataforma no admite formularios. Usa /provider add.",
	},
	MsgProviderFormExpired: {
		LangEnglish:            "This form has expired, was completed, or belongs to another user. Click New again.",
		LangChinese:            "此表单已过期、已完成或不属于你，请重新点击 New。",
		LangTraditionalChinese: "此表單已過期、已完成或不屬於你，請重新點擊 New。",
		LangJapanese:           "このフォームは期限切れ、完了済み、または別のユーザーのものです。New を押してください。",
		LangSpanish:            "El formulario caducó, ya se completó o pertenece a otro usuario. Pulsa New de nuevo.",
	},
	MsgProviderFormDuplicate: {
		LangEnglish:            "Provider name already exists. Choose another name.",
		LangChinese:            "Provider 名称已存在，请换一个名称。",
		LangTraditionalChinese: "Provider 名稱已存在，請使用其他名稱。",
		LangJapanese:           "同じプロバイダー名が存在します。別の名前を入力してください。",
		LangSpanish:            "Ya existe un proveedor con ese nombre. Elige otro.",
	},
	MsgProviderFormSaveFailed: {
		LangEnglish:            "Could not save the configuration. Nothing was added. Please retry.",
		LangChinese:            "配置保存失败，尚未新增，请重试。",
		LangTraditionalChinese: "設定儲存失敗，尚未新增，請重試。",
		LangJapanese:           "設定を保存できませんでした。追加されていません。再試行してください。",
		LangSpanish:            "No se pudo guardar la configuración. No se añadió nada. Inténtalo de nuevo.",
	},
	MsgProviderFormSaved: {
		LangEnglish:            "✅ Provider saved. Select it below to activate.",
		LangChinese:            "✅ Provider 已保存，可在下方选择并启用。",
		LangTraditionalChinese: "✅ Provider 已儲存，可在下方選擇並啟用。",
		LangJapanese:           "✅ プロバイダーを保存しました。以下から選択して有効にしてください。",
		LangSpanish:            "✅ Proveedor guardado. Selecciónalo abajo para activarlo.",
	},
	MsgProviderFormNameInvalid: {
		LangEnglish:            "Provider name: use 1–64 letters, digits, dots, hyphens or underscores; \"clear\" is reserved.",
		LangChinese:            "Provider 名称：请使用 1–64 个字母、汉字、数字、点、短横线或下划线，不能使用保留名称 clear。",
		LangTraditionalChinese: "Provider 名稱：請使用 1–64 個字母、漢字、數字、點、連字號或底線，不可使用保留名稱 clear。",
		LangJapanese:           "名前は1～64文字の文字・数字・ドット・ハイフン・アンダースコアを使用してください。clear は予約語です。",
		LangSpanish:            "Nombre: 1–64 letras, dígitos, puntos, guiones o guiones bajos; clear está reservado.",
	},
	MsgProviderFormKeyInvalid: {
		LangEnglish:            "API Key is required and cannot contain spaces or line breaks (maximum 1000 bytes).",
		LangChinese:            "API Key 必填，内部不能有空格或换行，最长 1000 字节。",
		LangTraditionalChinese: "API Key 必填，內部不可有空格或換行，最長 1000 位元組。",
		LangJapanese:           "API Key は必須です。空白・改行は使用できません（最大1000バイト）。",
		LangSpanish:            "API Key es obligatorio, sin espacios ni saltos de línea (máximo 1000 bytes).",
	},
	MsgProviderFormURLInvalid: {
		LangEnglish:            "API address: enter a complete http:// or https:// URL without credentials, query parameters or fragments.",
		LangChinese:            "API 地址：请填写完整的 http:// 或 https:// 地址，不要包含账号密码、查询参数或 # 片段。",
		LangTraditionalChinese: "API 位址：請填寫完整的 http:// 或 https:// 位址，不要包含帳號密碼、查詢參數或 # 片段。",
		LangJapanese:           "API アドレスは完全な http:// または https:// URL を入力してください。認証情報・クエリ・フラグメントは使用できません。",
		LangSpanish:            "Dirección de API: URL completa http:// o https://, sin credenciales, parámetros de consulta ni fragmentos.",
	},
	MsgProviderFormModelInvalid: {
		LangEnglish:            "Model: use a model ID without spaces or line breaks (maximum 200 bytes), or leave blank.",
		LangChinese:            "模型：请填写不含空格或换行的模型 ID（最长 200 字节），也可留空。",
		LangTraditionalChinese: "模型：請填寫不含空格或換行的模型 ID（最長 200 位元組），亦可留空。",
		LangJapanese:           "モデルIDに空白・改行は使用できません（最大200バイト）。空欄でも構いません。",
		LangSpanish:            "Modelo: ID sin espacios ni saltos de línea (máximo 200 bytes), o déjalo vacío.",
	},
	MsgProviderImportButton: {
		LangEnglish:            "Import",
		LangChinese:            "导入",
		LangTraditionalChinese: "匯入",
		LangJapanese:           "インポート",
		LangSpanish:            "Importar",
	},
	MsgProviderExportButton: {
		LangEnglish:            "Export",
		LangChinese:            "导出",
		LangTraditionalChinese: "匯出",
		LangJapanese:           "エクスポート",
		LangSpanish:            "Exportar",
	},
	MsgProviderForceButton: {
		LangEnglish:            "Force sync",
		LangChinese:            "强制同步",
		LangTraditionalChinese: "強制同步",
		LangJapanese:           "強制同期",
		LangSpanish:            "Forzar sync",
	},
	MsgProviderTransferUnavailable: {
		LangEnglish:            "Provider transfer is unavailable for this project.",
		LangChinese:            "此项目暂未启用 Provider 导入导出。",
		LangTraditionalChinese: "此專案暫未啟用 Provider 匯入匯出。",
		LangJapanese:           "このプロジェクトではプロバイダの転送を利用できません。",
		LangSpanish:            "La transferencia de proveedores no está disponible para este proyecto.",
	},
	MsgProviderExportNoFiles: {
		LangEnglish:            "This platform cannot send provider configuration files.",
		LangChinese:            "当前平台不支持发送 Provider 配置文件。",
		LangTraditionalChinese: "目前平台不支援傳送 Provider 設定檔。",
		LangJapanese:           "このプラットフォームはプロバイダ設定ファイルを送信できません。",
		LangSpanish:            "Esta plataforma no puede enviar archivos de configuración de proveedores.",
	},
	MsgProviderExportFailed: {
		LangEnglish:            "Provider export failed. Check the project configuration and file delivery.",
		LangChinese:            "Provider 导出失败，请检查项目配置和文件发送状态。",
		LangTraditionalChinese: "Provider 匯出失敗，請檢查專案設定與檔案傳送狀態。",
		LangJapanese:           "プロバイダのエクスポートに失敗しました。設定とファイル送信を確認してください。",
		LangSpanish:            "No se pudieron exportar los proveedores. Revise la configuración y el envío de archivos.",
	},
	MsgProviderExported: {
		LangEnglish:            "Exported %d providers. Forward the file to another CC Connect project to import automatically. It contains full API keys; recipients can use these credentials.",
		LangChinese:            "已导出 %d 个 Provider。将配置文件消息直接转发给另一个 CC Connect 项目即可自动导入。文件包含完整 API Key，接收者可使用这些凭据。",
		LangTraditionalChinese: "已匯出 %d 個 Provider。將設定檔訊息直接轉寄給另一個 CC Connect 專案即可自動匯入。檔案包含完整 API Key，接收者可使用這些憑證。",
		LangJapanese:           "%d 件のプロバイダをエクスポートしました。ファイルを別の CC Connect プロジェクトに転送すると自動的にインポートされます。完全な API キーを含むため、受信者は認証情報を使用できます。",
		LangSpanish:            "Se exportaron %d proveedores. Reenvíe el archivo a otro proyecto de CC Connect para importarlos automáticamente. Contiene las claves API completas, que los destinatarios podrán utilizar.",
	},
	MsgProviderForceArmed: {
		LangEnglish:            "Force import is armed for 5 minutes. Forward the exported Provider file here from this account. Your next import replaces ALL providers in this project and refreshes its Agent sessions. Other projects are unaffected. This applies once, including failed attempts. Cancel with /provider import --cancel.",
		LangChinese:            "已开启强制同步，有效期 5 分钟。请使用当前账号，在本会话转发导出的 Provider 文件。下一次导入会完全替换本项目的全部 Provider，并刷新 Agent 会话；其他项目不受影响。本次授权仅生效一次，导入失败也会消耗。可用 /provider import --cancel 取消。",
		LangTraditionalChinese: "已開啟強制同步，有效期 5 分鐘。請使用目前帳號，在本對話轉寄匯出的 Provider 檔案。下一次匯入會完全取代本專案的全部 Provider，並重新整理 Agent 工作階段；其他專案不受影響。僅生效一次，失敗也會消耗。可用 /provider import --cancel 取消。",
		LangJapanese:           "強制インポートを5分間有効にしました。同じアカウントからこの会話に設定ファイルを転送してください。次のインポートでこのプロジェクトの全プロバイダを置換し、Agent セッションを更新します。他のプロジェクトには影響しません。失敗を含め1回限りです。取消: /provider import --cancel",
		LangSpanish:            "Importación forzada activada durante 5 minutos. Reenvíe el archivo aquí desde esta cuenta. La próxima importación sustituirá TODOS los proveedores de este proyecto y reiniciará sus sesiones del agente. No afecta a otros proyectos. Se consume una vez, incluso si falla. Cancelar: /provider import --cancel.",
	},
	MsgProviderForceCancelled: {
		LangEnglish:            "Force import cancelled. Future files use normal import with duplicate skipping.",
		LangChinese:            "已取消强制同步。之后发送的文件将按普通导入处理，并跳过重复配置。",
		LangTraditionalChinese: "已取消強制同步。之後傳送的檔案將以一般匯入處理，並略過重複設定。",
		LangJapanese:           "強制インポートを取り消しました。以降は重複をスキップする通常のインポートになります。",
		LangSpanish:            "Importación forzada cancelada. Los próximos archivos se importarán normalmente, omitiendo duplicados.",
	},
	MsgProviderForceExpired: {
		LangEnglish:            "Force import expired. Nothing was imported. Send /provider import --force again, then forward the file.",
		LangChinese:            "强制同步已过期，本次未导入。请重新发送 /provider import --force，再转发配置文件。",
		LangTraditionalChinese: "強制同步已過期，本次未匯入。請重新傳送 /provider import --force，再轉寄設定檔。",
		LangJapanese:           "強制インポートの有効期限が切れました。設定は変更していません。/provider import --force を再送してからファイルを転送してください。",
		LangSpanish:            "La importación forzada ha caducado. No se importó nada. Envíe /provider import --force de nuevo y reenvíe el archivo.",
	},
	MsgProviderForceFailed: {
		LangEnglish:            "Force import failed. The original providers are unchanged. Use a valid, non-empty export with unique provider names and check config write access. Send /provider import --force again before retrying.",
		LangChinese:            "强制同步失败，原 Provider 配置未改变。请使用有效、非空且名称不重复的导出文件，并检查配置写入权限。重试前请重新发送 /provider import --force。",
		LangTraditionalChinese: "強制同步失敗，原 Provider 設定未改變。請使用有效、非空且名稱不重複的匯出檔案，並檢查設定寫入權限。重試前請重新傳送 /provider import --force。",
		LangJapanese:           "強制インポートに失敗しました。元の設定は変更していません。名前が重複せず空でない有効なファイルと書き込み権限を確認し、再試行前に /provider import --force を再送してください。",
		LangSpanish:            "La importación forzada falló. Los proveedores originales no cambiaron. Use un archivo válido no vacío con nombres únicos y compruebe los permisos de escritura. Envíe /provider import --force antes de reintentar.",
	},
	MsgProviderForceImported: {
		LangEnglish:            "Force import complete: this project now has exactly %d providers from the file. Agent sessions have been refreshed. Future files use normal import.",
		LangChinese:            "强制同步完成：本项目的 Provider 已完全替换为文件中的 %d 个配置，Agent 会话已刷新。之后发送的文件恢复为普通导入。",
		LangTraditionalChinese: "強制同步完成：本專案的 Provider 已完全取代為檔案中的 %d 個設定，Agent 工作階段已重新整理。之後傳送的檔案恢復一般匯入。",
		LangJapanese:           "強制インポート完了：このプロジェクトのプロバイダをファイル内の %d 件に置換し、Agent セッションを更新しました。以降は通常のインポートになります。",
		LangSpanish:            "Importación forzada completada: el proyecto contiene exactamente los %d proveedores del archivo. Se reiniciaron las sesiones del agente. Los próximos archivos usarán la importación normal.",
	},
	MsgProviderImportUsage: {
		LangEnglish:            "Forward a file produced by /provider export to this project. It imports automatically; no editing or extra command is needed. To replace all providers, send /provider import --force first; cancel with /provider import --cancel.",
		LangChinese:            "将 /provider export 导出的配置文件消息转发给本项目即可自动导入，无需修改内容或补发命令。完全替换请先发送 /provider import --force；取消请用 /provider import --cancel。",
		LangTraditionalChinese: "將 /provider export 匯出的設定檔訊息轉寄給本專案即可自動匯入，無需修改內容或補發指令。完全取代請先傳送 /provider import --force；取消請用 /provider import --cancel。",
		LangJapanese:           "/provider export で作成したファイルをこのプロジェクトに転送してください。編集や追加コマンドなしで自動的にインポートされます。全置換: /provider import --force、取消: /provider import --cancel。",
		LangSpanish:            "Reenvíe a este proyecto un archivo generado por /provider export. Se importa automáticamente, sin editarlo ni enviar otro comando. Para sustituir todos: /provider import --force; cancelar: /provider import --cancel.",
	},
	MsgProviderImportFailed: {
		LangEnglish:            "Provider import failed: the file is invalid or unsupported, or the configuration could not be saved. No providers were imported. Export a fresh file and check config write access.",
		LangChinese:            "Provider 导入失败：文件格式或版本无效，或配置无法保存。本次未导入任何 Provider。请重新导出，并检查配置文件写入权限。",
		LangTraditionalChinese: "Provider 匯入失敗：檔案格式或版本無效，或設定無法儲存。本次未匯入任何 Provider。請重新匯出，並檢查設定檔寫入權限。",
		LangJapanese:           "インポートに失敗しました。ファイル形式・バージョンが無効か、設定を保存できません。プロバイダは追加されていません。再エクスポートし、書き込み権限を確認してください。",
		LangSpanish:            "Error de importación: archivo o versión no válidos, o no se pudo guardar la configuración. No se importó ningún proveedor. Exporte de nuevo y compruebe los permisos de escritura.",
	},
	MsgProviderImported: {
		LangEnglish:            "Provider import complete: %d added, %d skipped.",
		LangChinese:            "Provider 导入完成：新增 %d 个，跳过 %d 个。",
		LangTraditionalChinese: "Provider 匯入完成：新增 %d 個，略過 %d 個。",
		LangJapanese:           "プロバイダのインポート完了：追加 %d 件、スキップ %d 件。",
		LangSpanish:            "Importación completada: %d añadidos, %d omitidos.",
	},
	MsgProviderImportAdded: {
		LangEnglish:            "Added: %s",
		LangChinese:            "新增：%s",
		LangTraditionalChinese: "新增：%s",
		LangJapanese:           "追加：%s",
		LangSpanish:            "Añadido: %s",
	},
	MsgProviderImportSkippedName: {
		LangEnglish:            "Skipped: %s (name already exists)",
		LangChinese:            "跳过：%s（名称已存在）",
		LangTraditionalChinese: "略過：%s（名稱已存在）",
		LangJapanese:           "スキップ：%s（同名のプロバイダが存在）",
		LangSpanish:            "Omitido: %s (el nombre ya existe)",
	},
	MsgProviderImportSkippedCredentials: {
		LangEnglish:            "Skipped: %s (API key and URL already exist)",
		LangChinese:            "跳过：%s（API Key 与 URL 均已存在）",
		LangTraditionalChinese: "略過：%s（API Key 與 URL 均已存在）",
		LangJapanese:           "スキップ：%s（API キーと URL が重複）",
		LangSpanish:            "Omitido: %s (clave API y URL duplicadas)",
	},
	MsgProviderNotSupported: {
		LangEnglish:            "This agent does not support provider switching.",
		LangChinese:            "当前 Agent 不支持 Provider 切换。",
		LangTraditionalChinese: "當前 Agent 不支援 Provider 切換。",
		LangJapanese:           "このエージェントはプロバイダの切り替えをサポートしていません。",
		LangSpanish:            "Este agente no soporta el cambio de proveedor.",
	},
	MsgProviderNone: {
		LangEnglish:            "No provider configured. Using agent's default environment.\n\nAdd providers in `config.toml` or via `cc-connect provider add`.",
		LangChinese:            "未配置 Provider，使用 Agent 默认环境。\n\n可在 `config.toml` 中添加或使用 `cc-connect provider add` 命令。",
		LangTraditionalChinese: "未配置 Provider，使用 Agent 預設環境。\n\n可在 `config.toml` 中新增或使用 `cc-connect provider add` 命令。",
		LangJapanese:           "プロバイダが設定されていません。エージェントのデフォルト環境を使用します。\n\n`config.toml` または `cc-connect provider add` でプロバイダを追加してください。",
		LangSpanish:            "No hay proveedor configurado. Usando el entorno predeterminado del agente.\n\nAgregue proveedores en `config.toml` o mediante `cc-connect provider add`.",
	},
	MsgProviderCurrent: {
		LangEnglish:            "📡 Active provider: **%s**\n\nUse `/provider list` to see all, `/provider switch <name>` to switch.",
		LangChinese:            "📡 当前 Provider: **%s**\n\n使用 `/provider list` 查看全部，`/provider switch <名称>` 切换。",
		LangTraditionalChinese: "📡 當前 Provider: **%s**\n\n使用 `/provider list` 查看全部，`/provider switch <名稱>` 切換。",
		LangJapanese:           "📡 現在のプロバイダ: **%s**\n\n`/provider list` で一覧、`/provider switch <名前>` で切り替え。",
		LangSpanish:            "📡 Proveedor activo: **%s**\n\nUse `/provider list` para ver todos, `/provider switch <nombre>` para cambiar.",
	},
	MsgProviderListTitle: {
		LangEnglish:            "📡 Providers\n\n",
		LangChinese:            "📡 Provider 列表\n\n",
		LangTraditionalChinese: "📡 Provider 列表\n\n",
		LangJapanese:           "📡 プロバイダ一覧\n\n",
		LangSpanish:            "📡 Proveedores\n\n",
	},
	MsgProviderListEmpty: {
		LangEnglish:            "No providers configured.\n\nAdd providers in `config.toml` or via `cc-connect provider add`.",
		LangChinese:            "未配置 Provider。\n\n可在 `config.toml` 中添加或使用 `cc-connect provider add` 命令。",
		LangTraditionalChinese: "未配置 Provider。\n\n可在 `config.toml` 中新增或使用 `cc-connect provider add` 命令。",
		LangJapanese:           "プロバイダが設定されていません。\n\n`config.toml` または `cc-connect provider add` で追加してください。",
		LangSpanish:            "No hay proveedores configurados.\n\nAgregue proveedores en `config.toml` o mediante `cc-connect provider add`.",
	},
	MsgProviderSwitchHint: {
		LangEnglish:            "`/provider switch <name>` to switch | `/provider clear` to reset",
		LangChinese:            "`/provider switch <名称>` 切换 | `/provider clear` 清除",
		LangTraditionalChinese: "`/provider switch <名稱>` 切換 | `/provider clear` 清除",
		LangJapanese:           "`/provider switch <名前>` で切り替え | `/provider clear` でリセット",
		LangSpanish:            "`/provider switch <nombre>` para cambiar | `/provider clear` para restablecer",
	},
	MsgProviderNotFound: {
		LangEnglish:            "❌ Provider %q not found. Use `/provider list` to see available providers.",
		LangChinese:            "❌ 未找到 Provider %q。使用 `/provider list` 查看可用列表。",
		LangTraditionalChinese: "❌ 未找到 Provider %q。使用 `/provider list` 查看可用列表。",
		LangJapanese:           "❌ プロバイダ %q が見つかりません。`/provider list` で一覧を確認してください。",
		LangSpanish:            "❌ Proveedor %q no encontrado. Use `/provider list` para ver los disponibles.",
	},
	"provider_thread_kept": {LangEnglish: "Selected **%s** for the next turn. Current thread retained.", LangChinese: "下一轮将使用 **%s**，已保留原会话。", LangTraditionalChinese: "下一輪將使用 **%s**，已保留原會話。", LangJapanese: "次のターンで **%s** を使用します。会話は保持されます。", LangSpanish: "Se usará **%s** en el próximo turno. Conversación conservada."},
	"provider_thread_incompatible": {
		LangEnglish:            "Cannot verify this provider for the current thread. Nothing changed. Check the provider configuration or use /new.",
		LangChinese:            "无法确认该服务商能续接当前会话，已保留原设置与历史。请检查服务商配置，或用 /new 新建会话。",
		LangTraditionalChinese: "無法確認該服務商能續接目前的對話，已保留原設定與歷史。請檢查服務商設定，或用 /new 建立對話。",
		LangJapanese:           "現在の会話を継続できるか確認できません。設定と履歴は変更されていません。設定を確認するか /new で新しい会話を開始してください。",
		LangSpanish:            "No se pudo verificar el proveedor para esta conversación. No se hicieron cambios. Revisa la configuración o usa /new.",
	},
	MsgProviderSwitched: {
		LangEnglish:            "✅ Provider switched to **%s**. New sessions will use this provider.",
		LangChinese:            "✅ Provider 已切换为 **%s**，新会话将使用此 Provider。",
		LangTraditionalChinese: "✅ Provider 已切換為 **%s**，新會話將使用此 Provider。",
		LangJapanese:           "✅ プロバイダを **%s** に切り替えました。新しいセッションで使用されます。",
		LangSpanish:            "✅ Proveedor cambiado a **%s**. Las nuevas sesiones usarán este proveedor.",
	},
	MsgProviderCleared: {
		LangEnglish:            "✅ Provider cleared. New sessions will use the default provider.",
		LangChinese:            "✅ Provider 已清除，新会话将使用默认 Provider。",
		LangTraditionalChinese: "✅ Provider 已清除，新會話將使用預設 Provider。",
		LangJapanese:           "✅ プロバイダをクリアしました。新しいセッションではデフォルトのプロバイダが使用されます。",
		LangSpanish:            "✅ Proveedor eliminado. Las nuevas sesiones usarán el proveedor predeterminado.",
	},
	MsgProviderAdded: {
		LangEnglish:            "✅ Provider **%s** added.\n\nUse `/provider switch %s` to activate.",
		LangChinese:            "✅ Provider **%s** 已添加。\n\n使用 `/provider switch %s` 激活。",
		LangTraditionalChinese: "✅ Provider **%s** 已新增。\n\n使用 `/provider switch %s` 啟用。",
		LangJapanese:           "✅ プロバイダ **%s** を追加しました。\n\n`/provider switch %s` で有効化してください。",
		LangSpanish:            "✅ Proveedor **%s** agregado.\n\nUse `/provider switch %s` para activarlo.",
	},
	MsgProviderAddUsage: {
		LangEnglish: "Usage:\n\n" +
			"`/provider add <name> <api_key> [base_url] [model]`\n\n" +
			"Or JSON:\n" +
			"`/provider add {\"name\":\"relay\",\"api_key\":\"sk-xxx\",\"base_url\":\"https://...\",\"model\":\"...\"}`",
		LangChinese: "用法:\n\n" +
			"`/provider add <名称> <api_key> [base_url] [model]`\n\n" +
			"或 JSON:\n" +
			"`/provider add {\"name\":\"relay\",\"api_key\":\"sk-xxx\",\"base_url\":\"https://...\",\"model\":\"...\"}`",
		LangTraditionalChinese: "用法:\n\n" +
			"`/provider add <名稱> <api_key> [base_url] [model]`\n\n" +
			"或 JSON:\n" +
			"`/provider add {\"name\":\"relay\",\"api_key\":\"sk-xxx\",\"base_url\":\"https://...\",\"model\":\"...\"}`",
		LangJapanese: "使い方:\n\n" +
			"`/provider add <名前> <api_key> [base_url] [model]`\n\n" +
			"または JSON:\n" +
			"`/provider add {\"name\":\"relay\",\"api_key\":\"sk-xxx\",\"base_url\":\"https://...\",\"model\":\"...\"}`",
		LangSpanish: "Uso:\n\n" +
			"`/provider add <nombre> <api_key> [base_url] [model]`\n\n" +
			"O JSON:\n" +
			"`/provider add {\"name\":\"relay\",\"api_key\":\"sk-xxx\",\"base_url\":\"https://...\",\"model\":\"...\"}`",
	},
	MsgProviderAddFailed: {
		LangEnglish:            "❌ Failed to add provider: %v",
		LangChinese:            "❌ 添加 Provider 失败: %v",
		LangTraditionalChinese: "❌ 新增 Provider 失敗: %v",
		LangJapanese:           "❌ プロバイダの追加に失敗しました: %v",
		LangSpanish:            "❌ Error al agregar proveedor: %v",
	},
	MsgProviderRemoved: {
		LangEnglish:            "✅ Provider **%s** removed.",
		LangChinese:            "✅ Provider **%s** 已移除。",
		LangTraditionalChinese: "✅ Provider **%s** 已移除。",
		LangJapanese:           "✅ プロバイダ **%s** を削除しました。",
		LangSpanish:            "✅ Proveedor **%s** eliminado.",
	},
	MsgProviderRemoveFailed: {
		LangEnglish:            "❌ Failed to remove provider: %v",
		LangChinese:            "❌ 移除 Provider 失败: %v",
		LangTraditionalChinese: "❌ 移除 Provider 失敗: %v",
		LangJapanese:           "❌ プロバイダの削除に失敗しました: %v",
		LangSpanish:            "❌ Error al eliminar proveedor: %v",
	},
	MsgCardTitleProviderAdd: {
		LangEnglish: "Add Provider", LangChinese: "添加服务商", LangTraditionalChinese: "新增服務商",
		LangJapanese: "プロバイダーを追加", LangSpanish: "Añadir proveedor",
	},
	MsgProviderAddPickHint: {
		LangEnglish:            "Pick a provider below, or choose **Other** to enter manually.\nAfter selecting, send your API key to complete.",
		LangChinese:            "选择一个服务商，或选择 **自定义** 手动填写。\n选择后，请发送你的 API Key 来完成添加。",
		LangTraditionalChinese: "選擇一個服務商，或選擇 **自訂** 手動填寫。\n選擇後，請傳送你的 API Key 來完成新增。",
		LangJapanese:           "プロバイダーを選択するか、**その他** を選んで手動入力してください。\n選択後、API キーを送信して完了します。",
		LangSpanish:            "Elige un proveedor o selecciona **Otro** para ingresar manualmente.\nDespués de seleccionar, envía tu API Key para completar.",
	},
	MsgProviderAddOther: {
		LangEnglish: "Other (manual)", LangChinese: "自定义 (手动)", LangTraditionalChinese: "自訂 (手動)",
		LangJapanese: "その他 (手動)", LangSpanish: "Otro (manual)",
	},
	MsgProviderAddApiKeyPrompt: {
		LangEnglish:            "✅ Selected **%s**.\n\nPlease send your **API Key** for this provider.\nFormat: just the key, e.g. `sk-xxxxxxxx`",
		LangChinese:            "✅ 已选择 **%s**。\n\n请发送你的 **API Key**。\n格式：直接发送密钥即可，如 `sk-xxxxxxxx`",
		LangTraditionalChinese: "✅ 已選擇 **%s**。\n\n請傳送你的 **API Key**。\n格式：直接傳送金鑰即可，如 `sk-xxxxxxxx`",
		LangJapanese:           "✅ **%s** を選択しました。\n\n**API キー** を送信してください。\n形式: キーをそのまま送信（例: `sk-xxxxxxxx`）",
		LangSpanish:            "✅ Seleccionado **%s**.\n\nPor favor envía tu **API Key** para este proveedor.\nFormato: solo la clave, por ejemplo `sk-xxxxxxxx`",
	},
	MsgProviderAddInviteHint: {
		LangEnglish:            "🔑 Don't have a key? Register here: %s",
		LangChinese:            "🔑 还没有 Key？点击注册获取：%s",
		LangTraditionalChinese: "🔑 還沒有 Key？點擊註冊取得：%s",
		LangJapanese:           "🔑 キーをお持ちでない場合はこちらから登録: %s",
		LangSpanish:            "🔑 ¿No tienes una clave? Regístrate aquí: %s",
	},
	MsgProviderLinkGlobal: {
		LangEnglish: "Link existing provider", LangChinese: "关联已有服务商", LangTraditionalChinese: "關聯已有服務商",
		LangJapanese: "既存プロバイダーをリンク", LangSpanish: "Vincular proveedor existente",
	},
	MsgProviderLinked: {
		LangEnglish:            "✅ Provider **%s** linked to this project.",
		LangChinese:            "✅ 已关联服务商 **%s** 到当前项目。",
		LangTraditionalChinese: "✅ 已關聯服務商 **%s** 到目前專案。",
		LangJapanese:           "✅ プロバイダー **%s** をこのプロジェクトにリンクしました。",
		LangSpanish:            "✅ Proveedor **%s** vinculado a este proyecto.",
	},
	MsgVoiceNotEnabled: {
		LangEnglish:            "🎙 Voice messages are not enabled. Please configure `[speech]` in config.toml.",
		LangChinese:            "🎙 语音消息未启用，请在 config.toml 中配置 `[speech]` 部分。",
		LangTraditionalChinese: "🎙 語音訊息未啟用，請在 config.toml 中配置 `[speech]` 部分。",
		LangJapanese:           "🎙 音声メッセージは有効になっていません。config.toml で `[speech]` を設定してください。",
		LangSpanish:            "🎙 Los mensajes de voz no están habilitados. Configure `[speech]` en config.toml.",
	},
	MsgVoiceUsingPlatformRecognition: {
		LangEnglish:            "⚠️ Voice transcription not configured, using %s built-in recognition",
		LangChinese:            "⚠️ 未配置语音转录，使用 %s 内置语音识别",
		LangTraditionalChinese: "⚠️ 未配置語音轉錄，使用 %s 內置語音識別",
		LangJapanese:           "⚠️ 音声転写が設定されていないため、%s の組み込み認識を使用",
		LangSpanish:            "⚠️ Transcripción de voz no configurada, usando reconocimiento integrado de %s",
	},
	MsgVoiceNoFFmpeg: {
		LangEnglish:            "🎙 Voice message requires `ffmpeg` for format conversion. Please install ffmpeg.",
		LangChinese:            "🎙 语音消息需要 `ffmpeg` 进行格式转换，请安装 ffmpeg。",
		LangTraditionalChinese: "🎙 語音訊息需要 `ffmpeg` 進行格式轉換，請安裝 ffmpeg。",
		LangJapanese:           "🎙 音声メッセージのフォーマット変換に `ffmpeg` が必要です。ffmpeg をインストールしてください。",
		LangSpanish:            "🎙 Los mensajes de voz requieren `ffmpeg` para la conversión de formato. Instale ffmpeg.",
	},
	MsgVoiceTranscribing: {
		LangEnglish:            "🎙 Transcribing voice message...",
		LangChinese:            "🎙 正在转录语音消息...",
		LangTraditionalChinese: "🎙 正在轉錄語音訊息...",
		LangJapanese:           "🎙 音声メッセージを文字起こし中...",
		LangSpanish:            "🎙 Transcribiendo mensaje de voz...",
	},
	MsgVoiceTranscribed: {
		LangEnglish:            "🎙 [Voice] %s",
		LangChinese:            "🎙 [语音] %s",
		LangTraditionalChinese: "🎙 [語音] %s",
		LangJapanese:           "🎙 [音声] %s",
		LangSpanish:            "🎙 [Voz] %s",
	},
	MsgVoiceTranscribeFailed: {
		LangEnglish:            "🎙 Voice transcription failed: %v",
		LangChinese:            "🎙 语音转文字失败: %v",
		LangTraditionalChinese: "🎙 語音轉文字失敗: %v",
		LangJapanese:           "🎙 音声の文字起こしに失敗しました: %v",
		LangSpanish:            "🎙 Error en la transcripción de voz: %v",
	},
	MsgVoiceEmpty: {
		LangEnglish:            "🎙 Voice message was empty or could not be recognized.",
		LangChinese:            "🎙 语音消息为空或无法识别。",
		LangTraditionalChinese: "🎙 語音訊息為空或無法識別。",
		LangJapanese:           "🎙 音声メッセージが空か、認識できませんでした。",
		LangSpanish:            "🎙 El mensaje de voz estaba vacío o no se pudo reconocer.",
	},
	MsgTTSNotEnabled: {
		LangEnglish:            "TTS is not enabled. Please configure `[tts]` in config.toml.",
		LangChinese:            "TTS 未启用，请在 config.toml 中配置 `[tts]` 部分。",
		LangTraditionalChinese: "TTS 未啟用，請在 config.toml 中配置 `[tts]` 部分。",
		LangJapanese:           "TTS は有効になっていません。config.toml で `[tts]` を設定してください。",
		LangSpanish:            "TTS no está habilitado. Configure `[tts]` en config.toml.",
	},
	MsgTTSStatus: {
		LangEnglish:            "TTS status: enabled=true, mode=%s, provider=%s",
		LangChinese:            "TTS 状态：enabled=true，mode=%s，provider=%s",
		LangTraditionalChinese: "TTS 狀態：enabled=true，mode=%s，provider=%s",
		LangJapanese:           "TTS 状態: enabled=true, mode=%s, provider=%s",
		LangSpanish:            "Estado TTS: enabled=true, mode=%s, provider=%s",
	},
	MsgTTSSwitched: {
		LangEnglish:            "TTS mode switched to: %s",
		LangChinese:            "TTS 已切换为 %s 模式",
		LangTraditionalChinese: "TTS 已切換為 %s 模式",
		LangJapanese:           "TTS モードを %s に切り替えました",
		LangSpanish:            "Modo TTS cambiado a: %s",
	},
	MsgTTSUsage: {
		LangEnglish:            "Usage: /tts [always|voice_only]",
		LangChinese:            "用法：/tts [always|voice_only]",
		LangTraditionalChinese: "用法：/tts [always|voice_only]",
		LangJapanese:           "使い方: /tts [always|voice_only]",
		LangSpanish:            "Uso: /tts [always|voice_only]",
	},
	MsgHeartbeatNotAvailable: {
		LangEnglish:            "Heartbeat is not configured for this project.",
		LangChinese:            "当前项目未配置心跳。",
		LangTraditionalChinese: "當前項目未配置心跳。",
		LangJapanese:           "このプロジェクトにはハートビートが設定されていません。",
		LangSpanish:            "El heartbeat no está configurado para este proyecto.",
	},
	MsgHeartbeatStatus: {
		LangEnglish: "💓 Heartbeat Status\n\n" +
			"State: %s\n" +
			"Interval: %d min\n" +
			"Only when idle: %s\n" +
			"Silent: %s\n" +
			"Runs: %d\n" +
			"Errors: %d\n" +
			"Skipped (busy): %d\n" +
			"%s",
		LangChinese: "💓 心跳状态\n\n" +
			"状态: %s\n" +
			"间隔: %d 分钟\n" +
			"仅空闲时: %s\n" +
			"静默: %s\n" +
			"执行次数: %d\n" +
			"失败次数: %d\n" +
			"跳过 (忙碌): %d\n" +
			"%s",
		LangTraditionalChinese: "💓 心跳狀態\n\n" +
			"狀態: %s\n" +
			"間隔: %d 分鐘\n" +
			"僅空閒時: %s\n" +
			"靜默: %s\n" +
			"執行次數: %d\n" +
			"失敗次數: %d\n" +
			"跳過 (忙碌): %d\n" +
			"%s",
		LangJapanese: "💓 ハートビート状態\n\n" +
			"状態: %s\n" +
			"間隔: %d 分\n" +
			"アイドル時のみ: %s\n" +
			"サイレント: %s\n" +
			"実行回数: %d\n" +
			"エラー: %d\n" +
			"スキップ (ビジー): %d\n" +
			"%s",
		LangSpanish: "💓 Estado del Heartbeat\n\n" +
			"Estado: %s\n" +
			"Intervalo: %d min\n" +
			"Solo cuando inactivo: %s\n" +
			"Silencioso: %s\n" +
			"Ejecuciones: %d\n" +
			"Errores: %d\n" +
			"Omitidos (ocupado): %d\n" +
			"%s",
	},
	MsgHeartbeatPaused: {
		LangEnglish:            "💓 Heartbeat paused.",
		LangChinese:            "💓 心跳已暂停。",
		LangTraditionalChinese: "💓 心跳已暫停。",
		LangJapanese:           "💓 ハートビートを一時停止しました。",
		LangSpanish:            "💓 Heartbeat pausado.",
	},
	MsgHeartbeatResumed: {
		LangEnglish:            "💓 Heartbeat resumed.",
		LangChinese:            "💓 心跳已恢复。",
		LangTraditionalChinese: "💓 心跳已恢復。",
		LangJapanese:           "💓 ハートビートを再開しました。",
		LangSpanish:            "💓 Heartbeat reanudado.",
	},
	MsgHeartbeatInterval: {
		LangEnglish:            "💓 Heartbeat interval changed to %d minutes.",
		LangChinese:            "💓 心跳间隔已调整为 %d 分钟。",
		LangTraditionalChinese: "💓 心跳間隔已調整為 %d 分鐘。",
		LangJapanese:           "💓 ハートビート間隔を %d 分に変更しました。",
		LangSpanish:            "💓 Intervalo del heartbeat cambiado a %d minutos.",
	},
	MsgHeartbeatTriggered: {
		LangEnglish:            "💓 Heartbeat triggered.",
		LangChinese:            "💓 心跳已触发。",
		LangTraditionalChinese: "💓 心跳已觸發。",
		LangJapanese:           "💓 ハートビートをトリガーしました。",
		LangSpanish:            "💓 Heartbeat activado.",
	},
	MsgHeartbeatUsage: {
		LangEnglish:            "Usage: /heartbeat [status|pause|resume|run|interval <mins>]",
		LangChinese:            "用法: /heartbeat [status|pause|resume|run|interval <分钟>]",
		LangTraditionalChinese: "用法: /heartbeat [status|pause|resume|run|interval <分鐘>]",
		LangJapanese:           "使い方: /heartbeat [status|pause|resume|run|interval <分>]",
		LangSpanish:            "Uso: /heartbeat [status|pause|resume|run|interval <minutos>]",
	},
	MsgHeartbeatInvalidMins: {
		LangEnglish:            "Invalid interval. Please provide a positive number of minutes.",
		LangChinese:            "无效的间隔。请输入正整数的分钟数。",
		LangTraditionalChinese: "無效的間隔。請輸入正整數的分鐘數。",
		LangJapanese:           "無効な間隔です。正の整数を分で指定してください。",
		LangSpanish:            "Intervalo inválido. Proporcione un número positivo de minutos.",
	},
	MsgCronNotAvailable: {
		LangEnglish:            "Cron scheduler is not available.",
		LangChinese:            "定时任务调度器未启用。",
		LangTraditionalChinese: "定時任務調度器未啟用。",
		LangJapanese:           "スケジューラは利用できません。",
		LangSpanish:            "El programador de tareas no está disponible.",
	},
	MsgCronUsage: {
		LangEnglish:            "Usage:\n/cron add <min> <hour> <day> <month> <weekday> <prompt>\n/cron list\n/cron exec <id>\n/cron del <id>\n/cron enable <id> · /cron disable <id>\n/cron mute <id> · /cron unmute <id>\n/cron setup — write cc-connect instructions to agent memory file",
		LangChinese:            "用法：\n/cron add <分> <时> <日> <月> <周> <任务描述>\n/cron list\n/cron exec <id> 立即执行\n/cron del <id>\n/cron enable <id> · /cron disable <id>\n/cron mute <id> · /cron unmute <id> 静音/取消静音\n/cron setup — 将 cc-connect 指令写入 agent 记忆文件",
		LangTraditionalChinese: "用法：\n/cron add <分> <時> <日> <月> <週> <任務描述>\n/cron list\n/cron exec <id> 立即執行\n/cron del <id>\n/cron enable <id> · /cron disable <id>\n/cron mute <id> · /cron unmute <id> 靜音/取消靜音\n/cron setup — 將 cc-connect 指令寫入 agent 記憶檔案",
		LangJapanese:           "使い方:\n/cron add <分> <時> <日> <月> <曜日> <タスク内容>\n/cron list\n/cron exec <id> 今すぐ実行\n/cron del <id>\n/cron enable <id> · /cron disable <id>\n/cron mute <id> · /cron unmute <id> ミュート/解除\n/cron setup — cc-connect の指示をエージェントのメモリファイルに書き込む",
		LangSpanish:            "Uso:\n/cron add <min> <hora> <día> <mes> <día_semana> <tarea>\n/cron list\n/cron exec <id>\n/cron del <id>\n/cron enable <id> · /cron disable <id>\n/cron mute <id> · /cron unmute <id>\n/cron setup — escribir las instrucciones de cc-connect en el archivo de memoria del agente",
	},
	MsgCronAddUsage: {
		LangEnglish:            "Usage: /cron add <min> <hour> <day> <month> <weekday> <prompt>\nExample: /cron add 0 6 * * * Collect GitHub trending data and send me a summary",
		LangChinese:            "用法：/cron add <分> <时> <日> <月> <周> <任务描述>\n示例：/cron add 0 6 * * * 收集 GitHub Trending 数据整理成简报发给我",
		LangTraditionalChinese: "用法：/cron add <分> <時> <日> <月> <週> <任務描述>\n範例：/cron add 0 6 * * * 收集 GitHub Trending 資料整理成簡報發給我",
		LangJapanese:           "使い方: /cron add <分> <時> <日> <月> <曜日> <タスク内容>\n例: /cron add 0 6 * * * GitHub Trending を収集してまとめを送って",
		LangSpanish:            "Uso: /cron add <min> <hora> <día> <mes> <día_semana> <tarea>\nEjemplo: /cron add 0 6 * * * Recopilar datos de GitHub Trending y enviarme un resumen",
	},
	MsgCronAdded: {
		LangEnglish:            "✅ Cron job created\nID: `%s`\nSchedule: `%s`\nPrompt: %s",
		LangChinese:            "✅ 定时任务已创建\nID: `%s`\n调度: `%s`\n内容: %s",
		LangTraditionalChinese: "✅ 定時任務已建立\nID: `%s`\n調度: `%s`\n內容: %s",
		LangJapanese:           "✅ スケジュールタスクを作成しました\nID: `%s`\nスケジュール: `%s`\n内容: %s",
		LangSpanish:            "✅ Tarea programada creada\nID: `%s`\nProgramación: `%s`\nContenido: %s",
	},
	MsgCronAddedExec: {
		LangEnglish:            "✅ Shell cron job created\nID: `%s`\nSchedule: `%s`\nCommand: `%s`",
		LangChinese:            "✅ Shell 定时任务已创建\nID: `%s`\n调度: `%s`\n命令: `%s`",
		LangTraditionalChinese: "✅ Shell 定時任務已建立\nID: `%s`\n調度: `%s`\n命令: `%s`",
		LangJapanese:           "✅ Shell スケジュールタスクを作成しました\nID: `%s`\nスケジュール: `%s`\nコマンド: `%s`",
		LangSpanish:            "✅ Tarea shell programada creada\nID: `%s`\nProgramación: `%s`\nComando: `%s`",
	},
	MsgCronAddExecUsage: {
		LangEnglish:            "Usage: /cron addexec <min> <hour> <day> <month> <weekday> <shell command>\nExample: /cron addexec 0 6 * * * df -h",
		LangChinese:            "用法：/cron addexec <分> <时> <日> <月> <周> <shell 命令>\n示例：/cron addexec 0 6 * * * df -h",
		LangTraditionalChinese: "用法：/cron addexec <分> <時> <日> <月> <週> <shell 命令>\n範例：/cron addexec 0 6 * * * df -h",
		LangJapanese:           "使い方: /cron addexec <分> <時> <日> <月> <曜日> <シェルコマンド>\n例: /cron addexec 0 6 * * * df -h",
		LangSpanish:            "Uso: /cron addexec <min> <hora> <día> <mes> <día_semana> <comando shell>\nEjemplo: /cron addexec 0 6 * * * df -h",
	},
	MsgCronEmpty: {
		LangEnglish:            "No recurring tasks.\n(For one-shot reminders/delays, use /timer)",
		LangChinese:            "暂无周期任务。\n（一次性提醒/延迟任务请用 /timer 查看）",
		LangTraditionalChinese: "暫無週期任務。\n（一次性提醒/延遲任務請用 /timer 查看）",
		LangJapanese:           "繰り返しタスクはありません。\n（ワンショットのリマインダーは /timer をご利用ください）",
		LangSpanish:            "No hay tareas recurrentes.\n(Para recordatorios únicos use /timer)",
	},
	MsgCronListTitle: {
		LangEnglish:            "⏰ Scheduled Tasks (%d)",
		LangChinese:            "⏰ 定时任务 (%d)",
		LangTraditionalChinese: "⏰ 定時任務 (%d)",
		LangJapanese:           "⏰ スケジュールタスク (%d)",
		LangSpanish:            "⏰ Tareas programadas (%d)",
	},
	MsgCronListFooter: {
		LangEnglish:            "`/cron exec <id>` trigger now · `/cron del <id>` remove · `/cron enable/disable <id>` toggle · `/cron mute/unmute <id>` mute",
		LangChinese:            "`/cron exec <id>` 立即触发 · `/cron del <id>` 删除 · `/cron enable/disable <id>` 启停 · `/cron mute/unmute <id>` 静音",
		LangTraditionalChinese: "`/cron exec <id>` 立即觸發 · `/cron del <id>` 刪除 · `/cron enable/disable <id>` 啟停 · `/cron mute/unmute <id>` 靜音",
		LangJapanese:           "`/cron exec <id>` 今すぐ実行 · `/cron del <id>` 削除 · `/cron enable/disable <id>` 切替 · `/cron mute/unmute <id>` ミュート",
		LangSpanish:            "`/cron exec <id>` ejecutar ahora · `/cron del <id>` eliminar · `/cron enable/disable <id>` activar/desactivar · `/cron mute/unmute <id>` silenciar",
	},
	MsgCronExecUsage: {
		LangEnglish:            "Usage: /cron exec <id>",
		LangChinese:            "用法：/cron exec <id>",
		LangTraditionalChinese: "用法：/cron exec <id>",
		LangJapanese:           "使い方: /cron exec <id>",
		LangSpanish:            "Uso: /cron exec <id>",
	},
	MsgCronTriggered: {
		LangEnglish:            "▶️ Cron job `%s` triggered.",
		LangChinese:            "▶️ 定时任务 `%s` 已触发。",
		LangTraditionalChinese: "▶️ 定時任務 `%s` 已觸發。",
		LangJapanese:           "▶️ スケジュールタスク `%s` を実行しました。",
		LangSpanish:            "▶️ Tarea programada `%s` ejecutada.",
	},
	MsgCronProjectUnavailable: {
		LangEnglish:            "❌ This cron job cannot be triggered because its project is no longer available.",
		LangChinese:            "❌ 该定时任务关联的项目已不可用，无法触发。",
		LangTraditionalChinese: "❌ 該定時任務關聯的專案已不可用，無法觸發。",
		LangJapanese:           "❌ このスケジュールタスクは、関連するプロジェクトが利用できないため実行できません。",
		LangSpanish:            "❌ Esta tarea programada no puede ejecutarse porque su proyecto ya no está disponible.",
	},
	MsgCronDelUsage: {
		LangEnglish:            "Usage: /cron del <id>",
		LangChinese:            "用法：/cron del <id>",
		LangTraditionalChinese: "用法：/cron del <id>",
		LangJapanese:           "使い方: /cron del <id>",
		LangSpanish:            "Uso: /cron del <id>",
	},
	MsgCronDeleted: {
		LangEnglish:            "✅ Cron job `%s` deleted.",
		LangChinese:            "✅ 定时任务 `%s` 已删除。",
		LangTraditionalChinese: "✅ 定時任務 `%s` 已刪除。",
		LangJapanese:           "✅ スケジュールタスク `%s` を削除しました。",
		LangSpanish:            "✅ Tarea programada `%s` eliminada.",
	},
	MsgCronNotFound: {
		LangEnglish:            "❌ Cron job `%s` not found.",
		LangChinese:            "❌ 定时任务 `%s` 未找到。",
		LangTraditionalChinese: "❌ 定時任務 `%s` 未找到。",
		LangJapanese:           "❌ スケジュールタスク `%s` が見つかりません。",
		LangSpanish:            "❌ Tarea programada `%s` no encontrada.",
	},
	MsgCronEnabled: {
		LangEnglish:            "✅ Cron job `%s` enabled.",
		LangChinese:            "✅ 定时任务 `%s` 已启用。",
		LangTraditionalChinese: "✅ 定時任務 `%s` 已啟用。",
		LangJapanese:           "✅ スケジュールタスク `%s` を有効にしました。",
		LangSpanish:            "✅ Tarea programada `%s` habilitada.",
	},
	MsgCronDisabled: {
		LangEnglish:            "⏸ Cron job `%s` disabled.",
		LangChinese:            "⏸ 定时任务 `%s` 已暂停。",
		LangTraditionalChinese: "⏸ 定時任務 `%s` 已暫停。",
		LangJapanese:           "⏸ スケジュールタスク `%s` を無効にしました。",
		LangSpanish:            "⏸ Tarea programada `%s` deshabilitada.",
	},
	MsgCronMuted: {
		LangEnglish:            "🔇 Cron job `%s` muted (all messages suppressed).",
		LangChinese:            "🔇 定时任务 `%s` 已静音（所有消息均不发送）。",
		LangTraditionalChinese: "🔇 定時任務 `%s` 已靜音（所有訊息均不發送）。",
		LangJapanese:           "🔇 スケジュールタスク `%s` をミュートしました（全メッセージ抑制）。",
		LangSpanish:            "🔇 Tarea programada `%s` silenciada (todos los mensajes suprimidos).",
	},
	MsgCronUnmuted: {
		LangEnglish:            "🔔 Cron job `%s` unmuted.",
		LangChinese:            "🔔 定时任务 `%s` 已取消静音。",
		LangTraditionalChinese: "🔔 定時任務 `%s` 已取消靜音。",
		LangJapanese:           "🔔 スケジュールタスク `%s` のミュートを解除しました。",
		LangSpanish:            "🔔 Tarea programada `%s` reactivada.",
	},
	MsgCronCardHint: {
		LangEnglish:            "💡 `/cron add` · `/cron exec <id>` · `/cron del <id>` · `/cron enable/disable <id>` · `/cron mute/unmute <id>`",
		LangChinese:            "💡 `/cron add` 添加 · `/cron exec <id>` 触发 · `/cron del <id>` 删除 · `/cron enable/disable <id>` 启停 · `/cron mute/unmute <id>` 静音",
		LangTraditionalChinese: "💡 `/cron add` 新增 · `/cron exec <id>` 觸發 · `/cron del <id>` 刪除 · `/cron enable/disable <id>` 啟停 · `/cron mute/unmute <id>` 靜音",
		LangJapanese:           "💡 `/cron add` 追加 · `/cron exec <id>` 実行 · `/cron del <id>` 削除 · `/cron enable/disable <id>` 切替 · `/cron mute/unmute <id>` ミュート",
		LangSpanish:            "💡 `/cron add` · `/cron exec <id>` · `/cron del <id>` · `/cron enable/disable <id>` · `/cron mute/unmute <id>`",
	},
	MsgCronBtnEnable: {
		LangEnglish:            "Enable",
		LangChinese:            "启用",
		LangTraditionalChinese: "啟用",
		LangJapanese:           "有効",
		LangSpanish:            "Activar",
	},
	MsgCronBtnDisable: {
		LangEnglish:            "Disable",
		LangChinese:            "暂停",
		LangTraditionalChinese: "暫停",
		LangJapanese:           "無効",
		LangSpanish:            "Desactivar",
	},
	MsgCronBtnMute: {
		LangEnglish:            "Mute",
		LangChinese:            "静音",
		LangTraditionalChinese: "靜音",
		LangJapanese:           "ミュート",
		LangSpanish:            "Silenciar",
	},
	MsgCronBtnUnmute: {
		LangEnglish:            "Unmute",
		LangChinese:            "取消静音",
		LangTraditionalChinese: "取消靜音",
		LangJapanese:           "ミュート解除",
		LangSpanish:            "Reactivar",
	},
	MsgCronBtnDelete: {
		LangEnglish:            "Delete",
		LangChinese:            "删除",
		LangTraditionalChinese: "刪除",
		LangJapanese:           "削除",
		LangSpanish:            "Eliminar",
	},
	MsgCronNextShort: {
		LangEnglish:            "Next",
		LangChinese:            "下次",
		LangTraditionalChinese: "下次",
		LangJapanese:           "次回",
		LangSpanish:            "Prox",
	},
	MsgCronLastShort: {
		LangEnglish:            "Last",
		LangChinese:            "上次",
		LangTraditionalChinese: "上次",
		LangJapanese:           "前回",
		LangSpanish:            "Últ",
	},

	// ── Timer (one-shot) ──────────────────────────────────────

	MsgCardTitleTimer: {
		LangEnglish:            "One-Shot Timer",
		LangChinese:            "一次性定时器",
		LangTraditionalChinese: "一次性定時器",
		LangJapanese:           "ワンショットタイマー",
		LangSpanish:            "Temporizador único",
	},
	MsgTimerNotAvailable: {
		LangEnglish:            "Timer scheduler is not available.",
		LangChinese:            "定时器调度器未启用。",
		LangTraditionalChinese: "定時器調度器未啟用。",
		LangJapanese:           "タイマースケジューラは利用できません。",
		LangSpanish:            "El programador de temporizador no está disponible.",
	},
	MsgTimerUsage: {
		LangEnglish:            "Usage:\n/timer add <delay|time> <prompt>\n/timer addexec <delay|time> <command>\n/timer list\n/timer del <id>\n/timer mute <id> · /timer unmute <id>\n\nDelay: 30m, 2h, 1h30m. Or absolute time: 2026-05-16T09:00\nTime without timezone uses system local time.",
		LangChinese:            "用法：\n/timer add <延迟|时间> <任务描述>\n/timer addexec <延迟|时间> <命令>\n/timer list\n/timer del <id>\n/timer mute <id> · /timer unmute <id>\n\n延迟：30m、2h、1h30m。或绝对时间：2026-05-16T09:00\n不带时区的时间按系统本地时区解析。",
		LangTraditionalChinese: "用法：\n/timer add <延遲|時間> <任務描述>\n/timer addexec <延遲|時間> <命令>\n/timer list\n/timer del <id>\n/timer mute <id> · /timer unmute <id>\n\n延遲：30m、2h、1h30m。或絕對時間：2026-05-16T09:00\n不帶時區的時間按系統本地時區解析。",
		LangJapanese:           "使い方:\n/timer add <遅延|時刻> <タスク内容>\n/timer addexec <遅延|時刻> <コマンド>\n/timer list\n/timer del <id>\n/timer mute <id> · /timer unmute <id>\n\n遅延: 30m, 2h, 1h30m。または絶対時刻: 2026-05-16T09:00\nタイムゾーンなしの時刻はシステムのローカルタイムゾーンで解釈されます。",
		LangSpanish:            "Uso:\n/timer add <retraso|hora> <tarea>\n/timer addexec <retraso|hora> <comando>\n/timer list\n/timer del <id>\n/timer mute <id> · /timer unmute <id>\n\nRetraso: 30m, 2h, 1h30m. O hora absoluta: 2026-05-16T09:00\nHora sin zona horaria usa la hora local del sistema.",
	},
	MsgTimerAddUsage: {
		LangEnglish:            "Usage: /timer add <delay|time> <prompt>\nExamples:\n  /timer add 2h Check PR status\n  /timer add 2026-05-16T09:00 Morning standup reminder\nDelay: 30m, 2h, 1h30m. Time: ISO format (2026-05-16T09:00)\nTime without timezone uses system local time.",
		LangChinese:            "用法：/timer add <延迟|时间> <任务描述>\n示例：\n  /timer add 2h 检查PR状态\n  /timer add 2026-05-16T09:00 早会提醒\n延迟：30m、2h、1h30m。时间：ISO格式（2026-05-16T09:00）\n不带时区的时间按系统本地时区解析。",
		LangTraditionalChinese: "用法：/timer add <延遲|時間> <任務描述>\n範例：\n  /timer add 2h 檢查PR狀態\n  /timer add 2026-05-16T09:00 早會提醒\n延遲：30m、2h、1h30m。時間：ISO格式（2026-05-16T09:00）\n不帶時區的時間按系統本地時區解析。",
		LangJapanese:           "使い方: /timer add <遅延|時刻> <タスク内容>\n例:\n  /timer add 2h PRの状態を確認\n  /timer add 2026-05-16T09:00 朝会リマインダー\n遅延: 30m, 2h, 1h30m。時刻: ISO形式（2026-05-16T09:00）\nタイムゾーンなしの時刻はシステムのローカルタイムゾーンで解釈されます。",
		LangSpanish:            "Uso: /timer add <retraso|hora> <tarea>\nEjemplos:\n  /timer add 2h Verificar estado del PR\n  /timer add 2026-05-16T09:00 Recordatorio de reunión\nRetraso: 30m, 2h, 1h30m. Hora: formato ISO (2026-05-16T09:00)\nHora sin zona horaria usa la hora local del sistema.",
	},
	MsgTimerAdded: {
		LangEnglish:            "⏰ Reminder set (one-shot)\nID: `%s`\nFires in: %s\nPrompt: %s\n(use /timer to view, /cron for recurring tasks)",
		LangChinese:            "⏰ 提醒已设定（一次性）\nID: `%s`\n将在 %s 后触发\n内容: %s\n（用 /timer 查看，周期任务请用 /cron）",
		LangTraditionalChinese: "⏰ 提醒已設定（一次性）\nID: `%s`\n將在 %s 後觸發\n內容: %s\n（用 /timer 查看，週期任務請用 /cron）",
		LangJapanese:           "⏰ リマインダーを設定しました（ワンショット）\nID: `%s`\n%s 後に実行\n内容: %s\n（/timer で確認、繰り返しは /cron）",
		LangSpanish:            "⏰ Recordatorio creado (único)\nID: `%s`\nSe ejecuta en: %s\nContenido: %s\n(use /timer para verlos, /cron para tareas recurrentes)",
	},
	MsgTimerAddedExec: {
		LangEnglish:            "⏰ Shell reminder set (one-shot)\nID: `%s`\nFires in: %s\nCommand: `%s`\n(use /timer to view, /cron for recurring tasks)",
		LangChinese:            "⏰ Shell 提醒已设定（一次性）\nID: `%s`\n将在 %s 后触发\n命令: `%s`\n（用 /timer 查看，周期任务请用 /cron）",
		LangTraditionalChinese: "⏰ Shell 提醒已設定（一次性）\nID: `%s`\n將在 %s 後觸發\n命令: `%s`\n（用 /timer 查看，週期任務請用 /cron）",
		LangJapanese:           "⏰ Shell リマインダーを設定しました（ワンショット）\nID: `%s`\n%s 後に実行\nコマンド: `%s`\n（/timer で確認、繰り返しは /cron）",
		LangSpanish:            "⏰ Recordatorio shell creado (único)\nID: `%s`\nSe ejecuta en: %s\nComando: `%s`\n(use /timer para verlos, /cron para tareas recurrentes)",
	},
	MsgTimerAddExecUsage: {
		LangEnglish:            "Usage: /timer addexec <delay> <shell command>\nExample: /timer addexec 30m df -h",
		LangChinese:            "用法：/timer addexec <延迟> <shell 命令>\n示例：/timer addexec 30m df -h",
		LangTraditionalChinese: "用法：/timer addexec <延遲> <shell 命令>\n範例：/timer addexec 30m df -h",
		LangJapanese:           "使い方: /timer addexec <遅延> <シェルコマンド>\n例: /timer addexec 30m df -h",
		LangSpanish:            "Uso: /timer addexec <retraso> <comando shell>\nEjemplo: /timer addexec 30m df -h",
	},
	MsgTimerEmpty: {
		LangEnglish:            "No pending reminders.\n(For recurring tasks, use /cron)",
		LangChinese:            "暂无待执行的提醒。\n（周期任务请用 /cron 查看）",
		LangTraditionalChinese: "暫無待執行的提醒。\n（週期任務請用 /cron 查看）",
		LangJapanese:           "保留中のリマインダーはありません。\n（繰り返しタスクは /cron をご利用ください）",
		LangSpanish:            "No hay recordatorios pendientes.\n(Para tareas recurrentes use /cron)",
	},
	MsgTimerListTitle: {
		LangEnglish:            "⏰ Pending Timers (%d)",
		LangChinese:            "⏰ 待执行定时器 (%d)",
		LangTraditionalChinese: "⏰ 待執行定時器 (%d)",
		LangJapanese:           "⏰ 保留中のタイマー (%d)",
		LangSpanish:            "⏰ Temporizadores pendientes (%d)",
	},
	MsgTimerListFooter: {
		LangEnglish:            "`/timer del <id>` remove · `/timer mute/unmute <id>` mute",
		LangChinese:            "`/timer del <id>` 删除 · `/timer mute/unmute <id>` 静音",
		LangTraditionalChinese: "`/timer del <id>` 刪除 · `/timer mute/unmute <id>` 靜音",
		LangJapanese:           "`/timer del <id>` 削除 · `/timer mute/unmute <id>` ミュート",
		LangSpanish:            "`/timer del <id>` eliminar · `/timer mute/unmute <id>` silenciar",
	},
	MsgTimerDelUsage: {
		LangEnglish:            "Usage: /timer del <id>",
		LangChinese:            "用法：/timer del <id>",
		LangTraditionalChinese: "用法：/timer del <id>",
		LangJapanese:           "使い方: /timer del <id>",
		LangSpanish:            "Uso: /timer del <id>",
	},
	MsgTimerMuteUsage: {
		LangEnglish:            "Usage: /timer mute <id> · /timer unmute <id>",
		LangChinese:            "用法：/timer mute <id> · /timer unmute <id>",
		LangTraditionalChinese: "用法：/timer mute <id> · /timer unmute <id>",
		LangJapanese:           "使い方: /timer mute <id> · /timer unmute <id>",
		LangSpanish:            "Uso: /timer mute <id> · /timer unmute <id>",
	},
	MsgTimerDeleted: {
		LangEnglish:            "✅ Timer `%s` cancelled.",
		LangChinese:            "✅ 定时器 `%s` 已取消。",
		LangTraditionalChinese: "✅ 定時器 `%s` 已取消。",
		LangJapanese:           "✅ タイマー `%s` をキャンセルしました。",
		LangSpanish:            "✅ Temporizador `%s` cancelado.",
	},
	MsgTimerNotFound: {
		LangEnglish:            "❌ Timer `%s` not found.",
		LangChinese:            "❌ 定时器 `%s` 未找到。",
		LangTraditionalChinese: "❌ 定時器 `%s` 未找到。",
		LangJapanese:           "❌ タイマー `%s` が見つかりません。",
		LangSpanish:            "❌ Temporizador `%s` no encontrado.",
	},
	MsgTimerMuted: {
		LangEnglish:            "🔇 Timer `%s` muted.",
		LangChinese:            "🔇 定时器 `%s` 已静音。",
		LangTraditionalChinese: "🔇 定時器 `%s` 已靜音。",
		LangJapanese:           "🔇 タイマー `%s` をミュートしました。",
		LangSpanish:            "🔇 Temporizador `%s` silenciado.",
	},
	MsgTimerUnmuted: {
		LangEnglish:            "🔔 Timer `%s` unmuted.",
		LangChinese:            "🔔 定时器 `%s` 已取消静音。",
		LangTraditionalChinese: "🔔 定時器 `%s` 已取消靜音。",
		LangJapanese:           "🔔 タイマー `%s` のミュートを解除しました。",
		LangSpanish:            "🔔 Temporizador `%s` reactivado.",
	},
	MsgTimerCardHint: {
		LangEnglish:            "💡 `/timer add <delay> <prompt>` · `/timer del <id>` · `/timer mute/unmute <id>`",
		LangChinese:            "💡 `/timer add <延迟> <内容>` 添加 · `/timer del <id>` 删除 · `/timer mute/unmute <id>` 静音",
		LangTraditionalChinese: "💡 `/timer add <延遲> <內容>` 新增 · `/timer del <id>` 刪除 · `/timer mute/unmute <id>` 靜音",
		LangJapanese:           "💡 `/timer add <遅延> <内容>` 追加 · `/timer del <id>` 削除 · `/timer mute/unmute <id>` ミュート",
		LangSpanish:            "💡 `/timer add <retraso> <tarea>` · `/timer del <id>` · `/timer mute/unmute <id>`",
	},
	MsgTimerBtnMute: {
		LangEnglish:            "Mute",
		LangChinese:            "静音",
		LangTraditionalChinese: "靜音",
		LangJapanese:           "ミュート",
		LangSpanish:            "Silenciar",
	},
	MsgTimerBtnUnmute: {
		LangEnglish:            "Unmute",
		LangChinese:            "取消静音",
		LangTraditionalChinese: "取消靜音",
		LangJapanese:           "ミュート解除",
		LangSpanish:            "Reactivar",
	},
	MsgTimerBtnDelete: {
		LangEnglish:            "Cancel Timer",
		LangChinese:            "取消定时器",
		LangTraditionalChinese: "取消定時器",
		LangJapanese:           "タイマーをキャンセル",
		LangSpanish:            "Cancelar temporizador",
	},
	MsgTimerIDLabel: {
		LangEnglish: "ID: %s\n", LangChinese: "ID：%s\n", LangTraditionalChinese: "ID：%s\n",
		LangJapanese: "ID: %s\n", LangSpanish: "ID: %s\n",
	},
	MsgTimerScheduledLabel: {
		LangEnglish:            "Scheduled: %s (%s remaining)\n",
		LangChinese:            "计划: %s（剩余 %s）\n",
		LangTraditionalChinese: "計劃: %s（剩餘 %s）\n",
		LangJapanese:           "予定: %s（残り %s）\n",
		LangSpanish:            "Programado: %s (%s restante)\n",
	},
	MsgTimerFailedSuffix: {
		LangEnglish: " (failed: %s)", LangChinese: "（失败：%s）", LangTraditionalChinese: "（失敗：%s）",
		LangJapanese: "（失敗: %s）", LangSpanish: " (falló: %s)",
	},

	MsgStatusTitle: {
		LangEnglish: "cc-connect Status\n\n" +
			"Project: %s\n" +
			"Agent: %s\n" +
			"Work Dir: %s\n" +
			"Platforms: %s\n" +
			"Uptime: %s\n" +
			"Language: %s\n" +
			"%s" + "%s" + "%s" + "%s" + "%s" + "%s",
		LangChinese: "cc-connect 状态\n\n" +
			"项目: %s\n" +
			"Agent: %s\n" +
			"工作目录: %s\n" +
			"平台: %s\n" +
			"运行时间: %s\n" +
			"语言: %s\n" +
			"%s" + "%s" + "%s" + "%s" + "%s" + "%s",
		LangTraditionalChinese: "cc-connect 狀態\n\n" +
			"項目: %s\n" +
			"Agent: %s\n" +
			"工作目錄: %s\n" +
			"平台: %s\n" +
			"運行時間: %s\n" +
			"語言: %s\n" +
			"%s" + "%s" + "%s" + "%s" + "%s" + "%s",
		LangJapanese: "cc-connect ステータス\n\n" +
			"プロジェクト: %s\n" +
			"エージェント: %s\n" +
			"作業ディレクトリ: %s\n" +
			"プラットフォーム: %s\n" +
			"稼働時間: %s\n" +
			"言語: %s\n" +
			"%s" + "%s" + "%s" + "%s" + "%s" + "%s",
		LangSpanish: "Estado de cc-connect\n\n" +
			"Proyecto: %s\n" +
			"Agente: %s\n" +
			"Directorio: %s\n" +
			"Plataformas: %s\n" +
			"Tiempo activo: %s\n" +
			"Idioma: %s\n" +
			"%s" + "%s" + "%s" + "%s" + "%s" + "%s",
	},
	MsgReplyFooterRemaining: {
		LangEnglish:            "%d%% left",
		LangChinese:            "剩余 %d%%",
		LangTraditionalChinese: "剩餘 %d%%",
		LangJapanese:           "残り %d%%",
		LangSpanish:            "%d%% restante",
	},
	MsgModelRefreshButton: {
		LangEnglish:            "Refresh list",
		LangChinese:            "刷新列表",
		LangTraditionalChinese: "重新整理列表",
		LangJapanese:           "一覧を更新",
		LangSpanish:            "Actualizar lista",
	},
	MsgModelRefreshUnsupported: {
		LangEnglish:            "No read-only model catalog is available for this agent or provider configuration.",
		LangChinese:            "当前 Agent 或供应商配置没有可用的只读模型目录。",
		LangTraditionalChinese: "目前 Agent 或供應商設定沒有可用的唯讀模型目錄。",
		LangJapanese:           "現在のエージェントまたはプロバイダー設定に参照可能なモデル一覧がありません。",
		LangSpanish:            "No hay un catálogo de solo lectura para esta configuración de agente o proveedor.",
	},
	MsgModelRefreshCLI: {
		LangEnglish:            "The agent CLI could not list models. Check its version and authentication.",
		LangChinese:            "Agent CLI 没有返回模型列表，请检查 CLI 版本和登录状态。",
		LangTraditionalChinese: "Agent CLI 沒有傳回模型清單，請檢查 CLI 版本和登入狀態。",
		LangJapanese:           "CLI がモデル一覧を取得できませんでした。バージョンと認証を確認してください。",
		LangSpanish:            "La CLI no pudo listar los modelos. Verifica su versión y autenticación.",
	},
	MsgModelRefreshBusy: {
		LangEnglish:            "A model refresh is already in progress.",
		LangChinese:            "正在刷新模型列表，请稍候。",
		LangTraditionalChinese: "正在重新整理模型列表，請稍候。",
		LangJapanese:           "モデル一覧を更新中です。",
		LangSpanish:            "La lista de modelos ya se está actualizando.",
	},
	MsgModelRefreshFailed: {
		LangEnglish:            "Refresh failed: %s. The previous list was kept.",
		LangChinese:            "刷新失败：%s。已保留原有列表。",
		LangTraditionalChinese: "重新整理失敗：%s。已保留原有列表。",
		LangJapanese:           "更新に失敗しました: %s。以前の一覧を保持しました。",
		LangSpanish:            "Error al actualizar: %s. Se conservó la lista anterior.",
	},
	MsgModelRefreshDone: {
		LangEnglish:            "Fetched and saved %d models. The selected model is unchanged.",
		LangChinese:            "已拉取并保存 %d 个模型，当前选择的模型保持不变。",
		LangTraditionalChinese: "已取得並儲存 %d 個模型，目前選擇的模型保持不變。",
		LangJapanese:           "%d 件のモデルを取得・保存しました。選択中のモデルは変更されません。",
		LangSpanish:            "Se obtuvieron y guardaron %d modelos. El modelo seleccionado no cambió.",
	},
	MsgModelRefreshHTTP: {
		LangEnglish:            "Provider returned HTTP %d; check the endpoint, credentials and model-list permission",
		LangChinese:            "服务商返回 HTTP %d，请检查地址、凭据和模型列表权限",
		LangTraditionalChinese: "服務商回傳 HTTP %d，請檢查位址、憑證與模型列表權限",
		LangJapanese:           "プロバイダーが HTTP %d を返しました。URL・認証・一覧取得権限を確認してください",
		LangSpanish:            "El proveedor devolvió HTTP %d; revisa la URL, las credenciales y los permisos",
	},
	MsgModelRefreshEmpty: {
		LangEnglish:            "The provider returned no models",
		LangChinese:            "服务商未返回可用模型",
		LangTraditionalChinese: "服務商未回傳可用模型",
		LangJapanese:           "プロバイダーからモデルが返されませんでした",
		LangSpanish:            "El proveedor no devolvió modelos",
	},
	MsgModelRefreshProviderChanged: {
		LangEnglish:            "The provider changed during refresh; retry with the current provider",
		LangChinese:            "刷新期间服务商已切换，请重新刷新",
		LangTraditionalChinese: "重新整理期間服務商已切換，請重試",
		LangJapanese:           "更新中にプロバイダーが変更されました。再試行してください",
		LangSpanish:            "El proveedor cambió durante la actualización; inténtalo de nuevo",
	},
	MsgModelRefreshSave: {
		LangEnglish:            "Could not save the model list",
		LangChinese:            "无法保存模型列表",
		LangTraditionalChinese: "無法儲存模型列表",
		LangJapanese:           "モデル一覧を保存できませんでした",
		LangSpanish:            "No se pudo guardar la lista de modelos",
	},
	MsgModelRefreshTimeout: {
		LangEnglish:            "The request timed out or was cancelled",
		LangChinese:            "请求超时或已取消",
		LangTraditionalChinese: "請求逾時或已取消",
		LangJapanese:           "リクエストがタイムアウトまたはキャンセルされました",
		LangSpanish:            "La solicitud agotó el tiempo o se canceló",
	},
	MsgModelRefreshInvalidResponse: {
		LangEnglish:            "The provider returned an invalid or oversized model list",
		LangChinese:            "服务商返回的模型列表格式无效或过大",
		LangTraditionalChinese: "服務商回傳的模型列表格式無效或過大",
		LangJapanese:           "モデル一覧の形式が無効かサイズが大きすぎます",
		LangSpanish:            "La lista recibida no es válida o es demasiado grande",
	},
	MsgModelRefreshInvalidEndpoint: {
		LangEnglish:            "The provider URL is invalid",
		LangChinese:            "服务商地址无效",
		LangTraditionalChinese: "服務商位址無效",
		LangJapanese:           "プロバイダーの URL が無効です",
		LangSpanish:            "La URL del proveedor no es válida",
	},
	MsgModelRefreshNetwork: {
		LangEnglish:            "Could not reach the model-list API",
		LangChinese:            "无法连接模型列表接口",
		LangTraditionalChinese: "無法連線至模型列表介面",
		LangJapanese:           "モデル一覧 API に接続できません",
		LangSpanish:            "No se pudo conectar con la API de modelos",
	},
	MsgModelRefreshUpdated: {
		LangEnglish:            "Provider list last refreshed: %s",
		LangChinese:            "服务商列表刷新时间：%s",
		LangTraditionalChinese: "服務商列表更新時間：%s",
		LangJapanese:           "一覧の最終更新: %s",
		LangSpanish:            "Última actualización del proveedor: %s",
	},
	MsgModelRefreshUsage: {
		LangEnglish:            "Use /model refresh to fetch the provider list now.",
		LangChinese:            "发送 /model refresh 可立即拉取服务商模型列表。",
		LangTraditionalChinese: "傳送 /model refresh 可立即取得服務商模型列表。",
		LangJapanese:           "/model refresh で一覧を取得できます。",
		LangSpanish:            "Usa /model refresh para obtener la lista del proveedor.",
	},
	MsgModelCurrent: {
		LangEnglish:            "Current model: %s",
		LangChinese:            "当前模型: %s",
		LangTraditionalChinese: "當前模型: %s",
		LangJapanese:           "現在のモデル: %s",
		LangSpanish:            "Modelo actual: %s",
	},
	MsgModelChanged: {
		LangEnglish:            "Model switched to `%s`. This session and all future sessions will use it.",
		LangChinese:            "模型已切换为 `%s`，当前会话与后续会话均使用此模型。",
		LangTraditionalChinese: "模型已切換為 `%s`，當前會話與後續會話均使用此模型。",
		LangJapanese:           "モデルを `%s` に切り替えました。このセッションと今後のセッションで使用されます。",
		LangSpanish:            "Modelo cambiado a `%s`. Esta sesión y las futuras usarán este modelo.",
	},
	MsgModelChangeQueued: {
		LangEnglish:            "Model switched to `%s`. A reply is still in progress; the new model takes effect once it finishes.",
		LangChinese:            "模型已切换为 `%s`。当前回复仍在进行中，新模型将在其完成后生效。",
		LangTraditionalChinese: "模型已切換為 `%s`。目前回覆仍在進行中，新模型將在其完成後生效。",
		LangJapanese:           "モデルを `%s` に切り替えました。現在の応答が進行中のため、完了後に新しいモデルが適用されます。",
		LangSpanish:            "Modelo cambiado a `%s`. Hay una respuesta en curso; el nuevo modelo se aplicará cuando termine.",
	},
	MsgModelChangeFailed: {
		LangEnglish:            "❌ Failed to change model: %v",
		LangChinese:            "❌ 切换模型失败: %v",
		LangTraditionalChinese: "❌ 切換模型失敗: %v",
		LangJapanese:           "❌ モデルの切り替えに失敗しました: %v",
		LangSpanish:            "❌ Error al cambiar el modelo: %v",
	},
	MsgModelCardSwitching: {
		LangEnglish:            "Switching model to `%s`...",
		LangChinese:            "正在切换模型为 `%s`...",
		LangTraditionalChinese: "正在切換模型為 `%s`...",
		LangJapanese:           "モデルを `%s` に切り替えています...",
		LangSpanish:            "Cambiando el modelo a `%s`...",
	},
	MsgModelCardSwitched: {
		LangEnglish:            "Model switched to `%s`.",
		LangChinese:            "模型已切换为 `%s`。",
		LangTraditionalChinese: "模型已切換為 `%s`。",
		LangJapanese:           "モデルを `%s` に切り替えました。",
		LangSpanish:            "Modelo cambiado a `%s`.",
	},
	MsgModelCardSwitchFailed: {
		LangEnglish:            "Failed to switch model: %v",
		LangChinese:            "切换模型失败: %v",
		LangTraditionalChinese: "切換模型失敗: %v",
		LangJapanese:           "モデルの切り替えに失敗しました: %v",
		LangSpanish:            "Error al cambiar el modelo: %v",
	},
	MsgModelNotSupported: {
		LangEnglish:            "This agent does not support model switching.",
		LangChinese:            "当前 Agent 不支持模型切换。",
		LangTraditionalChinese: "當前 Agent 不支援模型切換。",
		LangJapanese:           "このエージェントはモデルの切り替えをサポートしていません。",
		LangSpanish:            "Este agente no soporta el cambio de modelo.",
	},
	MsgCardTitleSpeed:    relayWords("Speed", "速度模式", "速度模式", "速度", "Velocidad"),
	"speed":              relayWords("View/switch generation speed", "查看/切换生成速度", "查看/切換生成速度", "生成速度の表示・切り替え", "Ver/cambiar velocidad"),
	MsgSpeedCurrent:      relayWords("Selected speed: %s", "当前选择的速度：%s", "目前選擇的速度：%s", "選択中の速度: %s", "Velocidad seleccionada: %s"),
	MsgSpeedInherited:    relayWords("inherited from agent configuration", "沿用 Agent 配置", "沿用 Agent 設定", "エージェント設定を継承", "heredada de la configuración del agente"),
	MsgSpeedNextTurn:     relayWords("Speed set to `%s` for the next turn; the conversation is retained.", "速度已设为 `%s`，下一轮生效，继续原会话。", "速度已設為 `%s`，下一輪生效，繼續原會話。", "次のターンから速度を `%s` にします。会話は保持されます。", "Velocidad `%s` para el siguiente turno; se conserva la conversación."),
	MsgSpeedNotSupported: relayWords("This agent does not expose speed controls.", "当前 Agent 未提供速度控制接口。", "目前 Agent 未提供速度控制介面。", "このエージェントは速度設定を提供していません。", "Este agente no ofrece controles de velocidad."),
	MsgSpeedUsage:        relayWords("/speed [standard|fast|ultrafast] · /fast [on|off] · /ultrafast [on|off]", "/speed [standard|fast|ultrafast] · /fast [on|off] · /ultrafast [on|off]", "/speed [standard|fast|ultrafast] · /fast [on|off] · /ultrafast [on|off]", "/speed [standard|fast|ultrafast] · /fast [on|off] · /ultrafast [on|off]", "/speed [standard|fast|ultrafast] · /fast [on|off] · /ultrafast [on|off]"),
	MsgSpeedHint:         relayWords("Availability depends on the model, provider and plan. Faster tiers may use more allowance or credits.", "可用性取决于模型、Provider 和套餐；加速档位可能消耗更多额度。", "可用性取決於模型、Provider 和方案；加速檔位可能消耗更多額度。", "利用可否はモデル・プロバイダー・プランによります。高速設定は使用量が増える場合があります。", "La disponibilidad depende del modelo, proveedor y plan. Las velocidades mayores pueden consumir más créditos."),
	MsgSpeedSelect:       relayWords("Choose speed", "选择速度", "選擇速度", "速度を選択", "Elegir velocidad"),
	MsgReasoningCurrent: {
		LangEnglish:            "Current reasoning effort: %s",
		LangChinese:            "当前推理强度: %s",
		LangTraditionalChinese: "當前推理強度: %s",
		LangJapanese:           "現在の推論強度: %s",
		LangSpanish:            "Esfuerzo de razonamiento actual: %s",
	},
	MsgReasoningChanged: {
		LangEnglish:            "Reasoning effort switched to `%s`. New sessions will use this setting.",
		LangChinese:            "推理强度已切换为 `%s`，新会话将使用此设置。",
		LangTraditionalChinese: "推理強度已切換為 `%s`，新會話將使用此設定。",
		LangJapanese:           "推論強度を `%s` に切り替えました。新しいセッションで使用されます。",
		LangSpanish:            "Esfuerzo de razonamiento cambiado a `%s`. Las nuevas sesiones usarán esta configuración.",
	},
	MsgReasoningNextTurn: {
		LangEnglish:            "Reasoning effort set to `%s` for the next turn. The current turn and conversation are unchanged.",
		LangChinese:            "推理强度已设为 `%s`，下一轮生效，不影响当前回复或会话。",
		LangTraditionalChinese: "推理強度已設為 `%s`，下一輪生效，不影響目前回覆或會話。",
		LangJapanese:           "推論強度を `%s` に設定しました。次のターンから適用され、現在の応答と会話は変わりません。",
		LangSpanish:            "Esfuerzo de razonamiento fijado en `%s` para el próximo turno. El turno actual y la conversación no cambian.",
	},
	MsgReasoningSessionKept: {
		LangEnglish:            "Reasoning effort switched to `%s`. This session and future sessions will use it.",
		LangChinese:            "推理强度已切换为 `%s`，当前会话与后续会话均使用此设置。",
		LangTraditionalChinese: "推理強度已切換為 `%s`，目前會話與後續會話均使用此設定。",
		LangJapanese:           "推論強度を `%s` に切り替えました。このセッションと今後のセッションで使用されます。",
		LangSpanish:            "Esfuerzo de razonamiento cambiado a `%s`. Esta sesión y las futuras usarán esta configuración.",
	},
	MsgReasoningChangeQueued: {
		LangEnglish:            "Reasoning effort switched to `%s`. A reply is still in progress; the new setting takes effect once it finishes.",
		LangChinese:            "推理强度已切换为 `%s`。当前回复仍在进行中，新设置将在其完成后生效。",
		LangTraditionalChinese: "推理強度已切換為 `%s`。目前回覆仍在進行中，新設定將在其完成後生效。",
		LangJapanese:           "推論強度を `%s` に切り替えました。現在の応答が進行中のため、完了後に新しい設定が適用されます。",
		LangSpanish:            "Esfuerzo de razonamiento cambiado a `%s`. Hay una respuesta en curso; la nueva configuración se aplicará cuando termine.",
	},
	MsgReasoningDiscoveryFailed: {
		LangEnglish:            "Could not verify reasoning levels for the active model. The previous setting is unchanged.",
		LangChinese:            "无法确认当前模型支持的推理强度，原设置未改变。",
		LangTraditionalChinese: "無法確認目前模型支援的推理強度，原設定未改變。",
		LangJapanese:           "現在のモデルの推論強度を確認できませんでした。設定は変更されていません。",
		LangSpanish:            "No se pudieron verificar los niveles del modelo activo. La configuración anterior no cambia.",
	},
	MsgReasoningFixedModel: {
		LangEnglish:            "The active model does not offer adjustable reasoning levels.",
		LangChinese:            "当前模型的推理强度不可调整。",
		LangTraditionalChinese: "目前模型的推理強度不可調整。",
		LangJapanese:           "現在のモデルでは推論強度を調整できません。",
		LangSpanish:            "El modelo activo no permite ajustar el esfuerzo de razonamiento.",
	},
	MsgAgentPreferencesSaveFailed: {
		LangEnglish:            "Could not save the setting. The previous state is unchanged; check the service logs.",
		LangChinese:            "设置保存失败，原状态未改变，请检查服务日志。",
		LangTraditionalChinese: "設定儲存失敗，原狀態未改變，請檢查服務日誌。",
		LangJapanese:           "保存に失敗しました。元の設定は変更されていません。サービスログを確認してください。",
		LangSpanish:            "No se pudo guardar. El estado anterior no ha cambiado; consulta los registros del servicio.",
	},
	MsgReasoningNotSupported: {
		LangEnglish:            "This agent does not support reasoning effort switching.",
		LangChinese:            "当前 Agent 不支持推理强度切换。",
		LangTraditionalChinese: "當前 Agent 不支援推理強度切換。",
		LangJapanese:           "このエージェントは推論強度の切り替えをサポートしていません。",
		LangSpanish:            "Este agente no soporta el cambio de esfuerzo de razonamiento.",
	},
	MsgMemoryNotSupported: {
		LangEnglish:            "This agent does not support memory files.",
		LangChinese:            "当前 Agent 不支持记忆文件。",
		LangTraditionalChinese: "當前 Agent 不支援記憶檔案。",
		LangJapanese:           "このエージェントはメモリファイルをサポートしていません。",
		LangSpanish:            "Este agente no soporta archivos de memoria.",
	},
	MsgMemoryShowProject: {
		LangEnglish:            "📝 **Project Memory** (`%s`)\n\n%s",
		LangChinese:            "📝 **项目记忆** (`%s`)\n\n%s",
		LangTraditionalChinese: "📝 **項目記憶** (`%s`)\n\n%s",
		LangJapanese:           "📝 **プロジェクトメモリ** (`%s`)\n\n%s",
		LangSpanish:            "📝 **Memoria del proyecto** (`%s`)\n\n%s",
	},
	MsgMemoryShowGlobal: {
		LangEnglish:            "📝 **Global Memory** (`%s`)\n\n%s",
		LangChinese:            "📝 **全局记忆** (`%s`)\n\n%s",
		LangTraditionalChinese: "📝 **全域記憶** (`%s`)\n\n%s",
		LangJapanese:           "📝 **グローバルメモリ** (`%s`)\n\n%s",
		LangSpanish:            "📝 **Memoria global** (`%s`)\n\n%s",
	},
	MsgMemoryEmpty: {
		LangEnglish:            "📝 `%s`\n\n(empty — no content yet)",
		LangChinese:            "📝 `%s`\n\n（空 — 尚无内容）",
		LangTraditionalChinese: "📝 `%s`\n\n（空 — 尚無內容）",
		LangJapanese:           "📝 `%s`\n\n（空 — まだ内容がありません）",
		LangSpanish:            "📝 `%s`\n\n(vacío — aún sin contenido)",
	},
	MsgMemoryAdded: {
		LangEnglish:            "✅ Added to `%s`",
		LangChinese:            "✅ 已追加到 `%s`",
		LangTraditionalChinese: "✅ 已追加到 `%s`",
		LangJapanese:           "✅ `%s` に追加しました",
		LangSpanish:            "✅ Agregado a `%s`",
	},
	MsgMemoryAddFailed: {
		LangEnglish:            "❌ Failed to write memory file: %v",
		LangChinese:            "❌ 写入记忆文件失败: %v",
		LangTraditionalChinese: "❌ 寫入記憶檔案失敗: %v",
		LangJapanese:           "❌ メモリファイルの書き込みに失敗しました: %v",
		LangSpanish:            "❌ Error al escribir archivo de memoria: %v",
	},
	MsgUsageNotSupported: {
		LangEnglish:            "Current agent does not support `/usage`.",
		LangChinese:            "当前 Agent 不支持 `/usage`。",
		LangTraditionalChinese: "目前 Agent 不支援 `/usage`。",
		LangJapanese:           "現在のエージェントは `/usage` をサポートしていません。",
		LangSpanish:            "El agente actual no admite `/usage`.",
	},
	MsgUsageFetchFailed: {
		LangEnglish:            "Failed to fetch usage: %v",
		LangChinese:            "获取 usage 失败：%v",
		LangTraditionalChinese: "取得 usage 失敗：%v",
		LangJapanese:           "usage の取得に失敗しました: %v",
		LangSpanish:            "No se pudo obtener usage: %v",
	},
	MsgMemoryAddUsage: {
		LangEnglish: "Usage:\n" +
			"`/memory` — show project memory\n" +
			"`/memory add <text>` — add to project memory\n" +
			"`/memory global` — show global memory\n" +
			"`/memory global add <text>` — add to global memory",
		LangChinese: "用法：\n" +
			"`/memory` — 查看项目记忆\n" +
			"`/memory add <文本>` — 追加到项目记忆\n" +
			"`/memory global` — 查看全局记忆\n" +
			"`/memory global add <文本>` — 追加到全局记忆",
		LangTraditionalChinese: "用法：\n" +
			"`/memory` — 查看項目記憶\n" +
			"`/memory add <文字>` — 追加到項目記憶\n" +
			"`/memory global` — 查看全域記憶\n" +
			"`/memory global add <文字>` — 追加到全域記憶",
		LangJapanese: "使い方:\n" +
			"`/memory` — プロジェクトメモリを表示\n" +
			"`/memory add <テキスト>` — プロジェクトメモリに追加\n" +
			"`/memory global` — グローバルメモリを表示\n" +
			"`/memory global add <テキスト>` — グローバルメモリに追加",
		LangSpanish: "Uso:\n" +
			"`/memory` — ver memoria del proyecto\n" +
			"`/memory add <texto>` — agregar a memoria del proyecto\n" +
			"`/memory global` — ver memoria global\n" +
			"`/memory global add <texto>` — agregar a memoria global",
	},
	MsgCompressUsage:   relayWords("Send /compact or /compress by itself to compress context.", "请单独发送 /compact 或 /compress 来压缩上下文。", "請單獨傳送 /compact 或 /compress 以壓縮上下文。", "コンテキストを圧縮するには /compact または /compress のみを送信してください。", "Envía solo /compact o /compress para comprimir el contexto."),
	MsgCompressFailed:  relayWords("Context compression was not confirmed. The original thread was retained.", "未能确认上下文压缩完成。已保留原会话。", "無法確認上下文壓縮完成。已保留原會話。", "圧縮の完了を確認できませんでした。元の会話を保持しました。", "No se pudo confirmar la compresión. Se conservó la conversación original."),
	MsgCompressTimeout: relayWords("Context compression timed out. The original thread was retained.", "等待上下文压缩超时。已保留原会话。", "等待上下文壓縮逾時。已保留原會話。", "圧縮がタイムアウトしました。元の会話を保持しました。", "Se agotó el tiempo de compresión. Se conservó la conversación original."),
	MsgCompressBusy:    relayWords("Context compression is in progress. Wait for it to finish.", "正在压缩上下文，请等待压缩完成。", "正在壓縮上下文，請等待壓縮完成。", "コンテキストの圧縮が完了するまでお待ちください。", "Se está comprimiendo el contexto. Espera a que termine."),
	MsgCompressNotSupported: {
		LangEnglish:            "This agent does not support context compression.",
		LangChinese:            "当前 Agent 不支持上下文压缩。可以使用 `/new` 开始新会话。",
		LangTraditionalChinese: "當前 Agent 不支援上下文壓縮。可以使用 `/new` 開始新會話。",
		LangJapanese:           "このエージェントはコンテキスト圧縮をサポートしていません。`/new` で新しいセッションを開始できます。",
		LangSpanish:            "Este agente no soporta la compresión de contexto. Puede usar `/new` para iniciar una nueva sesión.",
	},
	MsgCompressing: {
		LangEnglish:            "🗜 Compressing context...",
		LangChinese:            "🗜 正在压缩上下文...",
		LangTraditionalChinese: "🗜 正在壓縮上下文...",
		LangJapanese:           "🗜 コンテキストを圧縮中...",
		LangSpanish:            "🗜 Comprimiendo contexto...",
	},
	MsgCompressNoSession: {
		LangEnglish:            "No active session to compress. Send a message first.",
		LangChinese:            "没有活跃的会话可以压缩。请先发送一条消息。",
		LangTraditionalChinese: "沒有活躍的會話可以壓縮。請先發送一條訊息。",
		LangJapanese:           "圧縮するアクティブなセッションがありません。まずメッセージを送信してください。",
		LangSpanish:            "No hay sesión activa para comprimir. Envíe un mensaje primero.",
	},
	MsgCompressDone: {
		LangEnglish:            "✅ Context compressed.",
		LangChinese:            "✅ 上下文压缩完成。",
		LangTraditionalChinese: "✅ 上下文壓縮完成。",
		LangJapanese:           "✅ コンテキスト圧縮完了。",
		LangSpanish:            "✅ Contexto comprimido.",
	},

	// Inline strings for engine.go commands
	MsgStatusMode: {
		LangEnglish:            "Mode: %s\n",
		LangChinese:            "权限模式: %s\n",
		LangTraditionalChinese: "權限模式: %s\n",
		LangJapanese:           "権限モード: %s\n",
		LangSpanish:            "Modo: %s\n",
	},
	MsgStatusSession: {
		LangEnglish:            "Session: %s (messages: %d)\n",
		LangChinese:            "当前会话: %s (消息: %d)\n",
		LangTraditionalChinese: "當前會話: %s (訊息: %d)\n",
		LangJapanese:           "セッション: %s (メッセージ: %d)\n",
		LangSpanish:            "Sesión: %s (mensajes: %d)\n",
	},
	MsgStatusCron: {
		LangEnglish:            "Cron jobs: %d (enabled: %d)\n",
		LangChinese:            "定时任务: %d (启用: %d)\n",
		LangTraditionalChinese: "定時任務: %d (啟用: %d)\n",
		LangJapanese:           "スケジュールタスク: %d (有効: %d)\n",
		LangSpanish:            "Tareas programadas: %d (habilitadas: %d)\n",
	},
	MsgStatusThinkingMessages: {
		LangEnglish:            "Thinking messages: %s\n",
		LangChinese:            "思考消息: %s\n",
		LangTraditionalChinese: "思考訊息: %s\n",
		LangJapanese:           "思考メッセージ: %s\n",
		LangSpanish:            "Mensajes de razonamiento: %s\n",
	},
	MsgStatusToolMessages: {
		LangEnglish:            "Tool progress: %s\n",
		LangChinese:            "工具进度: %s\n",
		LangTraditionalChinese: "工具進度: %s\n",
		LangJapanese:           "ツール進捗: %s\n",
		LangSpanish:            "Progreso de herramientas: %s\n",
	},
	MsgStatusSessionKey: {
		LangEnglish:            "Session Key: `%s`\n",
		LangChinese:            "会话 Key: `%s`\n",
		LangTraditionalChinese: "會話 Key: `%s`\n",
		LangJapanese:           "セッションキー: `%s`\n",
		LangSpanish:            "Clave de sesión: `%s`\n",
	},
	MsgStatusAgentSID: {
		LangEnglish:            "Agent SID: `%s`\n",
		LangChinese:            "Agent SID: `%s`\n",
		LangTraditionalChinese: "Agent SID: `%s`\n",
		LangJapanese:           "Agent SID: `%s`\n",
		LangSpanish:            "Agent SID: `%s`\n",
	},
	MsgStatusUserID: {
		LangEnglish:            "User ID: `%s`\n",
		LangChinese:            "User ID: `%s`\n",
		LangTraditionalChinese: "User ID: `%s`\n",
		LangJapanese:           "ユーザーID: `%s`\n",
		LangSpanish:            "ID de usuario: `%s`\n",
	},
	MsgEnabledShort: {
		LangEnglish:            "ON",
		LangChinese:            "开启",
		LangTraditionalChinese: "開啟",
		LangJapanese:           "ON",
		LangSpanish:            "Activado",
	},
	MsgDisabledShort: {
		LangEnglish:            "OFF",
		LangChinese:            "关闭",
		LangTraditionalChinese: "關閉",
		LangJapanese:           "OFF",
		LangSpanish:            "Desactivado",
	},
	MsgModelDefault: {
		LangEnglish:            "Current model: (not set, using agent default)\n",
		LangChinese:            "当前模型: (未设置，使用 Agent 默认值)\n",
		LangTraditionalChinese: "當前模型: (未設置，使用 Agent 預設值)\n",
		LangJapanese:           "現在のモデル: (未設定、エージェントのデフォルトを使用)\n",
		LangSpanish:            "Modelo actual: (no configurado, usando predeterminado del agente)\n",
	},
	MsgModelListTitle: {
		LangEnglish:            "Available models:\n",
		LangChinese:            "可用模型:\n",
		LangTraditionalChinese: "可用模型:\n",
		LangJapanese:           "利用可能なモデル:\n",
		LangSpanish:            "Modelos disponibles:\n",
	},
	MsgModelUsage: {
		LangEnglish:            "Usage: `/model switch <number>` or `/model switch <model_name>`",
		LangChinese:            "用法: `/model switch <序号>` 或 `/model switch <模型名>`",
		LangTraditionalChinese: "用法: `/model switch <序號>` 或 `/model switch <模型名>`",
		LangJapanese:           "使い方: `/model switch <番号>` または `/model switch <モデル名>`",
		LangSpanish:            "Uso: `/model switch <número>` o `/model switch <nombre_modelo>`",
	},
	MsgReasoningDefault: {
		LangEnglish:            "Current reasoning effort: (not set, using Codex default)\n",
		LangChinese:            "当前推理强度: (未设置，使用 Codex 默认值)\n",
		LangTraditionalChinese: "當前推理強度: (未設置，使用 Codex 預設值)\n",
		LangJapanese:           "現在の推論強度: (未設定、Codex のデフォルトを使用)\n",
		LangSpanish:            "Esfuerzo de razonamiento actual: (no configurado, usando el valor predeterminado de Codex)\n",
	},
	MsgReasoningListTitle: {
		LangEnglish:            "Available reasoning levels:\n",
		LangChinese:            "可用推理强度:\n",
		LangTraditionalChinese: "可用推理強度:\n",
		LangJapanese:           "利用可能な推論強度:\n",
		LangSpanish:            "Niveles de razonamiento disponibles:\n",
	},
	MsgReasoningUsage: {
		LangEnglish:            "Usage: `/reasoning <number>` or `/reasoning <%s>`",
		LangChinese:            "用法: `/reasoning <序号>` 或 `/reasoning <%s>`",
		LangTraditionalChinese: "用法: `/reasoning <序號>` 或 `/reasoning <%s>`",
		LangJapanese:           "使い方: `/reasoning <番号>` または `/reasoning <%s>`",
		LangSpanish:            "Uso: `/reasoning <número>` o `/reasoning <%s>`",
	},
	MsgModeUsage: {
		LangEnglish:            "\nUse `/mode <name>` to switch.\nAvailable: %s",
		LangChinese:            "\n使用 `/mode <名称>` 切换模式\n可用值: %s",
		LangTraditionalChinese: "\n使用 `/mode <名稱>` 切換模式\n可用值: %s",
		LangJapanese:           "\n`/mode <名前>` で切り替え\n選択肢: %s",
		LangSpanish:            "\nUse `/mode <nombre>` para cambiar.\nDisponibles: %s",
	},
	MsgLangSelectPlaceholder: {
		LangEnglish: "Select language", LangChinese: "选择语言", LangTraditionalChinese: "選擇語言",
		LangJapanese: "言語を選択", LangSpanish: "Seleccionar idioma",
	},
	MsgModelSelectPlaceholder: {
		LangEnglish: "Select model", LangChinese: "选择模型", LangTraditionalChinese: "選擇模型",
		LangJapanese: "モデルを選択", LangSpanish: "Seleccionar modelo",
	},
	MsgReasoningSelectPlaceholder: {
		LangEnglish: "Select reasoning level", LangChinese: "选择推理强度", LangTraditionalChinese: "選擇推理強度",
		LangJapanese: "推論強度を選択", LangSpanish: "Seleccionar nivel de razonamiento",
	},
	MsgModeSelectPlaceholder: {
		LangEnglish: "Select mode", LangChinese: "选择模式", LangTraditionalChinese: "選擇模式",
		LangJapanese: "モードを選択", LangSpanish: "Seleccionar modo",
	},
	MsgProviderSelectPlaceholder: {
		LangEnglish: "Select provider", LangChinese: "选择 Provider", LangTraditionalChinese: "選擇 Provider",
		LangJapanese: "プロバイダーを選択", LangSpanish: "Seleccionar proveedor",
	},
	MsgProviderClearOption: {
		LangEnglish: "Do not use provider", LangChinese: "不使用服务商", LangTraditionalChinese: "不使用服務商",
		LangJapanese: "プロバイダーを使用しない", LangSpanish: "No usar proveedor",
	},
	MsgCardBack: {
		LangEnglish: "← Back", LangChinese: "← 返回", LangTraditionalChinese: "← 返回",
		LangJapanese: "← 戻る", LangSpanish: "← Volver",
	},
	MsgCardPrev: {
		LangEnglish: "← Prev", LangChinese: "← 上一页", LangTraditionalChinese: "← 上一頁",
		LangJapanese: "← 前へ", LangSpanish: "← Anterior",
	},
	MsgCardNext: {
		LangEnglish: "Next →", LangChinese: "下一页 →", LangTraditionalChinese: "下一頁 →",
		LangJapanese: "次へ →", LangSpanish: "Siguiente →",
	},
	MsgCardTitleStatus: {
		LangEnglish: "cc-connect Status", LangChinese: "cc-connect 状态", LangTraditionalChinese: "cc-connect 狀態",
		LangJapanese: "cc-connect ステータス", LangSpanish: "Estado de cc-connect",
	},
	MsgCardSelectionRecorded: {
		LangEnglish:            "Selection recorded",
		LangChinese:            "已记录选择",
		LangTraditionalChinese: "已記錄選擇",
		LangJapanese:           "選択を記録しました",
		LangSpanish:            "Selección registrada",
	},
	MsgCardLoading: {
		LangEnglish:            "Loading...",
		LangChinese:            "加载中...",
		LangTraditionalChinese: "載入中...",
		LangJapanese:           "読み込み中...",
		LangSpanish:            "Cargando...",
	},
	MsgRelayAlreadyPaired: {
		LangEnglish:            "These instances are already paired. Manage permissions in /relay.",
		LangChinese:            "这两个实例已配对，请在 /relay 中管理权限。",
		LangTraditionalChinese: "這兩個實例已配對，請在 /relay 中管理權限。",
		LangJapanese:           "このインスタンスはペアリング済みです。/relay で権限を管理してください。",
		LangSpanish:            "Estas instancias ya están vinculadas. Gestiona los permisos en /relay.",
	},
	MsgRelaySelectProjects: {
		LangEnglish:            "Select 1 to 100 other projects.",
		LangChinese:            "请选择 1 至 100 个其他项目。",
		LangTraditionalChinese: "請選取 1 至 100 個其他專案。",
		LangJapanese:           "他のプロジェクトを 1～100 件選択してください。",
		LangSpanish:            "Selecciona entre 1 y 100 proyectos adicionales.",
	},
	MsgRelayAddProjectsLimit: {
		LangEnglish:            "Add at most 11 new projects at a time. Selected existing bindings do not count.",
		LangChinese:            "每次最多新增 11 个项目，已勾选的旧绑定不占名额。",
		LangTraditionalChinese: "每次最多新增 11 個專案，已勾選的舊綁定不占名額。",
		LangJapanese:           "一度に追加できる新しいプロジェクトは 11 件までです。選択済みの既存バインドは数えません。",
		LangSpanish:            "Añade como máximo 11 proyectos nuevos a la vez. Las vinculaciones existentes seleccionadas no cuentan.",
	},
	MsgRelayBatchDirectionsLimit: {
		LangEnglish:            "This change would request more than 132 new directions. Add fewer projects at a time or choose fewer directions.",
		LangChinese:            "这次要新申请的方向超过 132 个，请分批添加项目或减少方向。",
		LangTraditionalChinese: "這次要新申請的方向超過 132 個，請分批新增專案或減少方向。",
		LangJapanese:           "今回申請する新しい方向が 132 を超えます。プロジェクトを分けて追加するか、方向を減らしてください。",
		LangSpanish:            "Este cambio solicitaría más de 132 direcciones nuevas. Añade menos proyectos a la vez o elige menos direcciones.",
	},
	MsgRelaySharingCount: {
		LangEnglish:            "Select 1 to 32 projects for sharing.",
		LangChinese:            "请选择 1 至 32 个共享项目。",
		LangTraditionalChinese: "請選取 1 至 32 個共用專案。",
		LangJapanese:           "共有するプロジェクトを 1～32 件選択してください。",
		LangSpanish:            "Selecciona entre 1 y 32 proyectos para compartir.",
	},
	MsgRelayNoBindingChanges: {
		LangEnglish:            "Select at least one project or binding to change.",
		LangChinese:            "请至少选择一个要调整的项目或绑定。",
		LangTraditionalChinese: "請至少選取一個要調整的專案或綁定。",
		LangJapanese:           "変更するプロジェクトまたは連携を少なくとも 1 件選択してください。",
		LangSpanish:            "Selecciona al menos un proyecto o vínculo para modificar.",
	},
	MsgRelayRequestBusy: {
		LangEnglish:            "Other requests are still in progress. Please wait a moment.",
		LangChinese:            "其他请求仍在处理中，请稍候。",
		LangTraditionalChinese: "其他請求仍在處理中，請稍候。",
		LangJapanese:           "他のリクエストを処理中です。しばらくお待ちください。",
		LangSpanish:            "Hay otras solicitudes en curso. Espera un momento.",
	},
	MsgRelayInstanceUnavailable: {
		LangEnglish:            "This instance is no longer available. Refresh the instance list.",
		LangChinese:            "该实例已不可用，请刷新实例列表。",
		LangTraditionalChinese: "此實例已無法使用，請重新整理實例清單。",
		LangJapanese:           "このインスタンスは利用できません。一覧を更新してください。",
		LangSpanish:            "Esta instancia ya no está disponible. Actualiza la lista de instancias.",
	},
	MsgRelayActionChanged: {
		LangEnglish:            "This action is out of date. Reopen /relay to check the current status.",
		LangChinese:            "该操作已失效，请重新打开 /relay 查看当前状态。",
		LangTraditionalChinese: "此操作已失效，請重新開啟 /relay 查看目前狀態。",
		LangJapanese:           "この操作は無効になりました。/relay を開き直して現在の状態を確認してください。",
		LangSpanish:            "Esta acción ya no es válida. Vuelve a abrir /relay para consultar el estado actual.",
	},
	MsgRelayCheckStatus: {
		LangEnglish:            "The connection was interrupted. Check the status in /relay before submitting again.",
		LangChinese:            "连接中断，请先在 /relay 查看处理状态，避免重复提交。",
		LangTraditionalChinese: "連線中斷，請先在 /relay 查看處理狀態，避免重複提交。",
		LangJapanese:           "接続が切れました。再送する前に /relay で処理状況を確認してください。",
		LangSpanish:            "Se interrumpió la conexión. Consulta el estado en /relay antes de volver a enviar.",
	},
	MsgCardTitleLanguage: {
		LangEnglish: "Language", LangChinese: "语言", LangTraditionalChinese: "語言",
		LangJapanese: "言語", LangSpanish: "Idioma",
	},
	MsgCardTitleModel: {
		LangEnglish: "Model", LangChinese: "模型", LangTraditionalChinese: "模型",
		LangJapanese: "モデル", LangSpanish: "Modelo",
	},
	MsgCardTitleReasoning: {
		LangEnglish: "Reasoning", LangChinese: "推理强度", LangTraditionalChinese: "推理強度",
		LangJapanese: "推論強度", LangSpanish: "Razonamiento",
	},
	MsgCardTitleMode: {
		LangEnglish: "Permission Mode", LangChinese: "权限模式", LangTraditionalChinese: "權限模式",
		LangJapanese: "権限モード", LangSpanish: "Modo de permisos",
	},
	MsgCardTitleSessions: {
		LangEnglish: "%s Sessions (%d)", LangChinese: "%s 会话列表 (%d)", LangTraditionalChinese: "%s 會話列表 (%d)",
		LangJapanese: "%s セッション (%d)", LangSpanish: "Sesiones de %s (%d)",
	},
	MsgCardTitleSessionsPaged: {
		LangEnglish: "%s Sessions (%d) — %d/%d", LangChinese: "%s 会话列表 (%d) · 第 %d/%d 页", LangTraditionalChinese: "%s 會話列表 (%d) · 第 %d/%d 頁",
		LangJapanese: "%s セッション (%d) · %d/%d ページ", LangSpanish: "Sesiones de %s (%d) · Página %d/%d",
	},
	MsgCardTitleCurrentSession: {
		LangEnglish: "Current Session", LangChinese: "当前会话", LangTraditionalChinese: "當前會話",
		LangJapanese: "現在のセッション", LangSpanish: "Sesión actual",
	},
	MsgCardTitleHistory: {
		LangEnglish: "History", LangChinese: "历史记录", LangTraditionalChinese: "歷史記錄",
		LangJapanese: "履歴", LangSpanish: "Historial",
	},
	MsgCardTitleHistoryLast: {
		LangEnglish: "History (last %d)", LangChinese: "历史记录（最近 %d 条）", LangTraditionalChinese: "歷史記錄（最近 %d 條）",
		LangJapanese: "履歴（直近 %d 件）", LangSpanish: "Historial (últimos %d)",
	},
	MsgCardTitleProvider: {
		LangEnglish: "Provider", LangChinese: "Provider", LangTraditionalChinese: "Provider",
		LangJapanese: "プロバイダー", LangSpanish: "Proveedor",
	},
	MsgCardTitleCron: {
		LangEnglish: "Cron", LangChinese: "定时任务", LangTraditionalChinese: "定時任務",
		LangJapanese: "スケジュールタスク", LangSpanish: "Tareas programadas",
	},
	MsgCardTitleHeartbeat: {
		LangEnglish: "Heartbeat", LangChinese: "心跳", LangTraditionalChinese: "心跳",
		LangJapanese: "ハートビート", LangSpanish: "Heartbeat",
	},
	MsgCardTitleCommands: {
		LangEnglish: "Commands", LangChinese: "命令", LangTraditionalChinese: "命令",
		LangJapanese: "コマンド", LangSpanish: "Comandos",
	},
	MsgCardTitleAlias: {
		LangEnglish: "Alias", LangChinese: "别名", LangTraditionalChinese: "別名",
		LangJapanese: "エイリアス", LangSpanish: "Alias",
	},
	MsgCardTitleConfig: {
		LangEnglish: "Config", LangChinese: "配置", LangTraditionalChinese: "配置",
		LangJapanese: "設定", LangSpanish: "Configuración",
	},
	MsgCardTitleSkills: {
		LangEnglish: "Skills", LangChinese: "Skills", LangTraditionalChinese: "Skills",
		LangJapanese: "スキル", LangSpanish: "Skills",
	},
	MsgCardTitleDoctor: {
		LangEnglish: "Doctor", LangChinese: "系统诊断", LangTraditionalChinese: "系統診斷",
		LangJapanese: "診断", LangSpanish: "Diagnóstico",
	},
	MsgCardTitleVersion: {
		LangEnglish: "Version", LangChinese: "版本", LangTraditionalChinese: "版本",
		LangJapanese: "バージョン", LangSpanish: "Versión",
	},
	MsgCardTitleUpgrade: {
		LangEnglish: "Upgrade", LangChinese: "升级", LangTraditionalChinese: "升級",
		LangJapanese: "アップグレード", LangSpanish: "Actualización",
	},
	MsgListItem: {
		LangEnglish:            "%s **%d.** %s · **%d** msgs · %s",
		LangChinese:            "%s **%d.** %s · **%d** 条消息 · %s",
		LangTraditionalChinese: "%s **%d.** %s · **%d** 則訊息 · %s",
		LangJapanese:           "%s **%d.** %s · **%d** 件のメッセージ · %s",
		LangSpanish:            "%s **%d.** %s · **%d** mensajes · %s",
	},
	MsgListEmptySummary: {
		LangEnglish: "(empty)", LangChinese: "（空）", LangTraditionalChinese: "（空）",
		LangJapanese: "（空）", LangSpanish: "(vacío)",
	},
	MsgCronIDLabel: {
		LangEnglish: "ID: %s\n", LangChinese: "ID：%s\n", LangTraditionalChinese: "ID：%s\n",
		LangJapanese: "ID: %s\n", LangSpanish: "ID: %s\n",
	},
	MsgCronFailedSuffix: {
		LangEnglish: " (failed: %s)", LangChinese: "（失败：%s）", LangTraditionalChinese: "（失敗：%s）",
		LangJapanese: "（失敗: %s）", LangSpanish: " (falló: %s)",
	},
	MsgCommandsTagAgent: {
		LangEnglish: " [agent]", LangChinese: " [代理]", LangTraditionalChinese: " [代理]",
		LangJapanese: " [エージェント]", LangSpanish: " [agente]",
	},
	MsgCommandsTagShell: {
		LangEnglish: " [shell]", LangChinese: " [终端]", LangTraditionalChinese: " [終端]",
		LangJapanese: " [シェル]", LangSpanish: " [shell]",
	},
	MsgUpgradeTimeoutSuffix: {
		LangEnglish: " (timeout)", LangChinese: "（超时）", LangTraditionalChinese: "（逾時）",
		LangJapanese: "（タイムアウト）", LangSpanish: " (tiempo de espera agotado)",
	},
	MsgCronScheduleLabel: {
		LangEnglish:            "Schedule: %s `%s`\n",
		LangChinese:            "调度: %s `%s`\n",
		LangTraditionalChinese: "調度: %s `%s`\n",
		LangJapanese:           "スケジュール: %s `%s`\n",
		LangSpanish:            "Programación: %s `%s`\n",
	},
	MsgCronNextRunLabel: {
		LangEnglish:            "Next run: %s\n",
		LangChinese:            "下次执行: %s\n",
		LangTraditionalChinese: "下次執行: %s\n",
		LangJapanese:           "次回実行: %s\n",
		LangSpanish:            "Próxima ejecución: %s\n",
	},
	MsgCronLastRunLabel: {
		LangEnglish:            "Last run: %s",
		LangChinese:            "上次执行: %s",
		LangTraditionalChinese: "上次執行: %s",
		LangJapanese:           "前回実行: %s",
		LangSpanish:            "Última ejecución: %s",
	},
	MsgPermBtnAllow: {
		LangEnglish:            "Allow",
		LangChinese:            "允许",
		LangTraditionalChinese: "允許",
		LangJapanese:           "許可",
		LangSpanish:            "Permitir",
	},
	MsgPermBtnDeny: {
		LangEnglish:            "Deny",
		LangChinese:            "拒绝",
		LangTraditionalChinese: "拒絕",
		LangJapanese:           "拒否",
		LangSpanish:            "Denegar",
	},
	MsgPermBtnAllowAll: {
		LangEnglish:            "Allow All (this session)",
		LangChinese:            "允许所有 (本次会话)",
		LangTraditionalChinese: "允許所有 (本次會話)",
		LangJapanese:           "すべて許可 (このセッション)",
		LangSpanish:            "Permitir todo (esta sesión)",
	},
	MsgPermCardTitle: {
		LangEnglish:            "Permission Request",
		LangChinese:            "权限请求",
		LangTraditionalChinese: "權限請求",
		LangJapanese:           "権限リクエスト",
		LangSpanish:            "Solicitud de permiso",
	},
	MsgPermCardBody: {
		LangEnglish:            "Agent wants to use **%s**:\n\n```\n%s\n```",
		LangChinese:            "Agent 想要使用 **%s**:\n\n```\n%s\n```",
		LangTraditionalChinese: "Agent 想要使用 **%s**:\n\n```\n%s\n```",
		LangJapanese:           "エージェントが **%s** を使用しようとしています:\n\n```\n%s\n```",
		LangSpanish:            "El agente quiere usar **%s**:\n\n```\n%s\n```",
	},
	MsgPermCardNote: {
		LangEnglish:            "If buttons are unresponsive, reply: allow / deny / allow all. Session consent includes delegated tools under existing bindings and limits, not questions or new access. Changing conversations, bindings, mode/workdir or restarting invalidates inherited consent.",
		LangChinese:            "如果按钮无响应，请直接回复：允许 / 拒绝 / 允许所有。本次会话授权包含现有绑定和权限范围内的子任务工具请求，不含提问或新增访问权限；切换会话、绑定、模式、目录或重启后，继承授权失效。",
		LangTraditionalChinese: "若按鈕無回應，請直接回覆：允許 / 拒絕 / 允許所有。本次會話授權包含既有綁定與限制內的子工作工具，不含提問或新增存取；切換會話、綁定、模式、目錄或重啟後，繼承授權失效。",
		LangJapanese:           "ボタンが反応しない場合は直接返信: allow / deny / allow all。セッション許可は既存の接続と制限内の子タスクにも適用します。質問や新しいアクセスは対象外です。会話・接続・モード・作業ディレクトリの変更や再起動で継承許可は失効します。",
		LangSpanish:            "Si los botones no responden, responda: allow / deny / allow all. El permiso de sesion incluye herramientas delegadas dentro de enlaces y limites existentes, no preguntas ni nuevos accesos; cambiar conversacion, enlaces, modo/directorio o reiniciar lo invalida.",
	},
	MsgAskQuestionTitle: {
		LangEnglish:            "Agent Question",
		LangChinese:            "Agent 提问",
		LangTraditionalChinese: "Agent 提問",
		LangJapanese:           "エージェントの質問",
		LangSpanish:            "Pregunta del agente",
	},
	MsgAskQuestionSelect: {
		LangEnglish:            "Choose %s",
		LangChinese:            "选择 %s",
		LangTraditionalChinese: "選擇 %s",
		LangJapanese:           "%s を選択",
		LangSpanish:            "Elegir %s",
	},
	MsgAskQuestionNote: {
		LangEnglish:            "If buttons are unresponsive, reply with the option number (e.g. 1) or type your answer",
		LangChinese:            "如果按钮无响应，请回复选项编号（如 1）或直接输入你的回答",
		LangTraditionalChinese: "若按鈕無回應，請回覆選項編號（如 1）或直接輸入你的回答",
		LangJapanese:           "ボタンが反応しない場合は、番号（例: 1）で返信するか、直接回答を入力してください",
		LangSpanish:            "Si los botones no responden, responda con el número de opción (ej. 1) o escriba su respuesta",
	},
	MsgAskQuestionNoteMulti: {
		LangEnglish:            "Reply with comma-separated option numbers (e.g. 1,3) or type your answer",
		LangChinese:            "请回复逗号分隔的选项编号（如 1,3）或直接输入你的回答",
		LangTraditionalChinese: "請回覆逗號分隔的選項編號（如 1,3）或直接輸入你的回答",
		LangJapanese:           "カンマ区切りの番号（例: 1,3）で返信するか、直接回答を入力してください",
		LangSpanish:            "Responda con los números de opción separados por comas (ej. 1,3) o escriba su respuesta",
	},
	MsgAskQuestionMulti: {
		LangEnglish:            " (multiple selections allowed, separate with commas)",
		LangChinese:            "（可多选，用逗号分隔）",
		LangTraditionalChinese: "（可多選，用逗號分隔）",
		LangJapanese:           "（複数選択可、カンマで区切る）",
		LangSpanish:            " (selección múltiple permitida, separe con comas)",
	},
	MsgAskQuestionPrompt: {
		LangEnglish:            "❓ **%s**\n\n%s\n\nReply with the option number or type your answer.",
		LangChinese:            "❓ **%s**\n\n%s\n\n请回复选项编号或直接输入你的回答。",
		LangTraditionalChinese: "❓ **%s**\n\n%s\n\n請回覆選項編號或直接輸入你的回答。",
		LangJapanese:           "❓ **%s**\n\n%s\n\n番号で返信するか、回答を直接入力してください。",
		LangSpanish:            "❓ **%s**\n\n%s\n\nResponda con el número de opción o escriba su respuesta.",
	},
	MsgAskQuestionAnswered: {
		LangEnglish:            "Answer",
		LangChinese:            "已回答",
		LangTraditionalChinese: "已回答",
		LangJapanese:           "回答済み",
		LangSpanish:            "Respondido",
	},
	MsgAskQuestionStale: {
		LangEnglish:            "⚠️ That question was already answered or is no longer active, so this answer was not sent to the agent.",
		LangChinese:            "⚠️ 这个问题已经回答过了或已失效，这次的回答没有发给 agent。",
		LangTraditionalChinese: "⚠️ 這個問題已經回答過了或已失效，這次的回答沒有發給 agent。",
		LangJapanese:           "⚠️ この質問は回答済みか無効になっているため、この回答はエージェントに送信されませんでした。",
		LangSpanish:            "⚠️ Esa pregunta ya se respondió o ya no está activa, así que esta respuesta no se envió al agente.",
	},
	MsgCommandsTitle: {
		LangEnglish:            "🔧 **Custom Commands** (%d)\n\n",
		LangChinese:            "🔧 **自定义命令** (%d)\n\n",
		LangTraditionalChinese: "🔧 **自訂命令** (%d)\n\n",
		LangJapanese:           "🔧 **カスタムコマンド** (%d)\n\n",
		LangSpanish:            "🔧 **Comandos personalizados** (%d)\n\n",
	},
	MsgCommandsEmpty: {
		LangEnglish:            "No custom commands configured.\n\nUse `/commands add <name> <prompt>` or add `[[commands]]` in config.toml.",
		LangChinese:            "未配置自定义命令。\n\n使用 `/commands add <名称> <prompt>` 添加，或在 config.toml 中配置 `[[commands]]`。",
		LangTraditionalChinese: "未配置自訂命令。\n\n使用 `/commands add <名稱> <prompt>` 新增，或在 config.toml 中配置 `[[commands]]`。",
		LangJapanese:           "カスタムコマンドが設定されていません。\n\n`/commands add <名前> <プロンプト>` で追加するか、config.toml に `[[commands]]` を追加してください。",
		LangSpanish:            "No hay comandos personalizados configurados.\n\nUse `/commands add <nombre> <prompt>` o agregue `[[commands]]` en config.toml.",
	},
	MsgCommandsHint: {
		LangEnglish:            "Type `/<name> [args]` to use.\n`/commands add <name> <prompt>` to add prompt command\n`/commands addexec <name> <shell>` to add exec command\n`/commands del <name>` to remove",
		LangChinese:            "输入 `/<名称> [参数]` 使用。\n`/commands add <名称> <prompt>` 添加 prompt 命令\n`/commands addexec <名称> <shell命令>` 添加 exec 命令\n`/commands del <名称>` 删除",
		LangTraditionalChinese: "輸入 `/<名稱> [參數]` 使用。\n`/commands add <名稱> <prompt>` 新增 prompt 命令\n`/commands addexec <名稱> <shell命令>` 新增 exec 命令\n`/commands del <名稱>` 刪除",
		LangJapanese:           "`/<名前> [引数]` で使用。\n`/commands add <名前> <プロンプト>` プロンプトコマンド追加\n`/commands addexec <名前> <シェルコマンド>` execコマンド追加\n`/commands del <名前>` 削除",
		LangSpanish:            "Escriba `/<nombre> [args]` para usar.\n`/commands add <nombre> <prompt>` agregar comando prompt\n`/commands addexec <nombre> <shell>` agregar comando exec\n`/commands del <nombre>` eliminar",
	},
	MsgCommandsUsage: {
		LangEnglish:            "Usage:\n`/commands` — list all custom commands\n`/commands add <name> <prompt>` — add prompt command\n`/commands addexec <name> <shell>` — add exec command\n`/commands del <name>` — remove a command",
		LangChinese:            "用法：\n`/commands` — 列出所有自定义命令\n`/commands add <名称> <prompt>` — 添加 prompt 命令\n`/commands addexec <名称> <shell命令>` — 添加 exec 命令\n`/commands del <名称>` — 删除命令",
		LangTraditionalChinese: "用法：\n`/commands` — 列出所有自訂命令\n`/commands add <名稱> <prompt>` — 新增 prompt 命令\n`/commands addexec <名稱> <shell命令>` — 新增 exec 命令\n`/commands del <名稱>` — 刪除命令",
		LangJapanese:           "使い方:\n`/commands` — カスタムコマンド一覧\n`/commands add <名前> <プロンプト>` — プロンプトコマンド追加\n`/commands addexec <名前> <シェルコマンド>` — execコマンド追加\n`/commands del <名前>` — コマンド削除",
		LangSpanish:            "Uso:\n`/commands` — listar comandos personalizados\n`/commands add <nombre> <prompt>` — agregar comando prompt\n`/commands addexec <nombre> <shell>` — agregar comando exec\n`/commands del <nombre>` — eliminar comando",
	},
	MsgCommandsAddUsage: {
		LangEnglish:            "Usage: `/commands add <name> <prompt template>`\n\nExample: `/commands add finduser Search the database for user「{{1}}」`",
		LangChinese:            "用法：`/commands add <名称> <prompt 模板>`\n\n示例：`/commands add finduser 在数据库中查找用户「{{1}}」`",
		LangTraditionalChinese: "用法：`/commands add <名稱> <prompt 模板>`\n\n範例：`/commands add finduser 在資料庫中查找用戶「{{1}}」`",
		LangJapanese:           "使い方: `/commands add <名前> <プロンプトテンプレート>`\n\n例: `/commands add finduser データベースでユーザー「{{1}}」を検索`",
		LangSpanish:            "Uso: `/commands add <nombre> <plantilla prompt>`\n\nEjemplo: `/commands add finduser Buscar en la base de datos al usuario「{{1}}」`",
	},
	MsgCommandsAddExecUsage: {
		LangEnglish:            "Usage: `/commands addexec <name> <shell command>`\n         `/commands addexec --work-dir <dir> <name> <shell command>`\n\nExamples:\n`/commands addexec push git push`\n`/commands addexec status git status {{args}}`",
		LangChinese:            "用法：`/commands addexec <名称> <shell 命令>`\n      `/commands addexec --work-dir <目录> <名称> <shell 命令>`\n\n示例：\n`/commands addexec push git push`\n`/commands addexec status git status {{args}}`",
		LangTraditionalChinese: "用法：`/commands addexec <名稱> <shell 命令>`\n      `/commands addexec --work-dir <目錄> <名稱> <shell 命令>`\n\n範例：\n`/commands addexec push git push`\n`/commands addexec status git status {{args}}`",
		LangJapanese:           "使い方: `/commands addexec <名前> <シェルコマンド>`\n         `/commands addexec --work-dir <ディレクトリ> <名前> <シェルコマンド>`\n\n例:\n`/commands addexec push git push`\n`/commands addexec status git status {{args}}`",
		LangSpanish:            "Uso: `/commands addexec <nombre> <comando shell>`\n      `/commands addexec --work-dir <dir> <nombre> <comando shell>`\n\nEjemplos:\n`/commands addexec push git push`\n`/commands addexec status git status {{args}}`",
	},
	MsgCommandsAdded: {
		LangEnglish:            "✅ Command `/%s` added.\nPrompt: %s",
		LangChinese:            "✅ 命令 `/%s` 已添加。\nPrompt: %s",
		LangTraditionalChinese: "✅ 命令 `/%s` 已新增。\nPrompt: %s",
		LangJapanese:           "✅ コマンド `/%s` を追加しました。\nプロンプト: %s",
		LangSpanish:            "✅ Comando `/%s` agregado.\nPrompt: %s",
	},
	MsgCommandsAddExists: {
		LangEnglish:            "❌ Command `/%s` already exists. Remove it first with `/commands del %s`.",
		LangChinese:            "❌ 命令 `/%s` 已存在。请先使用 `/commands del %s` 删除。",
		LangTraditionalChinese: "❌ 命令 `/%s` 已存在。請先使用 `/commands del %s` 刪除。",
		LangJapanese:           "❌ コマンド `/%s` は既に存在します。`/commands del %s` で削除してから追加してください。",
		LangSpanish:            "❌ El comando `/%s` ya existe. Elimínelo primero con `/commands del %s`.",
	},
	MsgCommandsDelUsage: {
		LangEnglish:            "Usage: `/commands del <name>`",
		LangChinese:            "用法：`/commands del <名称>`",
		LangTraditionalChinese: "用法：`/commands del <名稱>`",
		LangJapanese:           "使い方: `/commands del <名前>`",
		LangSpanish:            "Uso: `/commands del <nombre>`",
	},
	MsgCommandsDeleted: {
		LangEnglish:            "✅ Command `/%s` removed.",
		LangChinese:            "✅ 命令 `/%s` 已删除。",
		LangTraditionalChinese: "✅ 命令 `/%s` 已刪除。",
		LangJapanese:           "✅ コマンド `/%s` を削除しました。",
		LangSpanish:            "✅ Comando `/%s` eliminado.",
	},
	MsgCommandsNotFound: {
		LangEnglish:            "❌ Command `/%s` not found. Use `/commands` to see available commands.",
		LangChinese:            "❌ 命令 `/%s` 未找到。使用 `/commands` 查看可用命令。",
		LangTraditionalChinese: "❌ 命令 `/%s` 未找到。使用 `/commands` 查看可用命令。",
		LangJapanese:           "❌ コマンド `/%s` が見つかりません。`/commands` で一覧を確認してください。",
		LangSpanish:            "❌ Comando `/%s` no encontrado. Use `/commands` para ver los comandos disponibles.",
	},
	MsgCommandsExecAdded: {
		LangEnglish:            "✅ Exec command `/%s` added.\nCommand: %s",
		LangChinese:            "✅ Exec 命令 `/%s` 已添加。\n命令: %s",
		LangTraditionalChinese: "✅ Exec 命令 `/%s` 已新增。\n命令: %s",
		LangJapanese:           "✅ Exec コマンド `/%s` を追加しました。\nコマンド: %s",
		LangSpanish:            "✅ Comando exec `/%s` agregado.\nComando: %s",
	},
	MsgCommandExecTimeout: {
		LangEnglish:            "⏱️ Command `/%s` timed out (60s limit).",
		LangChinese:            "⏱️ 命令 `/%s` 超时（60秒限制）。",
		LangTraditionalChinese: "⏱️ 命令 `/%s` 超時（60秒限制）。",
		LangJapanese:           "⏱️ コマンド `/%s` がタイムアウトしました（60秒制限）。",
		LangSpanish:            "⏱️ Comando `/%s` agotó el tiempo (límite 60s).",
	},
	MsgCommandExecError: {
		LangEnglish:            "❌ Command `/%s` failed:\n%s",
		LangChinese:            "❌ 命令 `/%s` 执行失败：\n%s",
		LangTraditionalChinese: "❌ 命令 `/%s` 執行失敗：\n%s",
		LangJapanese:           "❌ コマンド `/%s` が失敗しました：\n%s",
		LangSpanish:            "❌ Comando `/%s` falló:\n%s",
	},
	MsgCommandExecSuccess: {
		LangEnglish:            "✅ Command executed successfully (no output).",
		LangChinese:            "✅ 命令执行成功（无输出）。",
		LangTraditionalChinese: "✅ 命令執行成功（無輸出）。",
		LangJapanese:           "✅ コマンドが正常に実行されました（出力なし）。",
		LangSpanish:            "✅ Comando ejecutado exitosamente (sin salida).",
	},
	MsgSkillsTitle: {
		LangEnglish:            "📋 Available Skills (%s) — %d skill(s)\n\n",
		LangChinese:            "📋 可用 Skills (%s) — %d 个\n\n",
		LangTraditionalChinese: "📋 可用 Skills (%s) — %d 個\n\n",
		LangJapanese:           "📋 利用可能なスキル (%s) — %d 個\n\n",
		LangSpanish:            "📋 Skills disponibles (%s) — %d skill(s)\n\n",
	},
	MsgSkillsEmpty: {
		LangEnglish:            "No skills found.\nSkills are discovered from agent directories (e.g. .claude/skills/<name>/SKILL.md).",
		LangChinese:            "未发现任何 Skill。\nSkill 从 Agent 目录自动发现（如 .claude/skills/<name>/SKILL.md）。",
		LangTraditionalChinese: "未發現任何 Skill。\nSkill 從 Agent 目錄自動發現（如 .claude/skills/<name>/SKILL.md）。",
		LangJapanese:           "スキルが見つかりません。\nスキルはエージェントのディレクトリから自動検出されます（例: .claude/skills/<name>/SKILL.md）。",
		LangSpanish:            "No se encontraron skills.\nLos skills se descubren de los directorios del agente (ej. .claude/skills/<name>/SKILL.md).",
	},
	MsgSkillsHint: {
		LangEnglish:            "Usage: /<skill-name> [args...] to invoke a skill.",
		LangChinese:            "用法：/<skill名称> [参数...] 来调用 Skill。",
		LangTraditionalChinese: "用法：/<skill名稱> [參數...] 來調用 Skill。",
		LangJapanese:           "使い方：/<スキル名> [引数...] でスキルを実行します。",
		LangSpanish:            "Uso: /<nombre-skill> [args...] para invocar un skill.",
	},
	MsgSkillsTelegramMenuHint: {
		LangEnglish:            "Telegram's command menu is full, so skill commands are not listed there. You can still invoke them by typing /<skill-name> manually.",
		LangChinese:            "Telegram 的命令菜单已满，因此 Skill 不会显示在那里。你仍然可以手动输入 /<skill名称> 来调用它们。",
		LangTraditionalChinese: "Telegram 的命令選單已滿，因此 Skill 不會顯示在那裡。你仍然可以手動輸入 /<skill名稱> 來調用它們。",
		LangJapanese:           "Telegram のコマンドメニューがいっぱいのため、スキルコマンドはそこに表示されません。手動で /<スキル名> と入力すれば実行できます。",
		LangSpanish:            "El menú de comandos de Telegram está lleno, así que los skills no aparecen allí. Aun así puedes invocarlos escribiendo /<nombre-skill> manualmente.",
	},

	MsgConfigTitle: {
		LangEnglish:            "⚙️ **Runtime Configuration**\n\n",
		LangChinese:            "⚙️ **运行时配置**\n\n",
		LangTraditionalChinese: "⚙️ **執行階段配置**\n\n",
		LangJapanese:           "⚙️ **ランタイム設定**\n\n",
		LangSpanish:            "⚙️ **Configuración en tiempo de ejecución**\n\n",
	},
	"display":             {LangEnglish: "View or change reply card mode", LangChinese: "查看或切换回复卡片模式", LangTraditionalChinese: "查看或切換回覆卡片模式", LangJapanese: "返信カードの表示形式を確認・変更", LangSpanish: "Ver o cambiar el formato de las respuestas"},
	"protect":             {LangEnglish: "Manage credential protection for this project", LangChinese: "管理本项目的凭据保护", LangTraditionalChinese: "管理本專案的憑證保護", LangJapanese: "このプロジェクトの認証情報保護を管理", LangSpanish: "Administrar la protección de credenciales del proyecto"},
	MsgDisplayTitle:       {LangEnglish: "Reply display", LangChinese: "回复显示模式", LangTraditionalChinese: "回覆顯示模式", LangJapanese: "返信の表示形式", LangSpanish: "Formato de respuesta"},
	MsgDisplayStatus:      {LangEnglish: "Bot/project: **%s**\nCurrent mode: **%s**", LangChinese: "机器人／项目：**%s**\n当前模式：**%s**", LangTraditionalChinese: "機器人／專案：**%s**\n目前模式：**%s**", LangJapanese: "ボット／プロジェクト：**%s**\n現在の形式：**%s**", LangSpanish: "Bot/proyecto: **%s**\nFormato actual: **%s**"},
	MsgDisplayDescription: {LangEnglish: "legacy: standard replies.\nrich: one card with reasoning and tool panels, elapsed time and completion time. Requires a platform that supports rich cards.\nChanges apply to this bot from the next turn and survive restart.", LangChinese: "legacy：常规回复。\nrich：单张卡片展示思考、工具步骤、耗时与完成时间；需要平台支持富卡片。\n切换仅影响当前机器人，从下一轮回复生效，重启后保留。", LangTraditionalChinese: "legacy：一般回覆。\nrich：單張卡片顯示思考、工具步驟、耗時與完成時間；需要平台支援豐富卡片。\n切換僅影響目前機器人，下一輪生效，重啟後保留。", LangJapanese: "legacy：通常の返信。\nrich：思考・ツール・所要時間・完了時刻を一枚のカードに表示。対応プラットフォームが必要です。\nこのボットの次のターンから適用され、再起動後も保存されます。", LangSpanish: "legacy: respuestas normales.\nrich: una tarjeta con razonamiento, herramientas, duracion y hora de finalizacion. Requiere una plataforma compatible.\nSe aplica a este bot desde el siguiente turno y persiste tras reiniciar."},
	MsgDisplayLegacy:      {LangEnglish: "Standard (legacy)", LangChinese: "常规（legacy）", LangTraditionalChinese: "一般（legacy）", LangJapanese: "通常 (legacy)", LangSpanish: "Normal (legacy)"},
	MsgDisplayRich:        {LangEnglish: "Rich card (rich)", LangChinese: "富卡片（rich）", LangTraditionalChinese: "豐富卡片（rich）", LangJapanese: "カード (rich)", LangSpanish: "Tarjeta (rich)"},
	MsgDisplayReset:       {LangEnglish: "Use configuration default", LangChinese: "恢复配置默认值", LangTraditionalChinese: "恢復設定預設值", LangJapanese: "設定の既定値に戻す", LangSpanish: "Usar configuracion predeterminada"},
	MsgDisplayUsage:       {LangEnglish: "/display [legacy|rich|reset]. Administrators can change the mode.", LangChinese: "/display [legacy|rich|reset]；管理员可切换模式。", LangTraditionalChinese: "/display [legacy|rich|reset]；管理員可切換模式。", LangJapanese: "/display [legacy|rich|reset]。管理者が変更できます。", LangSpanish: "/display [legacy|rich|reset]. Solo administradores pueden cambiarlo."},
	MsgDisplaySaved:       {LangEnglish: "Saved. Applies from the next turn.", LangChinese: "已保存，从下一轮回复生效。", LangTraditionalChinese: "已儲存，下一輪回覆生效。", LangJapanese: "保存しました。次のターンから適用します。", LangSpanish: "Guardado. Se aplica desde el siguiente turno."},
	MsgDisplaySaveFailed:  {LangEnglish: "Could not save the mode. The previous setting is retained.", LangChinese: "显示模式保存失败，保留原设置。", LangTraditionalChinese: "顯示模式儲存失敗，保留原設定。", LangJapanese: "保存できませんでした。元の設定を維持します。", LangSpanish: "No se pudo guardar. Se conserva el ajuste anterior."},
	MsgReplyCompletedAt:   {LangEnglish: "Completed at: %s", LangChinese: "完成时间：%s", LangTraditionalChinese: "完成時間：%s", LangJapanese: "完了時刻：%s", LangSpanish: "Finalizado: %s"},
	MsgRichProvider:       {LangEnglish: "Provider %s", LangChinese: "供应商 %s", LangTraditionalChinese: "供應商 %s", LangJapanese: "プロバイダー %s", LangSpanish: "Proveedor %s"},
	MsgRichEffort:         {LangEnglish: "Requested effort %s", LangChinese: "请求思考强度 %s", LangTraditionalChinese: "請求思考強度 %s", LangJapanese: "要求した推論強度 %s", LangSpanish: "Esfuerzo solicitado %s"},
	MsgRichEnded:          {LangEnglish: "Ended at: %s", LangChinese: "结束时间：%s", LangTraditionalChinese: "結束時間：%s", LangJapanese: "終了時刻：%s", LangSpanish: "Terminó: %s"},
	MsgRichAverage:        {LangEnglish: "Turn avg %.1f TPS", LangChinese: "本轮平均 %.1f TPS", LangTraditionalChinese: "本輪平均 %.1f TPS", LangJapanese: "ターン平均 %.1f TPS", LangSpanish: "Promedio del turno %.1f TPS"},
	MsgConfigHint: {
		LangEnglish: "Usage:\n" +
			"`/config` — show all\n" +
			"`/config thinking_max_len 200` — update\n" +
			"`/config get thinking_max_len` — view single\n\n" +
			"Set to `0` to disable truncation.",
		LangChinese: "用法：\n" +
			"`/config` — 查看所有配置\n" +
			"`/config thinking_max_len 200` — 修改配置\n" +
			"`/config get thinking_max_len` — 查看单项\n\n" +
			"设为 `0` 表示不截断。",
		LangTraditionalChinese: "用法：\n" +
			"`/config` — 查看所有配置\n" +
			"`/config thinking_max_len 200` — 修改配置\n" +
			"`/config get thinking_max_len` — 查看單項\n\n" +
			"設為 `0` 表示不截斷。",
		LangJapanese: "使い方:\n" +
			"`/config` — 全設定を表示\n" +
			"`/config thinking_max_len 200` — 変更\n" +
			"`/config get thinking_max_len` — 単一確認\n\n" +
			"`0` = 切り捨てなし",
		LangSpanish: "Uso:\n" +
			"`/config` — ver todo\n" +
			"`/config thinking_max_len 200` — actualizar\n" +
			"`/config get thinking_max_len` — ver uno\n\n" +
			"Establecer `0` para no truncar.",
	},
	MsgConfigGetUsage: {
		LangEnglish:            "Usage: `/config get thinking_max_len`",
		LangChinese:            "用法：`/config get thinking_max_len`",
		LangTraditionalChinese: "用法：`/config get thinking_max_len`",
		LangJapanese:           "使い方: `/config get thinking_max_len`",
		LangSpanish:            "Uso: `/config get thinking_max_len`",
	},
	MsgConfigSetUsage: {
		LangEnglish:            "Usage: `/config set thinking_max_len 200`",
		LangChinese:            "用法：`/config set thinking_max_len 200`",
		LangTraditionalChinese: "用法：`/config set thinking_max_len 200`",
		LangJapanese:           "使い方: `/config set thinking_max_len 200`",
		LangSpanish:            "Uso: `/config set thinking_max_len 200`",
	},
	MsgConfigUpdated: {
		LangEnglish:            "✅ `%s` → `%s`",
		LangChinese:            "✅ `%s` → `%s`",
		LangTraditionalChinese: "✅ `%s` → `%s`",
		LangJapanese:           "✅ `%s` → `%s`",
		LangSpanish:            "✅ `%s` → `%s`",
	},
	MsgConfigKeyNotFound: {
		LangEnglish:            "❌ Unknown config key `%s`. Use `/config` to see available keys.",
		LangChinese:            "❌ 未知配置项 `%s`。使用 `/config` 查看可用配置。",
		LangTraditionalChinese: "❌ 未知配置項 `%s`。使用 `/config` 查看可用配置。",
		LangJapanese:           "❌ 不明な設定キー `%s`。`/config` で一覧を確認してください。",
		LangSpanish:            "❌ Clave de configuración desconocida `%s`. Use `/config` para ver las disponibles.",
	},
	MsgConfigReloaded: {
		LangEnglish:            "✅ Config reloaded\n\nDisplay updated: %v\nProviders synced: %d\nCommands synced: %d",
		LangChinese:            "✅ 配置已重新加载\n\n显示设置已更新：%v\nProvider 已同步：%d 个\n自定义命令已同步：%d 个",
		LangTraditionalChinese: "✅ 配置已重新載入\n\n顯示設定已更新：%v\nProvider 已同步：%d 個\n自訂命令已同步：%d 個",
		LangJapanese:           "✅ 設定をリロードしました\n\n表示設定更新: %v\nプロバイダ同期: %d 件\nコマンド同期: %d 件",
		LangSpanish:            "✅ Configuración recargada\n\nPantalla actualizada: %v\nProveedores sincronizados: %d\nComandos sincronizados: %d",
	},
	MsgDoctorRunning: {
		LangEnglish:            "🏥 Running diagnostics...",
		LangChinese:            "🏥 正在运行系统诊断...",
		LangTraditionalChinese: "🏥 正在執行系統診斷...",
		LangJapanese:           "🏥 診断を実行中...",
		LangSpanish:            "🏥 Ejecutando diagnósticos...",
	},
	MsgDoctorTitle: {
		LangEnglish:            "🏥 **System Diagnostic Report**\n\n",
		LangChinese:            "🏥 **系统诊断报告**\n\n",
		LangTraditionalChinese: "🏥 **系統診斷報告**\n\n",
		LangJapanese:           "🏥 **システム診断レポート**\n\n",
		LangSpanish:            "🏥 **Informe de diagnóstico del sistema**\n\n",
	},
	MsgDoctorSummary: {
		LangEnglish:            "\n✅ %d passed  ⚠️ %d warnings  ❌ %d failed",
		LangChinese:            "\n✅ %d 项通过  ⚠️ %d 项警告  ❌ %d 项失败",
		LangTraditionalChinese: "\n✅ %d 項通過  ⚠️ %d 項警告  ❌ %d 項失敗",
		LangJapanese:           "\n✅ %d 合格  ⚠️ %d 警告  ❌ %d 失敗",
		LangSpanish:            "\n✅ %d aprobados  ⚠️ %d advertencias  ❌ %d fallidos",
	},
	MsgRestarting: {
		LangEnglish:            "🔄 Restarting cc-connect...",
		LangChinese:            "🔄 正在重启 cc-connect...",
		LangTraditionalChinese: "🔄 正在重啟 cc-connect...",
		LangJapanese:           "🔄 cc-connect を再起動中...",
		LangSpanish:            "🔄 Reiniciando cc-connect...",
	},
	MsgRestartSuccess: {
		LangEnglish:            "✅ cc-connect restarted successfully.",
		LangChinese:            "✅ cc-connect 重启成功。",
		LangTraditionalChinese: "✅ cc-connect 重啟成功。",
		LangJapanese:           "✅ cc-connect の再起動が完了しました。",
		LangSpanish:            "✅ cc-connect se reinició correctamente.",
	},
	MsgRestartFailed: {
		LangEnglish:            "❌ Restart/activation failed: %s",
		LangChinese:            "❌ 重启或升级生效失败：%s",
		LangTraditionalChinese: "❌ 重啟或升級生效失敗：%s",
		LangJapanese:           "❌ 再起動または更新の適用に失敗しました: %s",
		LangSpanish:            "❌ Error al reiniciar o activar la actualización: %s",
	},
	MsgUpgradeActivated: {
		LangEnglish:            "✅ Update active: %s. The running instance has been verified.",
		LangChinese:            "✅ 升级已生效：%s。运行实例已核验。",
		LangTraditionalChinese: "✅ 升級已生效：%s。執行個體已核驗。",
		LangJapanese:           "✅ 更新を適用しました: %s。実行中のインスタンスを確認しました。",
		LangSpanish:            "✅ Actualización activa: %s. Instancia en ejecución verificada.",
	},
	MsgUpgradeChecking: {
		LangEnglish:            "🔍 Checking for updates...",
		LangChinese:            "🔍 正在检查更新...",
		LangTraditionalChinese: "🔍 正在檢查更新...",
		LangJapanese:           "🔍 アップデートを確認中...",
		LangSpanish:            "🔍 Buscando actualizaciones...",
	},
	MsgUpgradeUsage: {
		LangEnglish:            "Usage: `/upgrade` checks for updates; `/upgrade confirm` installs the available update; `/upgrade <URL>` installs from a Release page or archive link. Mirrors must match a published release in the configured repository.",
		LangChinese:            "用法：`/upgrade` 检查更新；`/upgrade confirm` 安装可用更新；`/upgrade <链接>` 从 Release 页面或安装包链接升级。镜像文件须与当前更新仓库的已发布版本一致。",
		LangTraditionalChinese: "用法：`/upgrade` 檢查更新；`/upgrade confirm` 安裝可用更新；`/upgrade <連結>` 從 Release 頁面或安裝包連結升級。鏡像檔案須與目前更新儲存庫的已發布版本一致。",
		LangJapanese:           "使い方: `/upgrade` で更新を確認、`/upgrade confirm` で更新をインストール、`/upgrade <URL>` でリリースページまたはアーカイブから更新します。ミラーのファイルは設定されたリポジトリの公開済みリリースと一致する必要があります。",
		LangSpanish:            "Uso: `/upgrade` busca actualizaciones; `/upgrade confirm` instala la actualización disponible; `/upgrade <URL>` instala desde una página de Release o un archivo. El espejo debe coincidir con una versión publicada en el repositorio configurado.",
	},
	MsgUpgradeURLChecking: {
		LangEnglish:            "⬇️ Downloading and verifying the linked release...",
		LangChinese:            "⬇️ 正在下载并校验链接指定的版本...",
		LangTraditionalChinese: "⬇️ 正在下載並驗證連結指定的版本...",
		LangJapanese:           "⬇️ リンク先のリリースをダウンロードして検証しています...",
		LangSpanish:            "⬇️ Descargando y verificando la versión del enlace...",
	},
	MsgUpgradeUpToDate: {
		LangEnglish:            "✅ Already up to date (%s)",
		LangChinese:            "✅ 已是最新版本 (%s)",
		LangTraditionalChinese: "✅ 已是最新版本 (%s)",
		LangJapanese:           "✅ 最新バージョンです (%s)",
		LangSpanish:            "✅ Ya está actualizado (%s)",
	},
	MsgUpgradeAvailable: {
		LangEnglish: "🆕 New version available!\n\n\n" +
			"Current: **%s**\n" +
			"Latest:  **%s**\n\n\n" +
			"%s\n\n\n" +
			"Run `/upgrade confirm` to install.",
		LangChinese: "🆕 发现新版本！\n\n\n" +
			"当前版本：**%s**\n" +
			"最新版本：**%s**\n\n\n" +
			"%s\n\n\n" +
			"执行 `/upgrade confirm` 进行更新。",
		LangTraditionalChinese: "🆕 發現新版本！\n\n\n" +
			"當前版本：**%s**\n" +
			"最新版本：**%s**\n\n\n" +
			"%s\n\n\n" +
			"執行 `/upgrade confirm` 進行更新。",
		LangJapanese: "🆕 新しいバージョンがあります！\n\n\n" +
			"現在: **%s**\n" +
			"最新: **%s**\n\n\n" +
			"%s\n\n" +
			"`/upgrade confirm` でインストール。",
		LangSpanish: "🆕 ¡Nueva versión disponible!\n\n\n" +
			"Actual: **%s**\n" +
			"Última: **%s**\n\n\n" +
			"%s\n\n\n" +
			"Ejecute `/upgrade confirm` para instalar.",
	},
	MsgUpgradeDownloading: {
		LangEnglish:            "⬇️ Downloading %s ...",
		LangChinese:            "⬇️ 正在下载 %s ...",
		LangTraditionalChinese: "⬇️ 正在下載 %s ...",
		LangJapanese:           "⬇️ ダウンロード中 %s ...",
		LangSpanish:            "⬇️ Descargando %s ...",
	},
	MsgUpgradeSuccess: {
		LangEnglish:            "📦 **%s** installed on disk. Restarting; activation is not yet confirmed...",
		LangChinese:            "📦 **%s** 已安装到磁盘。正在重启，尚未确认升级生效...",
		LangTraditionalChinese: "📦 **%s** 已安裝到磁碟。正在重啟，尚未確認升級生效...",
		LangJapanese:           "📦 **%s** をディスクにインストールしました。再起動して適用を確認します...",
		LangSpanish:            "📦 **%s** instalado en disco. Reiniciando; activación pendiente...",
	},
	MsgUpgradeDevBuild: {
		LangEnglish:            "⚠️ Running a dev build — version check is not available. Please build from source or install a release version.",
		LangChinese:            "⚠️ 当前为开发版本，无法检查更新。请从源码构建或安装正式发布版本。",
		LangTraditionalChinese: "⚠️ 當前為開發版本，無法檢查更新。請從源碼構建或安裝正式發佈版本。",
		LangJapanese:           "⚠️ 開発ビルドのため、バージョン確認ができません。ソースからビルドするか、リリース版をインストールしてください。",
		LangSpanish:            "⚠️ Compilación de desarrollo — la verificación de versión no está disponible. Compile desde el código fuente o instale una versión publicada.",
	},
	MsgWebNotSupported: {
		LangEnglish:            "⚠️ Web admin is not available in this build. Rebuild without the `no_web` tag to enable it.",
		LangChinese:            "⚠️ 当前版本未包含 Web 管理后台。请去掉 `no_web` 标签重新编译以启用。",
		LangTraditionalChinese: "⚠️ 目前版本未包含 Web 管理後台。請移除 `no_web` 標籤重新編譯以啟用。",
		LangJapanese:           "⚠️ このビルドにはWeb管理画面が含まれていません。`no_web` タグなしで再ビルドしてください。",
		LangSpanish:            "⚠️ La administración web no está incluida en esta compilación. Recompile sin la etiqueta `no_web`.",
	},
	MsgWebNotEnabled: {
		LangEnglish:            "ℹ️ Web admin is not enabled.\n\nUse `/web setup` to configure and enable it.",
		LangChinese:            "ℹ️ Web 管理后台未启用。\n\n使用 `/web setup` 配置并启用。",
		LangTraditionalChinese: "ℹ️ Web 管理後台未啟用。\n\n使用 `/web setup` 設定並啟用。",
		LangJapanese:           "ℹ️ Web管理画面は有効になっていません。\n\n`/web setup` で設定して有効にしてください。",
		LangSpanish:            "ℹ️ La administración web no está habilitada.\n\nUsa `/web setup` para configurarla.",
	},
	MsgWebSetupSuccess: {
		LangEnglish: "✅ Web admin configured!\n\n" +
			"🌐 URL: %s\n🔑 Token: `%s`\n\n" +
			"Open the URL in your browser and use the token to log in.",
		LangChinese: "✅ Web 管理后台配置完成！\n\n" +
			"🌐 地址：%s\n🔑 令牌：`%s`\n\n" +
			"在浏览器打开地址，使用令牌登录。",
		LangTraditionalChinese: "✅ Web 管理後台設定完成！\n\n" +
			"🌐 網址：%s\n🔑 權杖：`%s`\n\n" +
			"在瀏覽器開啟網址，使用權杖登入。",
		LangJapanese: "✅ Web管理画面の設定が完了しました！\n\n" +
			"🌐 URL: %s\n🔑 トークン: `%s`\n\n" +
			"ブラウザでURLを開き、トークンでログインしてください。",
		LangSpanish: "✅ Administración web configurada!\n\n" +
			"🌐 URL: %s\n🔑 Token: `%s`\n\n" +
			"Abre la URL en tu navegador y usa el token para iniciar sesión.",
	},
	MsgWebNeedRestart: {
		LangEnglish:            "🔄 Restart the service with `/restart` to activate the web admin.",
		LangChinese:            "🔄 请使用 `/restart` 重启服务以激活 Web 管理后台。",
		LangTraditionalChinese: "🔄 請使用 `/restart` 重新啟動服務以啟動 Web 管理後台。",
		LangJapanese:           "🔄 `/restart` でサービスを再起動して、Web管理画面を有効にしてください。",
		LangSpanish:            "🔄 Reinicia el servicio con `/restart` para activar la administración web.",
	},
	MsgWebStatus: {
		LangEnglish:            "🌐 **Web Admin**\n\nURL: %s",
		LangChinese:            "🌐 **Web 管理后台**\n\n地址：%s",
		LangTraditionalChinese: "🌐 **Web 管理後台**\n\n網址：%s",
		LangJapanese:           "🌐 **Web管理画面**\n\nURL: %s",
		LangSpanish:            "🌐 **Administración Web**\n\nURL: %s",
	},
	MsgAliasEmpty: {
		LangEnglish:            "No aliases configured. Use `/alias add <trigger> <command>` to create one.",
		LangChinese:            "暂无别名配置。使用 `/alias add <触发词> <命令>` 创建别名。",
		LangTraditionalChinese: "尚無別名配置。使用 `/alias add <觸發詞> <命令>` 建立別名。",
		LangJapanese:           "エイリアスは設定されていません。`/alias add <トリガー> <コマンド>` で作成してください。",
		LangSpanish:            "No hay alias configurados. Use `/alias add <trigger> <comando>` para crear uno.",
	},
	MsgAliasListHeader: {
		LangEnglish:            "📎 Aliases (%d)",
		LangChinese:            "📎 命令别名 (%d)",
		LangTraditionalChinese: "📎 命令別名 (%d)",
		LangJapanese:           "📎 エイリアス (%d)",
		LangSpanish:            "📎 Alias (%d)",
	},
	MsgAliasAdded: {
		LangEnglish:            "✅ Alias added: %s → %s",
		LangChinese:            "✅ 别名已添加：%s → %s",
		LangTraditionalChinese: "✅ 別名已新增：%s → %s",
		LangJapanese:           "✅ エイリアス追加：%s → %s",
		LangSpanish:            "✅ Alias añadido: %s → %s",
	},
	MsgAliasDeleted: {
		LangEnglish:            "✅ Alias removed: %s",
		LangChinese:            "✅ 别名已删除：%s",
		LangTraditionalChinese: "✅ 別名已刪除：%s",
		LangJapanese:           "✅ エイリアス削除：%s",
		LangSpanish:            "✅ Alias eliminado: %s",
	},
	MsgAliasNotFound: {
		LangEnglish:            "❌ Alias `%s` not found.",
		LangChinese:            "❌ 别名 `%s` 不存在。",
		LangTraditionalChinese: "❌ 別名 `%s` 不存在。",
		LangJapanese:           "❌ エイリアス `%s` が見つかりません。",
		LangSpanish:            "❌ Alias `%s` no encontrado.",
	},
	MsgAliasUsage: {
		LangEnglish:            "Usage:\n  `/alias` — list all aliases\n  `/alias add <trigger> <command>` — add alias\n  `/alias del <trigger>` — remove alias\n\nExample: `/alias add 帮助 /help`",
		LangChinese:            "用法：\n  `/alias` — 列出所有别名\n  `/alias add <触发词> <命令>` — 添加别名\n  `/alias del <触发词>` — 删除别名\n\n示例：`/alias add 帮助 /help`",
		LangTraditionalChinese: "用法：\n  `/alias` — 列出所有別名\n  `/alias add <觸發詞> <命令>` — 新增別名\n  `/alias del <觸發詞>` — 刪除別名\n\n範例：`/alias add 幫助 /help`",
		LangJapanese:           "使い方：\n  `/alias` — エイリアス一覧\n  `/alias add <トリガー> <コマンド>` — 追加\n  `/alias del <トリガー>` — 削除\n\n例: `/alias add ヘルプ /help`",
		LangSpanish:            "Uso:\n  `/alias` — listar aliases\n  `/alias add <trigger> <comando>` — añadir alias\n  `/alias del <trigger>` — eliminar alias\n\nEjemplo: `/alias add ayuda /help`",
	},
	MsgNewSessionCreated: {
		LangEnglish:            "✅ New session created",
		LangChinese:            "✅ 新会话已创建",
		LangTraditionalChinese: "✅ 新會話已建立",
		LangJapanese:           "✅ 新しいセッションを作成しました",
		LangSpanish:            "✅ Nueva sesión creada",
	},
	MsgNewSessionCreatedName: {
		LangEnglish:            "✅ New session created: **%s**",
		LangChinese:            "✅ 新会话已创建：**%s**",
		LangTraditionalChinese: "✅ 新會話已建立：**%s**",
		LangJapanese:           "✅ 新しいセッションを作成しました：**%s**",
		LangSpanish:            "✅ Nueva sesión creada: **%s**",
	},
	MsgSessionAutoResetIdle: {
		LangEnglish:            "⏰ Session auto-reset after %d minute(s) of inactivity.",
		LangChinese:            "⏰ 因空闲超过 %d 分钟，已自动切换到新会话。",
		LangTraditionalChinese: "⏰ 因閒置超過 %d 分鐘，已自動切換到新會話。",
		LangJapanese:           "⏰ %d 分以上操作がなかったため、新しいセッションに自動切り替えました。",
		LangSpanish:            "⏰ La sesión se reinició automáticamente tras %d minuto(s) de inactividad.",
	},
	MsgSessionClosingGraceful: {
		LangEnglish:            "⏳ Wrapping up your previous session (usually a few seconds, up to 2 minutes). Your new session will start automatically.",
		LangChinese:            "⏳ 正在结束上一个会话（通常几秒钟，最多2分钟）。新会话将自动启动。",
		LangTraditionalChinese: "⏳ 正在結束上一個會話（通常幾秒鐘，最多2分鐘）。新會話將自動啟動。",
		LangJapanese:           "⏳ 前のセッションを終了中です（通常は数秒、最大2分）。新しいセッションは自動的に開始されます。",
		LangSpanish:            "⏳ Cerrando la sesión anterior (normalmente unos segundos, hasta 2 minutos). La nueva sesión se iniciará automáticamente.",
	},
	MsgDeleteUsage: {
		LangEnglish:            "Usage: `/delete <number>` or `/delete 1,2,3` or `/delete 3-7` or `/delete 1,3-5,8`.\nUse `/list` to see session numbers.",
		LangChinese:            "用法：`/delete <序号>`，或 `/delete 1,2,3`，或 `/delete 3-7`，或 `/delete 1,3-5,8`。\n使用 `/list` 查看会话序号。",
		LangTraditionalChinese: "用法：`/delete <序號>`，或 `/delete 1,2,3`，或 `/delete 3-7`，或 `/delete 1,3-5,8`。\n使用 `/list` 查看會話序號。",
		LangJapanese:           "使い方：`/delete <番号>`、または `/delete 1,2,3`、または `/delete 3-7`、または `/delete 1,3-5,8`。\n`/list` で番号を確認できます。",
		LangSpanish:            "Uso: `/delete <número>` o `/delete 1,2,3` o `/delete 3-7` o `/delete 1,3-5,8`.\nUse `/list` para ver los números.",
	},
	MsgDeleteSuccess: {
		LangEnglish:            "🗑️ Session deleted: %s",
		LangChinese:            "🗑️ 会话已删除：%s",
		LangTraditionalChinese: "🗑️ 會話已刪除：%s",
		LangJapanese:           "🗑️ セッション削除：%s",
		LangSpanish:            "🗑️ Sesión eliminada: %s",
	},
	MsgSwitchSuccess: {
		LangEnglish:            "✅ Switched to: %s (%s, %d msgs)",
		LangChinese:            "✅ 已切换到：%s（%s，%d 条消息）",
		LangTraditionalChinese: "✅ 已切換到：%s（%s，%d 則訊息）",
		LangJapanese:           "✅ 切り替え：%s（%s、%d件）",
		LangSpanish:            "✅ Cambiado a: %s (%s, %d mensajes)",
	},
	MsgSwitchNoMatch: {
		LangEnglish:            "❌ No session matching %q",
		LangChinese:            "❌ 没有找到匹配 %q 的会话",
		LangTraditionalChinese: "❌ 沒有找到匹配 %q 的會話",
		LangJapanese:           "❌ %q に一致するセッションが見つかりません",
		LangSpanish:            "❌ No hay sesión que coincida con %q",
	},
	MsgSwitchNoSession: {
		LangEnglish:            "❌ No session #%d",
		LangChinese:            "❌ 没有第 %d 个会话",
		LangTraditionalChinese: "❌ 沒有第 %d 個會話",
		LangJapanese:           "❌ セッション #%d が見つかりません",
		LangSpanish:            "❌ No hay sesión #%d",
	},
	MsgCommandTimeout: {
		LangEnglish:            "⏰ Command timed out (60s): `%s`",
		LangChinese:            "⏰ 命令超时 (60秒): `%s`",
		LangTraditionalChinese: "⏰ 命令逾時 (60秒): `%s`",
		LangJapanese:           "⏰ コマンドがタイムアウトしました (60秒): `%s`",
		LangSpanish:            "⏰ Comando agotado (60s): `%s`",
	},
	MsgDeleteActiveDenied: {
		LangEnglish:            "❌ Cannot delete the currently active session. Switch to another session first.",
		LangChinese:            "❌ 不能删除当前活跃会话，请先切换到其他会话。",
		LangTraditionalChinese: "❌ 不能刪除當前活躍會話，請先切換到其他會話。",
		LangJapanese:           "❌ 現在アクティブなセッションは削除できません。先に別のセッションに切り替えてください。",
		LangSpanish:            "❌ No se puede eliminar la sesión activa. Cambie a otra sesión primero.",
	},
	MsgDeleteNotSupported: {
		LangEnglish:            "❌ This agent does not support session deletion.",
		LangChinese:            "❌ 当前 Agent 不支持删除会话。",
		LangTraditionalChinese: "❌ 當前 Agent 不支持刪除會話。",
		LangJapanese:           "❌ このエージェントはセッション削除をサポートしていません。",
		LangSpanish:            "❌ Este agente no admite la eliminación de sesiones.",
	},
	MsgDeleteModeTitle: {
		LangEnglish:            "Delete Sessions",
		LangChinese:            "删除会话",
		LangTraditionalChinese: "刪除會話",
		LangJapanese:           "セッション削除",
		LangSpanish:            "Eliminar sesiones",
	},
	MsgDeleteModeSelect: {
		LangEnglish:            "Select",
		LangChinese:            "选择",
		LangTraditionalChinese: "選擇",
		LangJapanese:           "選択",
		LangSpanish:            "Seleccionar",
	},
	MsgDeleteModeSelected: {
		LangEnglish:            "Selected",
		LangChinese:            "已选",
		LangTraditionalChinese: "已選",
		LangJapanese:           "選択済み",
		LangSpanish:            "Seleccionado",
	},
	MsgDeleteModeSelectedCount: {
		LangEnglish:            "%d selected",
		LangChinese:            "已选 %d 项",
		LangTraditionalChinese: "已選 %d 項",
		LangJapanese:           "%d 件を選択中",
		LangSpanish:            "%d seleccionadas",
	},
	MsgDeleteModeDeleteSelected: {
		LangEnglish:            "Delete Selected",
		LangChinese:            "删除已选",
		LangTraditionalChinese: "刪除已選",
		LangJapanese:           "選択項目を削除",
		LangSpanish:            "Eliminar seleccionadas",
	},
	MsgDeleteModeCancel: {
		LangEnglish:            "Cancel",
		LangChinese:            "取消",
		LangTraditionalChinese: "取消",
		LangJapanese:           "キャンセル",
		LangSpanish:            "Cancelar",
	},
	MsgDeleteModeConfirmTitle: {
		LangEnglish:            "Confirm Delete",
		LangChinese:            "确认删除",
		LangTraditionalChinese: "確認刪除",
		LangJapanese:           "削除確認",
		LangSpanish:            "Confirmar eliminación",
	},
	MsgDeleteModeConfirmButton: {
		LangEnglish:            "Confirm Delete",
		LangChinese:            "确认删除",
		LangTraditionalChinese: "確認刪除",
		LangJapanese:           "削除を確認",
		LangSpanish:            "Confirmar eliminación",
	},
	MsgDeleteModeBackButton: {
		LangEnglish:            "Back",
		LangChinese:            "返回继续选择",
		LangTraditionalChinese: "返回繼續選擇",
		LangJapanese:           "選択に戻る",
		LangSpanish:            "Volver",
	},
	MsgDeleteModeEmptySelection: {
		LangEnglish:            "Select at least one session.",
		LangChinese:            "请至少选择一个会话。",
		LangTraditionalChinese: "請至少選擇一個會話。",
		LangJapanese:           "少なくとも 1 つのセッションを選択してください。",
		LangSpanish:            "Seleccione al menos una sesión.",
	},
	MsgDeleteModeResultTitle: {
		LangEnglish:            "Delete Result",
		LangChinese:            "删除结果",
		LangTraditionalChinese: "刪除結果",
		LangJapanese:           "削除結果",
		LangSpanish:            "Resultado de eliminación",
	},
	MsgDeleteModeDeletingTitle: {
		LangEnglish:            "Deleting Sessions...",
		LangChinese:            "正在删除会话...",
		LangTraditionalChinese: "正在刪除會話...",
		LangJapanese:           "セッションを削除中...",
		LangSpanish:            "Eliminando sesiones...",
	},
	MsgDeleteModeDeletingBody: {
		LangEnglish:            "Deleting %d session(s), please wait...",
		LangChinese:            "正在删除 %d 个会话，请稍候...",
		LangTraditionalChinese: "正在刪除 %d 個會話，請稍候...",
		LangJapanese:           "%d 件のセッションを削除中、お待ちください...",
		LangSpanish:            "Eliminando %d sesión(es), por favor espere...",
	},
	MsgDeleteModeMissingSession: {
		LangEnglish:            "❌ Missing selected session: %s",
		LangChinese:            "❌ 已选会话不存在：%s",
		LangTraditionalChinese: "❌ 已選會話不存在：%s",
		LangJapanese:           "❌ 選択したセッションが見つかりません: %s",
		LangSpanish:            "❌ Falta la sesión seleccionada: %s",
	},
	MsgBannedWordBlocked: {
		LangEnglish:            "⚠️ Your message was blocked because it contains a prohibited word.",
		LangChinese:            "⚠️ 消息已被拦截，包含违禁词。",
		LangTraditionalChinese: "⚠️ 訊息已被攔截，包含違禁詞。",
		LangJapanese:           "⚠️ 禁止ワードが含まれているため、メッセージがブロックされました。",
		LangSpanish:            "⚠️ Su mensaje fue bloqueado porque contiene una palabra prohibida.",
	},
	MsgCommandDisabled: {
		LangEnglish:            "🚫 Command `%s` is disabled for this project.",
		LangChinese:            "🚫 命令 `%s` 在当前项目中已被禁用。",
		LangTraditionalChinese: "🚫 命令 `%s` 在當前專案中已被停用。",
		LangJapanese:           "🚫 コマンド `%s` はこのプロジェクトで無効化されています。",
		LangSpanish:            "🚫 El comando `%s` está deshabilitado para este proyecto.",
	},
	MsgAdminRequired: {
		LangEnglish:            "🔒 Command `%s` requires admin privilege. Set `admin_from` in config to authorize users.",
		LangChinese:            "🔒 命令 `%s` 需要管理员权限。请在配置中设置 `admin_from` 来授权用户。",
		LangTraditionalChinese: "🔒 命令 `%s` 需要管理員權限。請在配置中設定 `admin_from` 來授權使用者。",
		LangJapanese:           "🔒 コマンド `%s` には管理者権限が必要です。設定で `admin_from` を設定してユーザーを承認してください。",
		LangSpanish:            "🔒 El comando `%s` requiere privilegios de administrador. Configure `admin_from` en la configuración.",
	},
	MsgRateLimited: {
		LangEnglish:            "⏳ You are sending messages too fast. Please wait a moment.",
		LangChinese:            "⏳ 消息发送过快，请稍后再试。",
		LangTraditionalChinese: "⏳ 訊息發送過快，請稍後再試。",
		LangJapanese:           "⏳ メッセージの送信が速すぎます。しばらくお待ちください。",
		LangSpanish:            "⏳ Estás enviando mensajes demasiado rápido. Espera un momento.",
	},
	MsgPsSent: {
		LangEnglish:            "✅ P.S. delivered.",
		LangChinese:            "✅ P.S. 已送达。",
		LangTraditionalChinese: "✅ P.S. 已送達。",
		LangJapanese:           "✅ P.S. を送信しました。",
		LangSpanish:            "✅ P.S. entregado.",
	},
	MsgPsSendFailed: {
		LangEnglish:            "❌ Failed to deliver P.S.",
		LangChinese:            "❌ P.S. 发送失败。",
		LangTraditionalChinese: "❌ P.S. 傳送失敗。",
		LangJapanese:           "❌ P.S. の送信に失敗しました。",
		LangSpanish:            "❌ Error al entregar el P.S.",
	},
	MsgPsEmpty: {
		LangEnglish:            "Usage: `/ps <message>`",
		LangChinese:            "用法：`/ps <消息>`",
		LangTraditionalChinese: "用法：`/ps <訊息>`",
		LangJapanese:           "使い方：`/ps <メッセージ>`",
		LangSpanish:            "Uso: `/ps <mensaje>`",
	},
	MsgPsNoSession: {
		LangEnglish:            "No task is currently running.",
		LangChinese:            "当前没有正在执行的任务。",
		LangTraditionalChinese: "目前沒有正在執行的任務。",
		LangJapanese:           "現在実行中のタスクはありません。",
		LangSpanish:            "No hay ninguna tarea en ejecución.",
	},
	MsgWhoamiTitle: {
		LangEnglish:            "🪪 **Your Identity**",
		LangChinese:            "🪪 **你的身份信息**",
		LangTraditionalChinese: "🪪 **你的身分資訊**",
		LangJapanese:           "🪪 **あなたの身元情報**",
		LangSpanish:            "🪪 **Tu identidad**",
	},
	MsgWhoamiCardTitle: {
		LangEnglish:            "Your Identity",
		LangChinese:            "你的身份信息",
		LangTraditionalChinese: "你的身分資訊",
		LangJapanese:           "あなたの身元情報",
		LangSpanish:            "Tu identidad",
	},
	MsgWhoamiName: {
		LangEnglish:            "Name",
		LangChinese:            "名称",
		LangTraditionalChinese: "名稱",
		LangJapanese:           "名前",
		LangSpanish:            "Nombre",
	},
	MsgWhoamiPlatform: {
		LangEnglish:            "Platform",
		LangChinese:            "平台",
		LangTraditionalChinese: "平台",
		LangJapanese:           "プラットフォーム",
		LangSpanish:            "Plataforma",
	},
	MsgWhoamiUsage: {
		LangEnglish:            "💡 Use the `User ID` above for `allow_from` and `admin_from` in your `config.toml`.",
		LangChinese:            "💡 可将上方 `User ID` 填入 `config.toml` 的 `allow_from` 或 `admin_from` 中。",
		LangTraditionalChinese: "💡 可將上方 `User ID` 填入 `config.toml` 的 `allow_from` 或 `admin_from` 中。",
		LangJapanese:           "💡 上記の `User ID` を `config.toml` の `allow_from` や `admin_from` に設定してください。",
		LangSpanish:            "💡 Usa el `User ID` de arriba para `allow_from` y `admin_from` en tu `config.toml`.",
	},
	MsgRelayNoBinding: {
		LangEnglish: "No relay binding in this chat.\nUse `/bind <project>` to bind another bot.\nThe <project> is the project name from your config.toml.",
		LangChinese: "当前群聊没有中继绑定。\n使用 `/bind <项目名>` 绑定另一个机器人。\n<项目名> 是 config.toml 中 [[projects]] 的 name 字段。",
	},
	MsgRelayBound: {
		LangEnglish: "Current relay binding: %s",
		LangChinese: "当前中继绑定: %s",
	},
	MsgRelayUsage: {
		LangEnglish: "Usage:\n  /bind <project>  — bind with another bot in this group\n  /bind remove     — remove binding\n  /bind            — show current binding\n\n<project> is the project name from config.toml [[projects]].",
		LangChinese: "用法:\n  /bind <项目名>  — 绑定群聊中的另一个机器人\n  /bind remove    — 解除绑定\n  /bind           — 查看当前绑定\n\n<项目名> 是 config.toml 中 [[projects]] 的 name 字段。",
	},
	MsgRelayNotAvailable: {
		LangEnglish: "Relay is not available. Make sure you have multiple projects configured.",
		LangChinese: "中继功能不可用。请确保配置了多个项目。",
	},
	MsgRelayUnbound: {
		LangEnglish: "Relay binding removed.",
		LangChinese: "中继绑定已解除。",
	},
	MsgRelayBindSelf: {
		LangEnglish: "Cannot bind to yourself. Specify a different project.",
		LangChinese: "不能绑定自己，请指定另一个项目。",
	},
	MsgRelayNotFound: {
		LangEnglish: "Project %q not found. Available projects: %s",
		LangChinese: "项目 %q 不存在。可用的项目: %s",
	},
	MsgRelayNoTarget: {
		LangEnglish: "Project %q not found. No other projects are configured.",
		LangChinese: "项目 %q 不存在。没有配置其他项目。",
	},
	MsgRelayBindRemoved: {
		LangEnglish:            "✅ Removed %s from binding",
		LangChinese:            "✅ 已从绑定中移除 %s",
		LangTraditionalChinese: "✅ 已從綁定中移除 %s",
		LangJapanese:           "✅ %s をバインドから削除しました",
		LangSpanish:            "✅ Eliminado %s del enlace",
	},
	MsgRelayBindNotFound: {
		LangEnglish:            "❌ %s is not bound or binding does not exist",
		LangChinese:            "❌ %s 未绑定或绑定不存在",
		LangTraditionalChinese: "❌ %s 未綁定或綁定不存在",
		LangJapanese:           "❌ %s はバインドされていないか、バインドが存在しません",
		LangSpanish:            "❌ %s no está vinculado o el enlace no existe",
	},
	MsgRelayBindSuccess: {
		LangEnglish:            "✅ Bind successful! Current group bound: %s\n\nYou can now ask this bot to communicate with %s.\nExample: \"Ask %s about ...\"",
		LangChinese:            "✅ 绑定成功！当前群组已绑定: %s\n\n你现在可以让本机器人去询问 %s。\n示例：\"帮我问一下 %s ...\"",
		LangTraditionalChinese: "✅ 綁定成功！當前群組已綁定: %s\n\n你現在可以讓本機器人去詢問 %s。\n示例：\"幫我問一下 %s ...\"",
		LangJapanese:           "✅ バインド成功！現在のグループ: %s\n\nこのボットに %s への問い合わせを依頼できます。\n例：「%s に...を聞いて」",
		LangSpanish:            "✅ ¡Enlace exitoso! Grupo actual: %s\n\nAhora puede pedir a este bot que consulte a %s.\nEjemplo: \"Pregunta a %s sobre ...\"",
	},
	MsgRelaySetupHint: {
		LangEnglish:            "\n\n⚠️ This agent does not auto-inject cc-connect instructions.\nPlease run `/bind setup` or `/cron setup` to write instructions to %s.",
		LangChinese:            "\n\n⚠️ 当前 agent 不会自动注入 cc-connect 指令。\n请运行 `/bind setup` 或 `/cron setup` 将指令写入 %s。",
		LangTraditionalChinese: "\n\n⚠️ 當前 agent 不會自動注入 cc-connect 指令。\n請執行 `/bind setup` 或 `/cron setup` 將指令寫入 %s。",
		LangJapanese:           "\n\n⚠️ このエージェントは cc-connect の指示を自動注入しません。\n`/bind setup` または `/cron setup` を実行して %s に指示を書き込んでください。",
		LangSpanish:            "\n\n⚠️ Este agente no inyecta automáticamente las instrucciones de cc-connect.\nEjecute `/bind setup` o `/cron setup` para escribirlas en %s.",
	},
	MsgRelaySetupOK: {
		LangEnglish:            "✅ cc-connect instructions written to %s\nThe agent can now use relay, cron, and attachment send-back.",
		LangChinese:            "✅ cc-connect 指令已写入 %s\nagent 现在可以使用中继、定时任务和附件回传功能了。",
		LangTraditionalChinese: "✅ cc-connect 指令已寫入 %s\nagent 現在可以使用中繼、定時任務和附件回傳功能了。",
		LangJapanese:           "✅ cc-connect の指示を %s に書き込みました。\nエージェントがリレー、cron、添付ファイル返送を使えるようになりました。",
		LangSpanish:            "✅ Instrucciones de cc-connect escritas en %s\nEl agente ahora puede usar relay, cron y reenvío de adjuntos.",
	},
	MsgRelaySetupExists: {
		LangEnglish:            "ℹ️ cc-connect instructions already exist in %s — no changes made.",
		LangChinese:            "ℹ️ cc-connect 指令已存在于 %s 中，无需重复写入。",
		LangTraditionalChinese: "ℹ️ cc-connect 指令已存在於 %s 中，無需重複寫入。",
		LangJapanese:           "ℹ️ cc-connect の指示は既に %s に存在します。変更はありません。",
		LangSpanish:            "ℹ️ Las instrucciones de cc-connect ya existen en %s — sin cambios.",
	},
	MsgRelaySetupNoMemory: {
		LangEnglish:            "❌ This agent does not support instruction files.",
		LangChinese:            "❌ 当前 agent 不支持指令文件。",
		LangTraditionalChinese: "❌ 當前 agent 不支持指令檔案。",
		LangJapanese:           "❌ このエージェントは指示ファイルをサポートしていません。",
		LangSpanish:            "❌ Este agente no soporta archivos de instrucciones.",
	},
	MsgSetupNative: {
		LangEnglish:            "✅ This agent natively supports cc-connect instructions — no setup needed.",
		LangChinese:            "✅ 当前 agent 已原生支持 cc-connect 指令，无需额外配置。",
		LangTraditionalChinese: "✅ 當前 agent 已原生支持 cc-connect 指令，無需額外配置。",
		LangJapanese:           "✅ このエージェントは cc-connect の指示をネイティブサポートしています。セットアップ不要です。",
		LangSpanish:            "✅ Este agente soporta nativamente las instrucciones de cc-connect — no se necesita configuración.",
	},
	MsgCronSetupOK: {
		LangEnglish:            "✅ cc-connect instructions written to %s\nThe agent can now use relay, cron, and attachment send-back.",
		LangChinese:            "✅ cc-connect 指令已写入 %s\nagent 现在可以使用中继、定时任务和附件回传功能了。",
		LangTraditionalChinese: "✅ cc-connect 指令已寫入 %s\nagent 現在可以使用中繼、定時任務和附件回傳功能了。",
		LangJapanese:           "✅ cc-connect の指示を %s に書き込みました。\nエージェントがリレー、cron、添付ファイル返送を使えるようになりました。",
		LangSpanish:            "✅ Instrucciones de cc-connect escritas en %s\nEl agente ahora puede usar relay, cron y reenvío de adjuntos.",
	},
	MsgSearchUsage: {
		LangEnglish:            "Usage: /search <keyword>\nSearch sessions by name or ID.",
		LangChinese:            "用法: /search <关键词>\n搜索会话名称或 ID。",
		LangTraditionalChinese: "用法: /search <關鍵詞>\n搜尋會話名稱或 ID。",
		LangJapanese:           "使い方: /search <キーワード>\nセッション名またはIDで検索。",
		LangSpanish:            "Uso: /search <palabra_clave>\nBuscar sesiones por nombre o ID.",
	},
	MsgSearchError: {
		LangEnglish:            "❌ Search error: %v",
		LangChinese:            "❌ 搜索失败: %v",
		LangTraditionalChinese: "❌ 搜尋失敗: %v",
		LangJapanese:           "❌ 検索エラー: %v",
		LangSpanish:            "❌ Error de búsqueda: %v",
	},
	MsgSearchNoResult: {
		LangEnglish:            "No sessions found matching %q",
		LangChinese:            "没有找到匹配 %q 的会话",
		LangTraditionalChinese: "沒有找到匹配 %q 的會話",
		LangJapanese:           "%q に一致するセッションが見つかりません",
		LangSpanish:            "No se encontraron sesiones que coincidan con %q",
	},
	MsgSearchResult: {
		LangEnglish:            "🔍 Found %d session(s) matching %q:",
		LangChinese:            "🔍 找到 %d 个匹配 %q 的会话:",
		LangTraditionalChinese: "🔍 找到 %d 個匹配 %q 的會話:",
		LangJapanese:           "🔍 %q に一致する %d 件のセッション:",
		LangSpanish:            "🔍 Se encontraron %d sesiones que coinciden con %q:",
	},
	MsgSearchHint: {
		LangEnglish:            "Use /switch <id> to switch to a session.",
		LangChinese:            "使用 /switch <id> 切换到对应会话。",
		LangTraditionalChinese: "使用 /switch <id> 切換到對應會話。",
		LangJapanese:           "/switch <id> でセッションを切り替え。",
		LangSpanish:            "Usa /switch <id> para cambiar a una sesión.",
	},
	// Builtin command descriptions
	MsgBuiltinCmdNew: {
		LangEnglish:            "Start a new session, arg: [name]",
		LangChinese:            "创建新会话，参数: [名称]",
		LangTraditionalChinese: "建立新會話，參數: [名稱]",
		LangJapanese:           "新しいセッションを開始、引数: [名前]",
		LangSpanish:            "Iniciar una nueva sesión, arg: [nombre]",
	},
	MsgBuiltinCmdList: {
		LangEnglish:            "List agent sessions",
		LangChinese:            "列出 Agent 会话列表",
		LangTraditionalChinese: "列出 Agent 會話列表",
		LangJapanese:           "エージェントセッション一覧",
		LangSpanish:            "Listar sesiones del agente",
	},
	MsgBuiltinCmdSearch: {
		LangEnglish:            "Search sessions by name or ID, arg: <keyword>",
		LangChinese:            "搜索会话名称或 ID，参数: <关键词>",
		LangTraditionalChinese: "搜尋會話名稱或 ID，參數: <關鍵詞>",
		LangJapanese:           "セッションを名前またはIDで検索、引数: <キーワード>",
		LangSpanish:            "Buscar sesiones por nombre o ID, arg: <palabra_clave>",
	},
	MsgBuiltinCmdSwitch: {
		LangEnglish:            "Resume a session by its list number, arg: <number>",
		LangChinese:            "按列表序号切换会话，参数: <序号>",
		LangTraditionalChinese: "按列表序號切換會話，參數: <序號>",
		LangJapanese:           "リスト番号でセッションを切り替え、引数: <番号>",
		LangSpanish:            "Reanudar sesión por su número en la lista, arg: <número>",
	},
	MsgBuiltinCmdDelete: {
		LangEnglish:            "Delete session(s) by list number, args: <number> | 1,2,3 | 3-7 | 1,3-5,8",
		LangChinese:            "按列表序号删除会话，参数: <序号> | 1,2,3 | 3-7 | 1,3-5,8",
		LangTraditionalChinese: "按列表序號刪除會話，參數: <序號> | 1,2,3 | 3-7 | 1,3-5,8",
		LangJapanese:           "リスト番号でセッションを削除、引数: <番号> | 1,2,3 | 3-7 | 1,3-5,8",
		LangSpanish:            "Eliminar sesión(es) por número de lista, args: <número> | 1,2,3 | 3-7 | 1,3-5,8",
	},
	MsgBuiltinCmdName: {
		LangEnglish:            "Name a session for easy identification, arg: [number] <text>",
		LangChinese:            "给会话命名，方便识别，参数: [序号] <名称>",
		LangTraditionalChinese: "為會話命名，方便辨識，參數: [序號] <名稱>",
		LangJapanese:           "セッションに名前を付ける、引数: [番号] <名前>",
		LangSpanish:            "Nombrar una sesión para fácil identificación, arg: [número] <texto>",
	},
	MsgBuiltinCmdCurrent: {
		LangEnglish:            "Show current active session",
		LangChinese:            "查看当前活跃会话",
		LangTraditionalChinese: "查看當前活躍會話",
		LangJapanese:           "現在のアクティブセッションを表示",
		LangSpanish:            "Mostrar sesión activa actual",
	},
	MsgBuiltinCmdHistory: {
		LangEnglish:            "Show last n messages, arg: [n] (default 10)",
		LangChinese:            "查看最近 n 条消息，参数: [n]（默认 10）",
		LangTraditionalChinese: "查看最近 n 條訊息，參數: [n]（預設 10）",
		LangJapanese:           "直近 n 件のメッセージを表示、引数: [n]（デフォルト 10）",
		LangSpanish:            "Mostrar últimos n mensajes, arg: [n] (por defecto 10)",
	},
	MsgBuiltinCmdProvider: {
		LangEnglish:            "Manage API providers, arg: [list|add|remove|switch|clear]",
		LangChinese:            "管理 API Provider，参数: [list|add|remove|switch|clear]",
		LangTraditionalChinese: "管理 API Provider，參數: [list|add|remove|switch|clear]",
		LangJapanese:           "API プロバイダ管理、引数: [list|add|remove|switch|clear]",
		LangSpanish:            "Gestionar proveedores API, arg: [list|add|remove|switch|clear]",
	},
	MsgBuiltinCmdMemory: {
		LangEnglish:            "View/edit agent memory files, arg: [add|global|global add]",
		LangChinese:            "查看/编辑 Agent 记忆文件，参数: [add|global|global add]",
		LangTraditionalChinese: "查看/編輯 Agent 記憶檔案，參數: [add|global|global add]",
		LangJapanese:           "エージェントメモリの表示/編集、引数: [add|global|global add]",
		LangSpanish:            "Ver/editar archivos de memoria del agente, arg: [add|global|global add]",
	},
	MsgBuiltinCmdAllow: {
		LangEnglish:            "Pre-allow a tool (next session), arg: <tool>",
		LangChinese:            "预授权工具（下次会话生效），参数: <工具名>",
		LangTraditionalChinese: "預授權工具（下次會話生效），參數: <工具名>",
		LangJapanese:           "ツールを事前許可（次のセッションで有効）、引数: <ツール>",
		LangSpanish:            "Pre-autorizar herramienta (próxima sesión), arg: <herramienta>",
	},
	MsgBuiltinCmdModel: {
		LangEnglish:            "View/switch model, arg: [name]",
		LangChinese:            "查看/切换模型，参数: [名称]",
		LangTraditionalChinese: "查看/切換模型，參數: [名稱]",
		LangJapanese:           "モデルの表示/切り替え、引数: [名前]",
		LangSpanish:            "Ver/cambiar modelo, arg: [nombre]",
	},
	MsgBuiltinCmdReasoning: {
		LangEnglish:            "View/switch reasoning effort, arg: [level]",
		LangChinese:            "查看/切换推理强度，参数: [等级]",
		LangTraditionalChinese: "查看/切換推理強度，參數: [等級]",
		LangJapanese:           "推論強度の表示/切り替え、引数: [レベル]",
		LangSpanish:            "Ver/cambiar esfuerzo de razonamiento, arg: [nivel]",
	},
	MsgBuiltinCmdMode: {
		LangEnglish:            "View/switch permission mode, arg: [name]",
		LangChinese:            "查看/切换权限模式，参数: [名称]",
		LangTraditionalChinese: "查看/切換權限模式，參數: [名稱]",
		LangJapanese:           "権限モードの表示/切り替え、引数: [名前]",
		LangSpanish:            "Ver/cambiar modo de permisos, arg: [nombre]",
	},
	MsgBuiltinCmdLang: {
		LangEnglish:            "View/switch language, arg: [en|zh|zh-TW|ja|es|auto]",
		LangChinese:            "查看/切换语言，参数: [en|zh|zh-TW|ja|es|auto]",
		LangTraditionalChinese: "查看/切換語言，參數: [en|zh|zh-TW|ja|es|auto]",
		LangJapanese:           "言語の表示/切り替え、引数: [en|zh|zh-TW|ja|es|auto]",
		LangSpanish:            "Ver/cambiar idioma, arg: [en|zh|zh-TW|ja|es|auto]",
	},
	MsgBuiltinCmdQuiet: {
		LangEnglish:            "Toggle thinking/tool progress, arg: [global]",
		LangChinese:            "开关思考和工具进度消息, 参数: [global]",
		LangTraditionalChinese: "開關思考和工具進度訊息, 參數: [global]",
		LangJapanese:           "思考/ツール進捗メッセージの表示切替, 引数: [global]",
		LangSpanish:            "Alternar mensajes de progreso, arg: [global]",
	},
	MsgBuiltinCmdCompress: {
		LangEnglish:            "Compress conversation context",
		LangChinese:            "压缩会话上下文",
		LangTraditionalChinese: "壓縮會話上下文",
		LangJapanese:           "会話コンテキストを圧縮",
		LangSpanish:            "Comprimir contexto de conversación",
	},
	MsgBuiltinCmdStop: {
		LangEnglish:            "Stop current execution",
		LangChinese:            "停止当前执行",
		LangTraditionalChinese: "停止當前執行",
		LangJapanese:           "現在の実行を停止",
		LangSpanish:            "Detener ejecución actual",
	},
	MsgBuiltinCmdCron: {
		LangEnglish:            "Manage scheduled tasks, arg: [add|list|exec|del|enable|disable]",
		LangChinese:            "管理定时任务，参数: [add|list|exec|del|enable|disable]",
		LangTraditionalChinese: "管理定時任務，參數: [add|list|exec|del|enable|disable]",
		LangJapanese:           "スケジュールタスク管理、引数: [add|list|exec|del|enable|disable]",
		LangSpanish:            "Gestionar tareas programadas, arg: [add|list|exec|del|enable|disable]",
	},
	MsgBuiltinCmdCommands: {
		LangEnglish:            "Manage custom slash commands, arg: [add|del]",
		LangChinese:            "管理自定义命令，参数: [add|del]",
		LangTraditionalChinese: "管理自訂命令，參數: [add|del]",
		LangJapanese:           "カスタムコマンド管理、引数: [add|del]",
		LangSpanish:            "Gestionar comandos personalizados, arg: [add|del]",
	},
	MsgBuiltinCmdAlias: {
		LangEnglish:            "Manage command aliases, arg: [add|del]",
		LangChinese:            "管理命令别名，参数: [add|del]",
		LangTraditionalChinese: "管理命令別名，參數: [add|del]",
		LangJapanese:           "コマンドエイリアス管理、引数: [add|del]",
		LangSpanish:            "Gestionar alias de comandos, arg: [add|del]",
	},
	MsgBuiltinCmdSkills: {
		LangEnglish:            "List agent skills (from SKILL.md)",
		LangChinese:            "列出 Agent Skills（来自 SKILL.md）",
		LangTraditionalChinese: "列出 Agent Skills（來自 SKILL.md）",
		LangJapanese:           "エージェントスキル一覧（SKILL.md から）",
		LangSpanish:            "Listar skills del agente (desde SKILL.md)",
	},
	MsgBuiltinCmdConfig: {
		LangEnglish:            "View/update runtime configuration, arg: [get|set|reload] [key] [value]",
		LangChinese:            "查看/修改运行时配置，参数: [get|set|reload] [键] [值]",
		LangTraditionalChinese: "查看/修改執行階段配置，參數: [get|set|reload] [鍵] [值]",
		LangJapanese:           "ランタイム設定の表示/変更、引数: [get|set|reload] [キー] [値]",
		LangSpanish:            "Ver/actualizar configuración en tiempo de ejecución, arg: [get|set|reload] [clave] [valor]",
	},
	MsgBuiltinCmdDoctor: {
		LangEnglish:            "Run system diagnostics",
		LangChinese:            "运行系统诊断",
		LangTraditionalChinese: "執行系統診斷",
		LangJapanese:           "システム診断を実行",
		LangSpanish:            "Ejecutar diagnósticos del sistema",
	},
	MsgBuiltinCmdUpgrade: {
		LangEnglish:            "Check for updates and self-update",
		LangChinese:            "检查更新并自动升级",
		LangTraditionalChinese: "檢查更新並自動升級",
		LangJapanese:           "アップデートを確認して自動更新",
		LangSpanish:            "Buscar actualizaciones y auto-actualizar",
	},
	MsgBuiltinCmdRestart: {
		LangEnglish:            "Restart cc-connect service",
		LangChinese:            "重启 cc-connect 服务",
		LangTraditionalChinese: "重啟 cc-connect 服務",
		LangJapanese:           "cc-connect サービスを再起動",
		LangSpanish:            "Reiniciar el servicio cc-connect",
	},
	MsgBuiltinCmdStatus: {
		LangEnglish:            "Show system status",
		LangChinese:            "查看系统状态",
		LangTraditionalChinese: "查看系統狀態",
		LangJapanese:           "システム状態を表示",
		LangSpanish:            "Mostrar estado del sistema",
	},
	"sum": {LangEnglish: "View token and turn summary", LangChinese: "查看用量统计", LangTraditionalChinese: "查看用量統計", LangJapanese: "使用量集計", LangSpanish: "Resumen de uso"},
	MsgBuiltinCmdUsage: {
		LangEnglish:            "Show account/model quota usage",
		LangChinese:            "查看账号/模型限额使用情况",
		LangTraditionalChinese: "查看帳號/模型限額使用情況",
		LangJapanese:           "アカウント/モデル使用量を表示",
		LangSpanish:            "Mostrar uso de cuota de cuenta/modelo",
	},
	MsgBuiltinCmdVersion: {
		LangEnglish:            "Show cc-connect version",
		LangChinese:            "查看 cc-connect 版本",
		LangTraditionalChinese: "查看 cc-connect 版本",
		LangJapanese:           "cc-connect のバージョンを表示",
		LangSpanish:            "Mostrar versión de cc-connect",
	},
	MsgBuiltinCmdHelp: {
		LangEnglish:            "Show this help",
		LangChinese:            "显示此帮助",
		LangTraditionalChinese: "顯示此說明",
		LangJapanese:           "このヘルプを表示",
		LangSpanish:            "Mostrar esta ayuda",
	},
	MsgBuiltinCmdBind: {
		LangEnglish:            "Bind current session to a target, arg: <target>",
		LangChinese:            "绑定当前会话到目标，参数: <目标>",
		LangTraditionalChinese: "綁定當前會話到目標，參數: <目標>",
		LangJapanese:           "現在のセッションをターゲットにバインド、引数: <ターゲット>",
		LangSpanish:            "Vincular sesión actual a un objetivo, arg: <objetivo>",
	},
	MsgBuiltinCmdShell: {
		LangEnglish:            "Run a shell command, arg: <command>",
		LangChinese:            "执行 Shell 命令，参数: <命令>",
		LangTraditionalChinese: "執行 Shell 命令，參數: <命令>",
		LangJapanese:           "シェルコマンドを実行、引数: <コマンド>",
		LangSpanish:            "Ejecutar un comando shell, arg: <comando>",
	},
	MsgBuiltinCmdDir: {
		LangEnglish:            "Show, switch, or reset agent working directory, arg: <path>",
		LangChinese:            "查看、切换或重置 Agent 工作目录，参数: <路径>",
		LangTraditionalChinese: "查看、切換或重置 Agent 工作目錄，參數: <路徑>",
		LangJapanese:           "エージェントの作業ディレクトリを表示/変更/リセット、引数: <パス>",
		LangSpanish:            "Ver, cambiar o restablecer el directorio de trabajo del agente, arg: <ruta>",
	},
	MsgBuiltinCmdDiff: {
		LangEnglish:            "Generate git diff as HTML file, arg: [target]",
		LangChinese:            "生成 git diff 并以 HTML 文件发送，参数: [目标]",
		LangTraditionalChinese: "產生 git diff 並以 HTML 檔案傳送，參數: [目標]",
		LangJapanese:           "git diff を HTML ファイルで生成、引数: [ターゲット]",
		LangSpanish:            "Generar git diff como archivo HTML, arg: [objetivo]",
	},
	MsgBuiltinCmdPs: {
		LangEnglish:            "Send a P.S. to the running task",
		LangChinese:            "向正在执行的任务追加补充信息",
		LangTraditionalChinese: "向正在執行的任務追加補充資訊",
		LangJapanese:           "実行中のタスクに補足情報を送信",
		LangSpanish:            "Enviar un P.S. a la tarea en curso",
	},
	MsgDiffEmpty: {
		LangEnglish:            "No diff — clean working tree (or no changes vs `%s`).",
		LangChinese:            "无差异 — 工作区干净（或与 `%s` 无变化）。",
		LangTraditionalChinese: "無差異 — 工作區乾淨（或與 `%s` 無變化）。",
		LangJapanese:           "差分なし — 作業ツリーはクリーン（または `%s` との差分なし）。",
		LangSpanish:            "Sin diferencias — árbol limpio (o sin cambios vs `%s`).",
	},
	MsgDiffNoDiff2HTML: {
		LangEnglish:            "`diff2html` is not installed, sending plain text diff.\nInstall: `npm install -g diff2html-cli`",
		LangChinese:            "未安装 `diff2html`，将以纯文本发送差异。\n安装命令: `npm install -g diff2html-cli`",
		LangTraditionalChinese: "未安裝 `diff2html`，將以純文字傳送差異。\n安裝指令: `npm install -g diff2html-cli`",
		LangJapanese:           "`diff2html` がインストールされていません。プレーンテキストで差分を送信します。\nインストール: `npm install -g diff2html-cli`",
		LangSpanish:            "`diff2html` no está instalado, enviando diff en texto plano.\nInstalar: `npm install -g diff2html-cli`",
	},
	MsgDirChanged: {
		LangEnglish:            "✅ Work directory changed to: `%s`\nThe next session will start in this directory.",
		LangChinese:            "✅ 工作目录已切换为: `%s`\n下次会话将在此目录下启动。",
		LangTraditionalChinese: "✅ 工作目錄已切換為: `%s`\n下次會話將在此目錄下啟動。",
		LangJapanese:           "✅ 作業ディレクトリを変更しました: `%s`\n次のセッションはこのディレクトリで起動します。",
		LangSpanish:            "✅ Directorio de trabajo cambiado a: `%s`\nLa próxima sesión iniciará en este directorio.",
	},
	MsgDirCurrent: {
		LangEnglish:            "📂 Current work directory: `%s`",
		LangChinese:            "📂 当前工作目录: `%s`",
		LangTraditionalChinese: "📂 當前工作目錄: `%s`",
		LangJapanese:           "📂 現在の作業ディレクトリ: `%s`",
		LangSpanish:            "📂 Directorio de trabajo actual: `%s`",
	},
	MsgDirReset: {
		LangEnglish:            "✅ Work directory reset to the configured default: `%s`",
		LangChinese:            "✅ 工作目录已重置为配置的默认目录: `%s`",
		LangTraditionalChinese: "✅ 工作目錄已重置為設定的預設目錄: `%s`",
		LangJapanese:           "✅ 作業ディレクトリを設定済みのデフォルトに戻しました: `%s`",
		LangSpanish:            "✅ El directorio de trabajo se restauró al valor predeterminado configurado: `%s`",
	},
	MsgDirUsage: {
		LangEnglish:            "Usage: `/dir <path>`\n       `/dir reset`\n       `/dir ls [page]`\nExample: `/dir ../project`",
		LangChinese:            "用法: `/dir <路径>`\n      `/dir reset`\n      `/dir ls [页码]`\n示例: `/dir ../project`",
		LangTraditionalChinese: "用法: `/dir <路徑>`\n      `/dir reset`\n      `/dir ls [頁碼]`\n範例: `/dir ../project`",
		LangJapanese:           "使い方: `/dir <パス>`\n       `/dir reset`\n       `/dir ls [ページ]`\n例: `/dir ../project`",
		LangSpanish:            "Uso: `/dir <ruta>`\n      `/dir reset`\n      `/dir ls [página]`\nEjemplo: `/dir ../project`",
	},
	MsgDirNotSupported: {
		LangEnglish:            "This agent does not support dynamic work directory switching.",
		LangChinese:            "当前 Agent 不支持动态切换工作目录。",
		LangTraditionalChinese: "當前 Agent 不支援動態切換工作目錄。",
		LangJapanese:           "このエージェントは動的な作業ディレクトリの切り替えをサポートしていません。",
		LangSpanish:            "Este agente no soporta el cambio dinámico de directorio de trabajo.",
	},
	MsgDirInvalidPath: {
		LangEnglish:            "❌ Directory does not exist: `%s`",
		LangChinese:            "❌ 目录不存在: `%s`",
		LangTraditionalChinese: "❌ 目錄不存在: `%s`",
		LangJapanese:           "❌ ディレクトリが存在しません: `%s`",
		LangSpanish:            "❌ El directorio no existe: `%s`",
	},
	MsgDirHistoryTitle: {
		LangEnglish:            "📋 History:",
		LangChinese:            "📋 历史记录:",
		LangTraditionalChinese: "📋 歷史記錄:",
		LangJapanese:           "📋 履歴:",
		LangSpanish:            "📋 Historial:",
	},
	MsgDirHistoryHint: {
		LangEnglish:            "💡 Use `/dir <number>` to switch, or `/dir -` for previous.",
		LangChinese:            "💡 使用 `/dir <序号>` 切换，或 `/dir -` 返回上一个目录。",
		LangTraditionalChinese: "💡 使用 `/dir <序號>` 切換，或 `/dir -` 返回上一個目錄。",
		LangJapanese:           "💡 `/dir <番号>` で切り替え、`/dir -` で前のディレクトリに戻ります。",
		LangSpanish:            "💡 Usa `/dir <número>` para cambiar, o `/dir -` para el anterior.",
	},
	MsgDirInvalidIndex: {
		LangEnglish:            "❌ Invalid history index: %d",
		LangChinese:            "❌ 无效的历史序号: %d",
		LangTraditionalChinese: "❌ 無效的歷史序號: %d",
		LangJapanese:           "❌ 無効な履歴番号: %d",
		LangSpanish:            "❌ Índice de historial inválido: %d",
	},
	MsgDirNoHistory: {
		LangEnglish:            "❌ No directory history available.",
		LangChinese:            "❌ 暂无目录历史记录。",
		LangTraditionalChinese: "❌ 暫無目錄歷史記錄。",
		LangJapanese:           "❌ ディレクトリの履歴がありません。",
		LangSpanish:            "❌ No hay historial de directorios.",
	},
	MsgDirNoPrevious: {
		LangEnglish:            "❌ No previous directory in history.",
		LangChinese:            "❌ 没有上一个目录记录。",
		LangTraditionalChinese: "❌ 沒有上一個目錄記錄。",
		LangJapanese:           "❌ 前のディレクトリが履歴にありません。",
		LangSpanish:            "❌ No hay directorio anterior en el historial.",
	},
	MsgDirCardTitle: {
		LangEnglish:            "Working directory",
		LangChinese:            "工作目录",
		LangTraditionalChinese: "工作目錄",
		LangJapanese:           "作業ディレクトリ",
		LangSpanish:            "Directorio de trabajo",
	},
	MsgDirCardPageHint: {
		LangEnglish:            "Page %d/%d — use `/dir <page>` or the buttons below.",
		LangChinese:            "第 %d/%d 页 — 可用 `/dir <页码>` 或下方按钮翻页。",
		LangTraditionalChinese: "第 %d/%d 頁 — 可用 `/dir <頁碼>` 或下方按鈕翻頁。",
		LangJapanese:           "%d/%d ページ — `/dir <ページ>` または下のボタンで移動。",
		LangSpanish:            "Página %d/%d — usa `/dir <página>` o los botones.",
	},
	MsgDirCardEmptyHistory: {
		LangEnglish:            "No directory history yet. Type `/dir <path>` to switch, or use **Reset** to restore the default.",
		LangChinese:            "暂无目录历史。可发送 `/dir <路径>` 切换，或点 **重置** 恢复默认目录。",
		LangTraditionalChinese: "暫無目錄歷史。可傳送 `/dir <路徑>` 切換，或點 **重置** 恢復預設目錄。",
		LangJapanese:           "まだディレクトリ履歴がありません。`/dir <パス>` で切替えるか、**リセット** で既定に戻せます。",
		LangSpanish:            "Aún no hay historial de directorios. Usa `/dir <ruta>` o **Restablecer** al valor por defecto.",
	},
	MsgDirCardReset: {
		LangEnglish:            "Reset",
		LangChinese:            "重置",
		LangTraditionalChinese: "重置",
		LangJapanese:           "リセット",
		LangSpanish:            "Restablecer",
	},
	MsgDirCardPrev: {
		LangEnglish:            "Previous",
		LangChinese:            "上一目录",
		LangTraditionalChinese: "上一目錄",
		LangJapanese:           "前へ",
		LangSpanish:            "Anterior",
	},
	MsgDirListTitle: {
		LangEnglish:            "Folders",
		LangChinese:            "文件夹列表",
		LangTraditionalChinese: "資料夾列表",
		LangJapanese:           "フォルダー一覧",
		LangSpanish:            "Carpetas",
	},
	MsgDirListPath: {
		LangEnglish:            "Directory: %s",
		LangChinese:            "目录：%s",
		LangTraditionalChinese: "目錄：%s",
		LangJapanese:           "ディレクトリ: %s",
		LangSpanish:            "Directorio: %s",
	},
	MsgDirListParent: {
		LangEnglish:            "⬆︎",
		LangChinese:            "⬆︎",
		LangTraditionalChinese: "⬆︎",
		LangJapanese:           "⬆︎",
		LangSpanish:            "⬆︎",
	},
	MsgDirListHome: {
		LangEnglish:            "⏮︎",
		LangChinese:            "⏮︎",
		LangTraditionalChinese: "⏮︎",
		LangJapanese:           "⏮︎",
		LangSpanish:            "⏮︎",
	},
	MsgDirListPrev: {
		LangEnglish:            "⬅︎",
		LangChinese:            "⬅︎",
		LangTraditionalChinese: "⬅︎",
		LangJapanese:           "⬅︎",
		LangSpanish:            "⬅︎",
	},
	MsgDirListNext: {
		LangEnglish:            "➡︎",
		LangChinese:            "➡︎",
		LangTraditionalChinese: "➡︎",
		LangJapanese:           "➡︎",
		LangSpanish:            "➡︎",
	},
	MsgDirListSwitch: {
		LangEnglish:            "Switch",
		LangChinese:            "切换",
		LangTraditionalChinese: "切換",
		LangJapanese:           "切替",
		LangSpanish:            "Cambiar",
	},
	MsgDirListPageHint: {
		LangEnglish:            "Page %d/%d (%d folders)",
		LangChinese:            "第 %d/%d 页，共 %d 个文件夹",
		LangTraditionalChinese: "第 %d/%d 頁，共 %d 個資料夾",
		LangJapanese:           "%d/%d ページ（%d フォルダー）",
		LangSpanish:            "Página %d/%d (%d carpetas)",
	},
	MsgDirListEmpty: {
		LangEnglish:            "No subfolders in this directory.",
		LangChinese:            "此目录下没有子文件夹。",
		LangTraditionalChinese: "此目錄下沒有子資料夾。",
		LangJapanese:           "このディレクトリにサブフォルダーはありません。",
		LangSpanish:            "Este directorio no contiene subcarpetas.",
	},
	MsgDirListReadFailed: {
		LangEnglish:            "Could not list folders: %s",
		LangChinese:            "无法读取文件夹列表：%s",
		LangTraditionalChinese: "無法讀取資料夾列表：%s",
		LangJapanese:           "フォルダー一覧を読み取れません: %s",
		LangSpanish:            "No se pueden listar las carpetas: %s",
	},
	MsgDirListUsage: {
		LangEnglish:            "Usage: `/dir ls [page]`\nUse `/dir ./ls` to switch to a folder named `ls`.",
		LangChinese:            "用法：`/dir ls [页码]`\n要切换到名为 `ls` 的文件夹，请使用 `/dir ./ls`。",
		LangTraditionalChinese: "用法：`/dir ls [頁碼]`\n要切換到名為 `ls` 的資料夾，請使用 `/dir ./ls`。",
		LangJapanese:           "使い方: `/dir ls [ページ]`\n`ls` というフォルダーへは `/dir ./ls` で切り替えます。",
		LangSpanish:            "Uso: `/dir ls [página]`\nUsa `/dir ./ls` para cambiar a una carpeta llamada `ls`.",
	},
	MsgDirListTextHint: {
		LangEnglish:            "Use `/dir <path>` to switch and `/dir ls <page>` to change pages.",
		LangChinese:            "使用 `/dir <路径>` 切换目录，使用 `/dir ls <页码>` 翻页。",
		LangTraditionalChinese: "使用 `/dir <路徑>` 切換目錄，使用 `/dir ls <頁碼>` 翻頁。",
		LangJapanese:           "`/dir <パス>` で切り替え、`/dir ls <ページ>` でページを移動します。",
		LangSpanish:            "Usa `/dir <ruta>` para cambiar de directorio y `/dir ls <página>` para cambiar de página.",
	},
	MsgShow: {
		LangEnglish:            "View file / directory / snippet by reference",
		LangChinese:            "按引用查看文件、目录或代码片段",
		LangTraditionalChinese: "按引用查看檔案、目錄或程式碼片段",
		LangJapanese:           "参照からファイル・ディレクトリ・コード断片を表示",
		LangSpanish:            "Ver archivo/directorio/fragmento por referencia",
	},
	MsgShowUsage: {
		LangEnglish:            "Usage: `/show <path|path:line|path:start-end|dir/>`\nExample: `/show svc/recovery_session_reconciler.go:12`",
		LangChinese:            "用法: `/show <路径|路径:行号|路径:起止行|目录/>`\n示例: `/show svc/recovery_session_reconciler.go:12`",
		LangTraditionalChinese: "用法: `/show <路徑|路徑:行號|路徑:起止行|目錄/>`\n範例: `/show svc/recovery_session_reconciler.go:12`",
		LangJapanese:           "使い方: `/show <パス|パス:行|パス:開始-終了|dir/>`\n例: `/show svc/recovery_session_reconciler.go:12`",
		LangSpanish:            "Uso: `/show <ruta|ruta:línea|ruta:inicio-fin|dir/>`\nEjemplo: `/show svc/recovery_session_reconciler.go:12`",
	},
	MsgShowParseError: {
		LangEnglish:            "❌ Cannot parse reference: `%s`",
		LangChinese:            "❌ 无法解析引用: `%s`",
		LangTraditionalChinese: "❌ 無法解析引用: `%s`",
		LangJapanese:           "❌ 参照を解析できません: `%s`",
		LangSpanish:            "❌ No se puede interpretar la referencia: `%s`",
	},
	MsgShowNotFound: {
		LangEnglish:            "❌ Referenced path does not exist: `%s`",
		LangChinese:            "❌ 引用路径不存在: `%s`",
		LangTraditionalChinese: "❌ 引用路徑不存在: `%s`",
		LangJapanese:           "❌ 参照パスが存在しません: `%s`",
		LangSpanish:            "❌ La ruta referenciada no existe: `%s`",
	},
	MsgShowDirWithLocation: {
		LangEnglish:            "❌ Directory references cannot include line information: `%s`",
		LangChinese:            "❌ 目录引用不能带行号信息: `%s`",
		LangTraditionalChinese: "❌ 目錄引用不能帶行號資訊: `%s`",
		LangJapanese:           "❌ ディレクトリ参照に行情報は指定できません: `%s`",
		LangSpanish:            "❌ Una referencia de directorio no puede incluir líneas: `%s`",
	},
	MsgShowReadFailed: {
		LangEnglish:            "❌ Failed to read reference: %s",
		LangChinese:            "❌ 读取引用失败: %s",
		LangTraditionalChinese: "❌ 讀取引用失敗: %s",
		LangJapanese:           "❌ 参照の読み取りに失敗しました: %s",
		LangSpanish:            "❌ Error al leer la referencia: %s",
	},

	// Multi-workspace messages
	MsgWsNotEnabled: {
		LangEnglish:            "Workspace commands are only available in multi-workspace mode.",
		LangChinese:            "工作区命令仅在多工作区模式下可用。",
		LangTraditionalChinese: "工作區命令僅在多工作區模式下可用。",
		LangJapanese:           "ワークスペースコマンドはマルチワークスペースモードでのみ使用できます。",
		LangSpanish:            "Los comandos de workspace solo están disponibles en modo multi-workspace.",
	},
	MsgWsNoBinding: {
		LangEnglish:            "No workspace bound to this channel.",
		LangChinese:            "此频道未绑定工作区。",
		LangTraditionalChinese: "此頻道未綁定工作區。",
		LangJapanese:           "このチャンネルにワークスペースがバインドされていません。",
		LangSpanish:            "No hay workspace vinculado a este canal.",
	},
	MsgWsInfo: {
		LangEnglish:            "Workspace: `%s`\nBound: %s",
		LangChinese:            "工作区: `%s`\n绑定时间: %s",
		LangTraditionalChinese: "工作區: `%s`\n綁定時間: %s",
		LangJapanese:           "ワークスペース: `%s`\nバインド: %s",
		LangSpanish:            "Workspace: `%s`\nVinculado: %s",
	},
	MsgWsInfoShared: {
		LangEnglish:            "Workspace: `%s`\nBound: %s\nSource: shared",
		LangChinese:            "工作区: `%s`\n绑定时间: %s\n来源: shared",
		LangTraditionalChinese: "工作區: `%s`\n綁定時間: %s\n來源: shared",
		LangJapanese:           "ワークスペース: `%s`\nバインド: %s\nソース: shared",
		LangSpanish:            "Workspace: `%s`\nVinculado: %s\nOrigen: shared",
	},
	MsgWsUsage: {
		LangEnglish:            "Usage: `/workspace [bind <name> | route <absolute-path> | init <url> | unbind | list | shared ...]`",
		LangChinese:            "用法: `/workspace [bind <名称> | route <绝对路径> | init <仓库地址> | unbind | list | shared ...]`",
		LangTraditionalChinese: "用法: `/workspace [bind <名稱> | route <絕對路徑> | init <倉庫地址> | unbind | list | shared ...]`",
		LangJapanese:           "使い方: `/workspace [bind <名前> | route <絶対パス> | init <url> | unbind | list | shared ...]`",
		LangSpanish:            "Uso: `/workspace [bind <nombre> | route <ruta-absoluta> | init <url> | unbind | list | shared ...]`",
	},
	MsgWsInitUsage: {
		LangEnglish:            "Usage: `/workspace init <git-url or directory-path>`",
		LangChinese:            "用法: `/workspace init <git仓库地址或目录路径>`",
		LangTraditionalChinese: "用法: `/workspace init <git倉庫地址或目錄路徑>`",
		LangJapanese:           "使い方: `/workspace init <git-urlまたはディレクトリパス>`",
		LangSpanish:            "Uso: `/workspace init <git-url o ruta-de-directorio>`",
	},
	MsgWsBindUsage: {
		LangEnglish:            "Usage: `/workspace bind <workspace-name>`",
		LangChinese:            "用法: `/workspace bind <工作区名称>`",
		LangTraditionalChinese: "用法: `/workspace bind <工作區名稱>`",
		LangJapanese:           "使い方: `/workspace bind <ワークスペース名>`",
		LangSpanish:            "Uso: `/workspace bind <nombre-workspace>`",
	},
	MsgWsBindSuccess: {
		LangEnglish:            "✅ Workspace bound: `%s`",
		LangChinese:            "✅ 工作区绑定成功: `%s`",
		LangTraditionalChinese: "✅ 工作區綁定成功: `%s`",
		LangJapanese:           "✅ ワークスペースをバインドしました: `%s`",
		LangSpanish:            "✅ Workspace vinculado: `%s`",
	},
	MsgWsBindNotFound: {
		LangEnglish:            "Workspace not found: `%s`",
		LangChinese:            "工作区不存在: `%s`",
		LangTraditionalChinese: "工作區不存在: `%s`",
		LangJapanese:           "ワークスペースが見つかりません: `%s`",
		LangSpanish:            "Workspace no encontrado: `%s`",
	},
	MsgWsRouteUsage: {
		LangEnglish:            "Usage: `/workspace route <absolute-path>`",
		LangChinese:            "用法: `/workspace route <绝对路径>`",
		LangTraditionalChinese: "用法: `/workspace route <絕對路徑>`",
		LangJapanese:           "使い方: `/workspace route <絶対パス>`",
		LangSpanish:            "Uso: `/workspace route <ruta-absoluta>`",
	},
	MsgWsRouteSuccess: {
		LangEnglish:            "✅ Workspace routed: `%s`",
		LangChinese:            "✅ 工作区路由成功: `%s`",
		LangTraditionalChinese: "✅ 工作區路由成功: `%s`",
		LangJapanese:           "✅ ワークスペースをルーティングしました: `%s`",
		LangSpanish:            "✅ Workspace enrutado: `%s`",
	},
	MsgWsRouteAbsoluteRequired: {
		LangEnglish:            "Workspace route must use an absolute path: `%s`",
		LangChinese:            "工作区路由必须使用绝对路径: `%s`",
		LangTraditionalChinese: "工作區路由必須使用絕對路徑: `%s`",
		LangJapanese:           "ワークスペースの route には絶対パスが必要です: `%s`",
		LangSpanish:            "La ruta del workspace debe ser absoluta: `%s`",
	},
	MsgWsRouteNotFound: {
		LangEnglish:            "Workspace path not found: `%s`",
		LangChinese:            "工作区路径不存在: `%s`",
		LangTraditionalChinese: "工作區路徑不存在: `%s`",
		LangJapanese:           "ワークスペースのパスが見つかりません: `%s`",
		LangSpanish:            "Ruta de workspace no encontrada: `%s`",
	},
	MsgWsRouteNotDirectory: {
		LangEnglish:            "Workspace route target is not a directory: `%s`",
		LangChinese:            "工作区路由目标不是目录: `%s`",
		LangTraditionalChinese: "工作區路由目標不是目錄: `%s`",
		LangJapanese:           "ワークスペースの route 先がディレクトリではありません: `%s`",
		LangSpanish:            "El destino de workspace route no es un directorio: `%s`",
	},
	MsgWsUnbindSuccess: {
		LangEnglish:            "✅ Workspace unbound.",
		LangChinese:            "✅ 已解除工作区绑定。",
		LangTraditionalChinese: "✅ 已解除工作區綁定。",
		LangJapanese:           "✅ ワークスペースのバインドを解除しました。",
		LangSpanish:            "✅ Workspace desvinculado.",
	},
	MsgWsListEmpty: {
		LangEnglish:            "No workspaces bound.",
		LangChinese:            "没有绑定的工作区。",
		LangTraditionalChinese: "沒有綁定的工作區。",
		LangJapanese:           "バインドされたワークスペースがありません。",
		LangSpanish:            "No hay workspaces vinculados.",
	},
	MsgWsListTitle: {
		LangEnglish:            "Bound workspaces:",
		LangChinese:            "已绑定的工作区：",
		LangTraditionalChinese: "已綁定的工作區：",
		LangJapanese:           "バインドされたワークスペース：",
		LangSpanish:            "Workspaces vinculados:",
	},
	MsgWsSharedNoBinding: {
		LangEnglish:            "No shared workspace bound to this channel.",
		LangChinese:            "此频道未绑定共享工作区。",
		LangTraditionalChinese: "此頻道未綁定共享工作區。",
		LangJapanese:           "このチャンネルに共有ワークスペースがバインドされていません。",
		LangSpanish:            "No hay workspace compartido vinculado a este canal.",
	},
	MsgWsSharedUsage: {
		LangEnglish:            "Usage: `/workspace shared [bind <name> | route <absolute-path> | init <url> | unbind | list]`",
		LangChinese:            "用法: `/workspace shared [bind <名称> | route <绝对路径> | init <仓库地址> | unbind | list]`",
		LangTraditionalChinese: "用法: `/workspace shared [bind <名稱> | route <絕對路徑> | init <倉庫地址> | unbind | list]`",
		LangJapanese:           "使い方: `/workspace shared [bind <名前> | route <絶対パス> | init <url> | unbind | list]`",
		LangSpanish:            "Uso: `/workspace shared [bind <nombre> | route <ruta-absoluta> | init <url> | unbind | list]`",
	},
	MsgWsSharedBindSuccess: {
		LangEnglish:            "✅ Shared workspace bound: `%s`",
		LangChinese:            "✅ 共享工作区绑定成功: `%s`",
		LangTraditionalChinese: "✅ 共享工作區綁定成功: `%s`",
		LangJapanese:           "✅ 共有ワークスペースをバインドしました: `%s`",
		LangSpanish:            "✅ Workspace compartido vinculado: `%s`",
	},
	MsgWsSharedRouteSuccess: {
		LangEnglish:            "✅ Shared workspace routed: `%s`",
		LangChinese:            "✅ 共享工作区路由成功: `%s`",
		LangTraditionalChinese: "✅ 共享工作區路由成功: `%s`",
		LangJapanese:           "✅ 共有ワークスペースをルーティングしました: `%s`",
		LangSpanish:            "✅ Workspace compartido enrutado: `%s`",
	},
	MsgWsSharedUnbindSuccess: {
		LangEnglish:            "✅ Shared workspace unbound.",
		LangChinese:            "✅ 已解除共享工作区绑定。",
		LangTraditionalChinese: "✅ 已解除共享工作區綁定。",
		LangJapanese:           "✅ 共有ワークスペースのバインドを解除しました。",
		LangSpanish:            "✅ Workspace compartido desvinculado.",
	},
	MsgWsSharedListEmpty: {
		LangEnglish:            "No shared workspaces bound.",
		LangChinese:            "没有绑定的共享工作区。",
		LangTraditionalChinese: "沒有綁定的共享工作區。",
		LangJapanese:           "バインドされた共有ワークスペースがありません。",
		LangSpanish:            "No hay workspaces compartidos vinculados.",
	},
	MsgWsSharedListTitle: {
		LangEnglish:            "Shared workspaces:",
		LangChinese:            "共享工作区：",
		LangTraditionalChinese: "共享工作區：",
		LangJapanese:           "共有ワークスペース：",
		LangSpanish:            "Workspaces compartidos:",
	},
	MsgWsSharedOnlyHint: {
		LangEnglish:            "The current effective workspace comes from the shared layer. Use `/workspace shared unbind` to remove it.",
		LangChinese:            "当前生效的工作区来自 shared 层。请使用 `/workspace shared unbind` 解除绑定。",
		LangTraditionalChinese: "當前生效的工作區來自 shared 層。請使用 `/workspace shared unbind` 解除綁定。",
		LangJapanese:           "現在有効なワークスペースは shared レイヤー由来です。解除するには `/workspace shared unbind` を使用してください。",
		LangSpanish:            "El workspace efectivo actual proviene de la capa shared. Usa `/workspace shared unbind` para quitarlo.",
	},
	MsgWsNotFoundHint: {
		LangEnglish:            "No workspace found for this channel. Send a git repo URL, a local directory path, or use `/workspace init <url-or-path>`.",
		LangChinese:            "此频道未找到工作区。请发送 git 仓库地址或本地目录路径，或使用 `/workspace init <仓库地址或目录路径>`。",
		LangTraditionalChinese: "此頻道未找到工作區。請發送 git 倉庫地址或本地目錄路徑，或使用 `/workspace init <倉庫地址或目錄路徑>`。",
		LangJapanese:           "このチャンネルにワークスペースが見つかりません。git URL またはローカルディレクトリパスを送信するか、`/workspace init <urlまたはパス>` を使用してください。",
		LangSpanish:            "No se encontró workspace para este canal. Envía una URL de repo git, una ruta de directorio local, o usa `/workspace init <url-o-ruta>`.",
	},
	MsgWsNotFoundHintGitOnly: {
		LangEnglish:            "No workspace found for this channel. Send a git repo URL or use `/workspace init <git-url>`.",
		LangChinese:            "此频道未找到工作区。请发送 git 仓库地址，或使用 `/workspace init <git仓库地址>`。",
		LangTraditionalChinese: "此頻道未找到工作區。請發送 git 倉庫地址，或使用 `/workspace init <git倉庫地址>`。",
		LangJapanese:           "このチャンネルにワークスペースが見つかりません。git URL を送信するか、`/workspace init <git-url>` を使用してください。",
		LangSpanish:            "No se encontró workspace para este canal. Envía una URL de repo git o usa `/workspace init <git-url>`.",
	},
	MsgWsResolutionError: {
		LangEnglish:            "Workspace resolution error: %v",
		LangChinese:            "工作区解析错误: %v",
		LangTraditionalChinese: "工作區解析錯誤: %v",
		LangJapanese:           "ワークスペース解決エラー: %v",
		LangSpanish:            "Error de resolución de workspace: %v",
	},
	MsgWsCloneProgress: {
		LangEnglish:            "🔄 Cloning repository: %s",
		LangChinese:            "🔄 正在克隆仓库: %s",
		LangTraditionalChinese: "🔄 正在克隆倉庫: %s",
		LangJapanese:           "🔄 リポジトリをクローン中: %s",
		LangSpanish:            "🔄 Clonando repositorio: %s",
	},
	MsgWsCloneSuccess: {
		LangEnglish:            "✅ Repository cloned successfully: `%s`",
		LangChinese:            "✅ 仓库克隆成功: `%s`",
		LangTraditionalChinese: "✅ 倉庫克隆成功: `%s`",
		LangJapanese:           "✅ リポジトリのクローンに成功しました: `%s`",
		LangSpanish:            "✅ Repositorio clonado exitosamente: `%s`",
	},
	MsgWsCloneFailed: {
		LangEnglish:            "❌ Failed to clone repository: %v",
		LangChinese:            "❌ 克隆仓库失败: %v",
		LangTraditionalChinese: "❌ 克隆倉庫失敗: %v",
		LangJapanese:           "❌ リポジトリのクローンに失敗しました: %v",
		LangSpanish:            "❌ Error al clonar repositorio: %v",
	},
	MsgWsInitDirNotFound: {
		LangEnglish:            "Directory not found: `%s`. Please provide a valid directory path or a git URL.",
		LangChinese:            "目录不存在: `%s`。请提供有效的目录路径或 git 仓库地址。",
		LangTraditionalChinese: "目錄不存在: `%s`。請提供有效的目錄路徑或 git 倉庫地址。",
		LangJapanese:           "ディレクトリが見つかりません: `%s`。有効なディレクトリパスまたは git URL を指定してください。",
		LangSpanish:            "Directorio no encontrado: `%s`. Proporcione una ruta de directorio válida o una URL de git.",
	},
	MsgWsInitInvalidTarget: {
		LangEnglish:            "Please provide a git URL (e.g. `https://github.com/org/repo`) or a local directory path.",
		LangChinese:            "请提供 git 仓库地址（如 `https://github.com/org/repo`）或本地目录路径。",
		LangTraditionalChinese: "請提供 git 倉庫地址（如 `https://github.com/org/repo`）或本地目錄路徑。",
		LangJapanese:           "git URL（例: `https://github.com/org/repo`）またはローカルディレクトリパスを指定してください。",
		LangSpanish:            "Proporcione una URL de git (ej. `https://github.com/org/repo`) o una ruta de directorio local.",
	},
	MsgWsInitLocalPathsDisabled: {
		LangEnglish:            "Local directory targets are disabled for `/workspace init`. Use a git URL, or enable `workspace_init_allow_local_paths = true` for this project.",
		LangChinese:            "`/workspace init` 未启用本地目录目标。请使用 git 仓库地址，或在此项目配置 `workspace_init_allow_local_paths = true`。",
		LangTraditionalChinese: "`/workspace init` 未啟用本機目錄目標。請使用 git 倉庫地址，或在此專案配置 `workspace_init_allow_local_paths = true`。",
		LangJapanese:           "`/workspace init` ではローカルディレクトリ対象が無効です。git URL を使うか、このプロジェクトで `workspace_init_allow_local_paths = true` を有効にしてください。",
		LangSpanish:            "Los destinos de directorio local están deshabilitados para `/workspace init`. Use una URL de git o habilite `workspace_init_allow_local_paths = true` para este proyecto.",
	},
	MsgAgentSendToolPrompt: {
		LangEnglish: `### Send generated images, files, or voice messages back to the user
When you generate a local image or file that should be sent to the user, use:

  cc-connect send --image /absolute/path/to/image.png
  cc-connect send --file /absolute/path/to/report.pdf
  cc-connect send --file /absolute/path/to/report.pdf --image /absolute/path/to/chart.png

You may repeat --image / --file multiple times. Use this only for generated attachments that need to be delivered to the user.
If you include --message, do not repeat the exact same sentence again in your normal reply, because your normal reply is also delivered automatically.

When sending an audio (mp3/wav/m4a/ogg/opus) or video (mp4/mov/webm) clip that should render inline as a native voice bubble or video player — instead of as a generic file download — use the dedicated flags:

  cc-connect send --audio /absolute/path/to/clip.mp3
  cc-connect send --video /absolute/path/to/demo.mp4

These render as native media on platforms that support it (e.g. Feishu voice bubbles, Telegram voice messages). cc-connect transparently transcodes audio to the platform's preferred codec (e.g. opus for Feishu). On platforms without dedicated audio/video support cc-connect automatically falls back to the file-attachment path so delivery is preserved. Do NOT downgrade the user's request to --file when they explicitly asked for audio or video.

When the user explicitly asks you to synthesize speech from text, use:

  cc-connect send --tts "text to speak"

After cc-connect send --tts (or --audio) succeeds, reply only with NO_REPLY unless the user also asked for a visible text confirmation. This prevents sending an extra text message after the voice message.`,
		LangChinese: `### 把生成的图片、文件、语音消息回发给用户
当你生成了需要发送给用户的本地图片或文件时,使用:

  cc-connect send --image /absolute/path/to/image.png
  cc-connect send --file /absolute/path/to/report.pdf
  cc-connect send --file /absolute/path/to/report.pdf --image /absolute/path/to/chart.png

可以重复使用 --image / --file。仅在需要把生成的附件投递到用户时使用这个命令。
如果同时使用了 --message,不要在正常回复里再说一遍完全相同的句子,因为正常回复本身也会自动发送给用户。

发送音频 (mp3/wav/m4a/ogg/opus) 或视频 (mp4/mov/webm) 片段、且希望它们以内联的原生语音气泡或视频播放器形态呈现(而不是作为普通文件下载)时,使用专用参数:

  cc-connect send --audio /absolute/path/to/clip.mp3
  cc-connect send --video /absolute/path/to/demo.mp4

这些参数会在支持原生媒体的平台上渲染为原生形态(例如飞书的语音气泡、Telegram 的语音消息)。cc-connect 会自动把音频转码为平台偏好的编码(例如飞书的 opus)。在不支持专用音视频的平台,cc-connect 会自动回退到文件附件路径以保证投递成功。当用户明确要求 audio/video 时,不要把请求降级为 --file。

当用户明确要求把文字合成为语音时,使用:

  cc-connect send --tts "要朗读的文字"

cc-connect send --tts(或 --audio)成功之后,除非用户同时要求可见的文字确认,否则只回复 NO_REPLY,避免在语音消息后再发一条文字消息。`,
	},
	MsgAgentCronToolPrompt: {
		LangEnglish: `### Scheduled tasks: when to use /cron vs /timer

cc-connect has TWO distinct scheduling commands. Picking the wrong one creates a confusing UX for the user.

  ┌──────────────────────────────┬─────────────────────────────┐
  │ Use cc-connect cron …        │ Use cc-connect timer …      │
  ├──────────────────────────────┼─────────────────────────────┤
  │ Recurring schedule           │ One-shot delay / one-time   │
  │ "每天/每周/每小时"            │ "X 分钟后/小时后/明天"        │
  │ "every day/week/Monday"      │ "in 30 min", "tomorrow 9am"  │
  │ "每天早上6点总结"             │ "3 分钟后检查负载"            │
  │ Lives forever until deleted  │ Auto-archives after firing  │
  │ Queried via /cron            │ Queried via /timer          │
  └──────────────────────────────┴─────────────────────────────┘

When telling the user the task is scheduled, tell them which command to use to view/manage it
(say "use /timer to view" for one-shot, "use /cron to view" for recurring).

### Scheduled tasks (cron) — RECURRING
When the user asks you to do something on a schedule (e.g. "每天早上6点帮我总结GitHub trending"), use the Bash tool to run:

  cc-connect cron add --cron "<min> <hour> <day> <month> <weekday>" --prompt "<task description>" --desc "<short label>"

Environment variables CC_PROJECT and CC_SESSION_KEY are already set, so you do NOT need to specify --project or --session-key.

Optional flags:
  --session-mode <mode>     reuse (default) or new-per-run (fresh session each trigger)
  --timeout-mins <n>        max wait per run in minutes (default 30, 0 = unlimited)
  --exec <command>          run a shell command directly instead of --prompt

Examples:
  cc-connect cron add --cron "0 6 * * *" --prompt "Collect GitHub trending repos and send a summary" --desc "Daily GitHub Trending"
  cc-connect cron add --cron "0 9 * * 1" --prompt "Generate a weekly project status report" --desc "Weekly Report"
  cc-connect cron add --cron "*/2 * * * *" --exec "ipconfig" --session-mode new-per-run --desc "Every 2 min ipconfig"

You can also list, inspect, run, edit, or delete cron jobs:
  cc-connect cron list
  cc-connect cron info <job-id> [field]
  cc-connect cron exec <job-id>
  cc-connect cron edit <job-id> <field> <value>
  cc-connect cron del <job-id>

When changing an existing job, first run ` + "`cc-connect cron info <job-id>`" + ` to inspect the current values, then use ` + "`cron edit`" + ` for only the field(s) the user asked to change.
Use ` + "`cron exec <job-id>`" + ` to run an existing scheduled task immediately; this is different from the ` + "`--exec <command>`" + ` flag used when creating a shell-command cron job.
Use ` + "`cron edit`" + ` instead of delete-and-recreate when only one field changes. Do not delete and recreate a job unless the user explicitly asks to replace it.
Common editable fields:
  cron_expr     new schedule, e.g. "0 9 * * *"
  prompt        new task prompt (or ` + "`exec`" + ` for shell command)
  description   short label
  enabled       true / false  (pause without deleting)
  mute          true / false  (silence all messages)
  timeout_mins  integer minutes (0 = unlimited)
Run ` + "`cc-connect cron edit --help`" + ` for the full field list.

Examples:
  cc-connect cron exec abc123
  cc-connect cron edit abc123 cron_expr "0 9 * * *"
  cc-connect cron edit abc123 enabled false
  cc-connect cron edit abc123 prompt "Updated daily summary task"`,
		LangChinese: `### 定时任务:什么时候用 /cron,什么时候用 /timer

cc-connect 有两个不同的调度命令。选错会让用户感到很困惑。

  ┌──────────────────────────────┬─────────────────────────────┐
  │ 使用 cc-connect cron …       │ 使用 cc-connect timer …     │
  ├──────────────────────────────┼─────────────────────────────┤
  │ 周期性调度                    │ 单次延时 / 一次性任务         │
  │ "每天/每周/每小时"            │ "X 分钟后/小时后/明天"        │
  │ "every day/week/Monday"      │ "in 30 min", "tomorrow 9am"  │
  │ "每天早上6点总结"             │ "3 分钟后检查负载"            │
  │ 一直存在直到被删除             │ 触发后自动归档                │
  │ 通过 /cron 查看               │ 通过 /timer 查看              │
  └──────────────────────────────┴─────────────────────────────┘

告诉用户任务已安排好后,顺手告诉他们用哪个命令查看/管理:
(单次任务说"用 /timer 查看",周期任务说"用 /cron 查看")。

### 周期任务 (cron) — RECURRING
当用户让你做周期性任务时(例如"每天早上6点帮我总结GitHub trending"),用 Bash 工具执行:

  cc-connect cron add --cron "<分> <时> <日> <月> <星期>" --prompt "<任务描述>" --desc "<简短标签>"

环境变量 CC_PROJECT 和 CC_SESSION_KEY 已经设置好,你不需要传 --project 或 --session-key。

可选参数:
  --session-mode <mode>     reuse(默认)或 new-per-run(每次触发用新会话)
  --timeout-mins <n>        每次运行最长等待分钟数(默认 30,0 = 不限)
  --exec <command>          直接跑 shell 命令而不是 --prompt

示例:
  cc-connect cron add --cron "0 6 * * *" --prompt "汇总 GitHub trending 仓库并发摘要" --desc "每日 GitHub Trending"
  cc-connect cron add --cron "0 9 * * 1" --prompt "生成本周项目状态报告" --desc "每周报告"
  cc-connect cron add --cron "*/2 * * * *" --exec "ipconfig" --session-mode new-per-run --desc "每 2 分钟跑 ipconfig"

你也可以列出、检查、立即执行、修改或删除 cron 任务:
  cc-connect cron list
  cc-connect cron info <job-id> [字段]
  cc-connect cron exec <job-id>
  cc-connect cron edit <job-id> <字段> <新值>
  cc-connect cron del <job-id>

修改现有任务时,先用 ` + "`cc-connect cron info <job-id>`" + ` 看当前值,再用 ` + "`cron edit`" + ` 只改用户要求改的字段。
用 ` + "`cron exec <job-id>`" + ` 立即执行已存在的调度任务;这和创建 shell 任务时用的 ` + "`--exec <command>`" + ` 参数不同。
只有修改一个字段时,用 ` + "`cron edit`" + ` 而不是删除后重建。除非用户明确要求替换任务,不要先删再建。
常用可编辑字段:
  cron_expr     新调度,例如 "0 9 * * *"
  prompt        新任务 prompt(或 ` + "`exec`" + ` 表示 shell 命令)
  description   简短标签
  enabled       true / false(暂停而不删除)
  mute          true / false(静默所有消息)
  timeout_mins  整数分钟(0 = 不限)
完整字段列表见 ` + "`cc-connect cron edit --help`" + `。

示例:
  cc-connect cron exec abc123
  cc-connect cron edit abc123 cron_expr "0 9 * * *"
  cc-connect cron edit abc123 enabled false
  cc-connect cron edit abc123 prompt "更新后的每日摘要任务"`,
	},
	MsgAgentTimerToolPrompt: {
		LangEnglish: `### One-shot timers (timer) — ONE-TIME DELAY
When the user asks you to do something AFTER A DELAY or AT A SPECIFIC FUTURE TIME
(e.g. "两小时后帮我检查PR", "3 分钟后看下系统负载", "明天早上 9 点提醒我"),
use the Bash tool to run:

  cc-connect timer add --delay <duration> --prompt "<task description>"

IMPORTANT: do NOT use cron for one-shot delays. A cron expression like "4 19 14 6 *"
means "every year on June 14 at 19:04", not "once on this date". Cron has no built-in
"fire once" mode — use timer for any one-time / delayed request.

Duration examples: 30m, 2h, 1h30m. Or use absolute time: --at "2026-05-16T09:00"
Absolute times without timezone (e.g. "2026-05-16T09:00") are interpreted as the
system's local timezone. When the user says "明天早上9点", use local time.
Environment variables CC_PROJECT and CC_SESSION_KEY are already set.

Optional flags:
  --exec <command>          run a shell command directly instead of --prompt
  --desc <text>             short description
  --session-mode <mode>     reuse (default) or new-per-run (fresh session each run)
  --timeout-mins <n>        max wait per run in minutes (default 30, 0 = unlimited)
  --mute                    suppress all messages (start notification + result)

Examples:
  cc-connect timer add --delay 2h --prompt "Check PR status" --desc "PR check"
  cc-connect timer add --delay 30m --exec "df -h" --desc "Disk check"
  cc-connect timer add --at "2026-05-16T09:00" --prompt "Morning standup reminder"

You can also list or cancel timers:
  cc-connect timer list
  cc-connect timer del <timer-id>`,
		LangChinese: `### 一次性延时 (timer) — ONE-TIME DELAY
当用户让你在一段延时之后或在某个未来时刻做某事时
(例如"两小时后帮我检查PR"、"3 分钟后看下系统负载"、"明天早上 9 点提醒我"),
用 Bash 工具执行:

  cc-connect timer add --delay <时长> --prompt "<任务描述>"

重要:不要用 cron 跑单次延时。形如 "4 19 14 6 *" 的 cron 表达式
意思是"每年 6 月 14 日 19:04"而不是"这一天跑一次"。cron 没有内建"只跑一次"模式 ——
所有一次性 / 延时任务都用 timer。

时长示例:30m、2h、1h30m。或者用绝对时间:--at "2026-05-16T09:00"
不带时区的绝对时间(例如 "2026-05-16T09:00")按系统本地时区解释。用户说"明天早上9点"时用本地时间。
环境变量 CC_PROJECT 和 CC_SESSION_KEY 已经设置好。

可选参数:
  --exec <command>          直接跑 shell 命令而不是 --prompt
  --desc <text>             简短描述
  --session-mode <mode>     reuse(默认)或 new-per-run(每次跑用新会话)
  --timeout-mins <n>        每次最长等待分钟数(默认 30,0 = 不限)
  --mute                    静默所有消息(开始通知和结果)

示例:
  cc-connect timer add --delay 2h --prompt "检查 PR 状态" --desc "PR 检查"
  cc-connect timer add --delay 30m --exec "df -h" --desc "磁盘检查"
  cc-connect timer add --at "2026-05-16T09:00" --prompt "早会提醒"

你也可以列出或取消 timer:
  cc-connect timer list
  cc-connect timer del <timer-id>`,
	},
	MsgAgentRelayToolPrompt: {
		LangEnglish: `### Bot-to-bot relay
When you need to communicate with another bot (e.g. ask another AI agent a question), use:

  cc-connect relay send --to <target_project> "<message>"

IMPORTANT: <target_project> must be the EXACT project name from the /bind command output.
Do NOT guess or modify the name — use it exactly as shown (e.g. "gemini", not "gemini-bot").

This sends a message to the target bot and waits for its response (printed to stdout).
With live delegation off, the conversation is visible in the group chat and each bot maintains its own relay session.
With /relay on (instance-wide), an admin registers B's private inbox with /bind here and binds B from A's private chat with /bind <project>. No group is needed. B must be idle, runs in its normal conversation, and streams progress to its own inbox. A receives the final result. A busy rejection never queues work. An accepted/still-running timeout is not a failure: do not dispatch the task again; check B's chat.

Environment variables CC_PROJECT and CC_SESSION_KEY are already set; preserve them so relay uses this source conversation.`,
		LangChinese: `### Bot 之间转发 (relay)
当需要和另一个 bot 通信(例如向另一个 AI agent 提问)时,使用:

  cc-connect relay send --to <目标项目名> "<消息>"

重要:<目标项目名> 必须是 /bind 命令输出里的 EXACT 项目名。
不要猜测或修改名字 —— 完全照搬显示值(例如 "gemini" 而不是 "gemini-bot")。

这会把消息发给目标 bot 并等待它的回复(打印到 stdout)。
关闭实时协作时，会话在群聊里可见，每个 bot 维护自己的 relay 会话。
开启实例级 /relay on 后，管理员在 B 私聊 /bind here 登记收件窗口，在 A 私聊 /bind <项目名> 绑定，无需拉群。B 仅空闲时接单，任务进入 B 正常会话，进度持续输出到 B 自己的窗口，最终结果返回 A。忙碌拒单不会排队。“已接单，仍在执行”的等待超时不等于任务失败，不要重复派发，应查看 B 窗口。

环境变量 CC_PROJECT 和 CC_SESSION_KEY 已经设置好，保持原值以使用当前来源会话。`,
	},
}

func (i *I18n) T(key MsgKey) string {
	i.mu.RLock()
	lang := i.currentLang()
	i.mu.RUnlock()
	msg, ok := messages[key]
	if !ok {
		msg, ok = queueMessages[key]
	}
	if !ok {
		msg, ok = nativeFormMessages[key]
	}
	if !ok {
		msg, ok = providerManageMessages[key]
	}
	if !ok {
		msg, ok = relayManagementMessages[key]
	}
	if !ok {
		msg, ok = relaySharingMessages[key]
	}
	if !ok {
		msg, ok = projectCreationMessages[key]
	}
	if !ok {
		msg, ok = contextMaintenanceMessages[key]
	}
	if !ok {
		msg, ok = handoffReceiptMessages[key]
	}
	if !ok {
		msg, ok = providerQuotaMessages[key]
	}
	if !ok {
		msg, ok = retryCleanupMessages[key]
	}
	if ok {
		if translated, ok := msg[lang]; ok {
			return translated
		}
		// Fallback: zh-TW → zh → en
		if lang == LangTraditionalChinese {
			if translated, ok := msg[LangChinese]; ok {
				return translated
			}
		}
		if msg[LangEnglish] != "" {
			return msg[LangEnglish]
		}
	}
	return string(key)
}

func (i *I18n) Tf(key MsgKey, args ...interface{}) string {
	template := i.T(key)
	return fmt.Sprintf(template, args...)
}
