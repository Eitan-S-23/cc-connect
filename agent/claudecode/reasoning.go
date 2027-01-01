package claudecode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	defaultClaudeReasoningEfforts = []string{"low", "medium", "high", "xhigh", "max"}
	validClaudeEffortRe           = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	claudeEffortHelpRe            = regexp.MustCompile(`(?s)--effort\s+<[^>]+>.*?\(([^)]+)\)`)
)

const claudeReasoningCacheTTL = 5 * time.Minute

type claudeReasoningCacheEntry struct {
	fingerprint string
	fetchedAt   time.Time
	efforts     []string
}

var (
	claudeReasoningMu    sync.Mutex
	claudeReasoningCache *claudeReasoningCacheEntry
	// probeClaudeReasoningFn is overridable in unit tests.
	probeClaudeReasoningFn = probeClaudeReasoningEfforts
)

func claudeBinaryFingerprint(cmd string) string {
	if cmd == "" {
		cmd = "claude"
	}
	resolved, err := exec.LookPath(cmd)
	if err != nil {
		return cmd
	}
	if real, err := filepath.EvalSymlinks(resolved); err == nil {
		resolved = real
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return resolved
	}
	fp := fmt.Sprintf("%s:%d:%d", resolved, info.Size(), info.ModTime().UnixNano())
	pkgPath := filepath.Join(filepath.Dir(resolved), "node_modules", "@anthropic-ai", "claude-code", "package.json")
	if pkgInfo, err := os.Stat(pkgPath); err == nil {
		fp += fmt.Sprintf("|pkg:%d:%d", pkgInfo.Size(), pkgInfo.ModTime().UnixNano())
	}
	return fp
}

func (a *Agent) dynamicReasoningEfforts() []string {
	if a.protectionEnabled() {
		return append([]string(nil), defaultClaudeReasoningEfforts...)
	}
	fp := claudeBinaryFingerprint("claude")
	now := time.Now()

	claudeReasoningMu.Lock()
	cached := claudeReasoningCache
	if cached != nil && cached.fingerprint == fp && now.Sub(cached.fetchedAt) < claudeReasoningCacheTTL {
		efforts := append([]string(nil), cached.efforts...)
		claudeReasoningMu.Unlock()
		return efforts
	}
	claudeReasoningMu.Unlock()

	efforts := probeClaudeReasoningFn()
	if len(efforts) == 0 {
		return append([]string(nil), defaultClaudeReasoningEfforts...)
	}

	claudeReasoningMu.Lock()
	claudeReasoningCache = &claudeReasoningCacheEntry{
		fingerprint: fp,
		fetchedAt:   now,
		efforts:     append([]string(nil), efforts...),
	}
	claudeReasoningMu.Unlock()

	return efforts
}

func probeClaudeReasoningEfforts() []string {
	claudeBin, err := exec.LookPath("claude")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, claudeBin, "--help").CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil
	}
	return parseClaudeEffortHelp(string(out))
}

func parseClaudeEffortHelp(helpText string) []string {
	m := claudeEffortHelpRe.FindStringSubmatch(helpText)
	if len(m) < 2 {
		return nil
	}
	parts := strings.Split(m[1], ",")
	seen := make(map[string]bool)
	var efforts []string
	for _, part := range parts {
		e := normalizeEffort(part)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		efforts = append(efforts, e)
	}
	return efforts
}
