package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

// The protected mount has a private per-process delivery channel. Route it
// before any ordinary config, startup, update, hook or logging path.
func protectedCLI() bool {
	return os.Getenv("CC_CONNECT_BIN") == credentialguard.BridgeCLI || os.Args[0] == credentialguard.BridgeCLI
}

func protectedRequestPath() string { return credentialguard.BridgeRequest }

func commandClient(sockPath string) *http.Client {
	if protectedCLI() {
		return credentialguard.DeliveryClient()
	}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", sockPath)
		},
	}}
}

func sendAttachmentLimit() int64 {
	if !protectedCLI() {
		return resolveMaxAttachmentSize(loadSendConfigBestEffort())
	}
	if n, err := strconv.ParseInt(os.Getenv("CC_PROTECTED_MAX_BYTES"), 10, 64); err == nil && n > 0 {
		return n
	}
	return core.DefaultMaxAttachmentSize
}

func runProtectedCLI(args []string) {
	if len(args) > 1 && validProtectedCommand(args) {
		switch args[0] {
		case "send":
			runSend(args[1:])
			return
		case "cron":
			runCron(args[1:])
			return
		}
	}
	fmt.Fprintln(os.Stderr, "Protected session · cc-connect send --file/--image/--audio/--video <path> [-m caption] | cron add/list/info/edit/del (if authorized)")
	os.Exit(1)
}

func validProtectedCommand(args []string) bool {
	if len(args) < 2 {
		return false
	}
	for _, opt := range args[1:] {
		name, _, _ := strings.Cut(opt, "=")
		switch name {
		case "-s", "-p", "--project", "--session", "--session-key", "--data-dir", "--cwd", "--work-dir", "--exec", "--tts", "--at-all", "--at-users", "--stdin", "--mode", "--session-mode", "--timeout", "--silent":
			return false
		}
	}
	switch args[0] {
	case "send":
		return true
	case "cron":
		switch args[1] {
		case "add", "list", "info", "edit", "del":
			return true
		}
	}
	return false
}
