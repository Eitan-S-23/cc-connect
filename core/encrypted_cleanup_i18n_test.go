package core

import (
	"errors"
	"strings"
	"testing"
)

func TestEncryptedCleanupTranslationsAndHelp(t *testing.T) {
	keys := []MsgKey{MsgCleanEncrypted, MsgEncryptedCleanupButton, MsgEncryptedCleanupOffer,
		MsgEncryptedCleanupUsage, MsgEncryptedCleanupUnsupported, MsgEncryptedCleanupNoSession,
		MsgEncryptedCleanupStale, MsgEncryptedCleanupSuccess, MsgEncryptedCleanupUnchanged,
		MsgEncryptedCleanupFailed, MsgEncryptedCleanupTitle, MsgEncryptedCleanupMenu,
		MsgEncryptedCleanupEnable, MsgEncryptedCleanupDisable, MsgEncryptedCleanupEnabled,
		MsgEncryptedCleanupDisabled, MsgEncryptedCleanupAutoStart, MsgEncryptedCleanupAutoDone,
		MsgEncryptedCleanupAutoExhausted, MsgEncryptedCleanupBackup, MsgEncryptedQueuePaused,
		MsgEncryptedQueueHeld, MsgEncryptedQueueResumeFailed}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		for _, key := range keys {
			if strings.TrimSpace(messages[key][lang]) == "" {
				t.Errorf("%s lacks translation %s", key, lang)
			}
		}
		if !strings.Contains(NewI18n(lang).T(MsgHelp), "/clean-encrypted") {
			t.Errorf("help in %s omits encrypted cleanup", lang)
		}
	}
	e, p, _, a, source := newEncryptedTestFixture(t)
	if e.sendSessionRecoveryOffer(p, "ctx", a, source, "ordinary error", errors.New("401 unauthorized")) {
		t.Fatal("ordinary failure produced a cleanup card")
	}
	if !e.sendSessionRecoveryOffer(p, "ctx", a, source, "invalid encrypted content", errors.New("invalid_encrypted_content")) {
		t.Fatal("encrypted failure did not produce an interactive recovery card")
	}
	buttons := encryptedButtons(p.lastCard(t))
	if len(buttons) != 2 || buttons[0].Value != encryptedCleanupAction("broken-thread", source) ||
		buttons[1].Value != recoveryAction("broken-thread", source) {
		t.Fatal("encrypted recovery card lacks both current-thread choices")
	}
	e.SetDisabledCommands([]string{"clean-encrypted"})
	e.sendSessionRecoveryOffer(p, "ctx", a, source, "invalid encrypted content", errors.New("invalid_encrypted_content"))
	if buttons := encryptedButtons(p.lastCard(t)); len(buttons) != 1 || buttons[0].Value != recoveryAction("broken-thread", source) {
		t.Fatal("disabled cleanup remained actionable")
	}
}
