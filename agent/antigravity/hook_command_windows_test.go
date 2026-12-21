package antigravity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAgyWindowsHookCommandRunsThroughCMD(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "CC & Connect")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(directory, "hook's.cmd")
	if err := os.WriteFile(executable, []byte("@echo off\r\necho CC_HOOK_ARGS=%*\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command, err := agyPermissionHookCommand(executable, "windows")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
	cmd.Dir = directory
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "CC_HOOK_ARGS=_agy-permission-hook" {
		t.Fatalf("native Windows hook command failed: output=%q err=%v", output, err)
	}
}
