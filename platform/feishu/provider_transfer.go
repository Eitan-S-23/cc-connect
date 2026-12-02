package feishu

import "strings"

func isProviderTransferCardCommand(action string) bool {
	if !strings.HasPrefix(action, "cmd:") {
		return false
	}
	args := strings.Fields(strings.TrimPrefix(action, "cmd:"))
	return len(args) >= 2 && args[0] == "/provider" && (args[1] == "export" || args[1] == "import")
}
