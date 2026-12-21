package antigravity

import (
	"strings"
	"testing"
)

func TestAgyWindowsHookUsesNativeShellQuoting(t *testing.T) {
	executable := `C:\Program Files\CC & Connect\hunter's.exe`
	command, err := agyPermissionHookCommand(executable, "windows")
	if err != nil {
		t.Fatal(err)
	}
	if command != `"`+executable+`" _agy-permission-hook` {
		t.Fatalf("Windows hook still uses POSIX quoting: %q", command)
	}
	for _, suffix := range []string{"%PATH%.exe", "!EXPAND!.exe", "bad\n.exe", "bad\r.exe", "bad\x00.exe", `bad".exe`} {
		if _, err := agyPermissionHookCommand(`C:\CC\`+suffix, "windows"); err == nil {
			t.Fatalf("unsafe Windows expansion accepted: %q", suffix)
		}
	}
}

func TestAgyUnixHookRetainsPOSIXQuoting(t *testing.T) {
	command, err := agyPermissionHookCommand("/opt/CC Connect/it's-safe", "linux")
	if err != nil || !strings.HasPrefix(command, "'/opt/CC Connect/it'") || !strings.HasSuffix(command, "' _agy-permission-hook") {
		t.Fatalf("POSIX quoting changed: command=%q err=%v", command, err)
	}
}
