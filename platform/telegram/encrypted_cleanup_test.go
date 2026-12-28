package telegram

import "testing"

func TestEncryptedCleanupSlashMenuUsesRegisteredAlias(t *testing.T) {
	if got := sanitizeTelegramCommand("clean-encrypted"); got != "clean_encrypted" {
		t.Fatalf("slash menu produced unregistered cleanup alias %q", got)
	}
}
