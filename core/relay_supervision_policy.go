package core

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// Authorization prose is not a credential. Keep header/assignment forms and
// JSON-escaped control boundaries blocked without matching "task-lifecycle".
var sensitiveReview = regexp.MustCompile(`(?i)(authorization(?:\\*["']\s*|\s*)[:=]|api[_-]?key|password|passphrase|private[_ -]?key|access[_-]?token|bearer |secret|cookie|(?:\b|\\[bfnrt]|\\u00[01][0-9a-f])sk-[a-z0-9_-]{12,}|gh[pousr]_[a-z0-9]{12,})`)

func workerReviewRequest(id string, ev Event) (relayReviewRequest, bool) {
	r := relayReviewRequest{Task: id, ID: relaytask.NewID(), Tool: ev.ToolName, Questions: ev.Questions}
	if len(ev.Questions) > 0 {
		raw, err := json.Marshal(ev.Questions)
		return r, ev.ToolName == "AskUserQuestion" && err == nil && len(raw) < 7000 && !sensitiveReview.Match(raw)
	}
	if ev.ToolName == "AskUserQuestion" || ev.ToolName == "" || len(ev.ToolInputRaw) == 0 {
		return r, false
	}
	if ev.ToolName == "Bash" {
		cmd, _ := ev.ToolInputRaw["command"].(string)
		if strings.HasPrefix(cmd, "cc-connect relay ask "+id+" ") {
			// Translate only a single literal question. Never execute or approve the shell.
			s := strings.TrimSpace(strings.TrimPrefix(cmd, "cc-connect relay ask "+id+" "))
			if len(s) < 3 || len(s) > 4096 || s[0] != s[len(s)-1] || s[0] != '\'' && s[0] != '"' || strings.ContainsAny(s[1:len(s)-1], string(s[0])+"\r\n") || sensitiveReview.MatchString(s) {
				return r, false
			}
			r.Tool = "AskUserQuestion"
			r.Questions = []UserQuestion{{Question: s[1 : len(s)-1]}}
			return r, true
		}
		if cmd == "" || strings.Contains(cmd, "cc-connect relay ask") {
			return r, false
		}
	}
	raw, err := json.Marshal(ev.ToolInputRaw)
	if err != nil || len(raw) > 6000 || sensitiveReview.Match(raw) {
		return r, false
	}
	r.Input = string(raw)
	return r, true
}
