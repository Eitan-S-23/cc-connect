package codex

import (
	"bufio"
	"context"
	"encoding/json"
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
	defaultCodexReasoningEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	validReasoningEffortRe       = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
)

const codexReasoningCacheTTL = 5 * time.Minute

type codexReasoningCatalog struct {
	fingerprint string
	fetchedAt   time.Time
	byModel     map[string][]string
	union       []string
}

var (
	codexReasoningMu    sync.Mutex
	codexReasoningCache *codexReasoningCatalog
	// probeCodexReasoningFn is overridable in unit tests.
	probeCodexReasoningFn = probeCodexReasoningEfforts
)

func codexBinaryFingerprint(cmd string) string {
	if cmd == "" {
		cmd = "codex"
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
	// On Windows npm installs, codex.cmd rarely changes size while package.json updates on every upgrade.
	pkgPath := filepath.Join(filepath.Dir(resolved), "node_modules", "@openai", "codex", "package.json")
	if pkgInfo, err := os.Stat(pkgPath); err == nil {
		fp += fmt.Sprintf("|pkg:%d:%d", pkgInfo.Size(), pkgInfo.ModTime().UnixNano())
	}
	return fp
}

func (a *Agent) dynamicReasoningEfforts() []string {
	if a.protectionEnabled() {
		return append([]string(nil), defaultCodexReasoningEfforts...)
	}
	fp := codexBinaryFingerprint("codex")
	now := time.Now()

	codexReasoningMu.Lock()
	cached := codexReasoningCache
	if cached != nil && cached.fingerprint == fp && now.Sub(cached.fetchedAt) < codexReasoningCacheTTL {
		codexReasoningMu.Unlock()
		return selectCodexEfforts(cached, a.GetModel())
	}
	codexReasoningMu.Unlock()

	byModel, union := probeCodexReasoningFn()
	if len(union) == 0 {
		// Fall back to cached models JSON if app-server probe failed.
		byModel, union = readCodexReasoningFromCacheFiles()
	}
	if len(union) == 0 {
		return append([]string(nil), defaultCodexReasoningEfforts...)
	}

	entry := &codexReasoningCatalog{
		fingerprint: fp,
		fetchedAt:   now,
		byModel:     byModel,
		union:       union,
	}
	codexReasoningMu.Lock()
	codexReasoningCache = entry
	codexReasoningMu.Unlock()

	return selectCodexEfforts(entry, a.GetModel())
}

func selectCodexEfforts(cat *codexReasoningCatalog, model string) []string {
	if cat == nil {
		return append([]string(nil), defaultCodexReasoningEfforts...)
	}
	model = strings.TrimSpace(model)
	if model != "" {
		if efforts := cat.byModel[model]; len(efforts) > 0 {
			return append([]string(nil), efforts...)
		}
		lower := strings.ToLower(model)
		for k, efforts := range cat.byModel {
			if strings.ToLower(k) == lower && len(efforts) > 0 {
				return append([]string(nil), efforts...)
			}
		}
	}
	if len(cat.union) > 0 {
		return append([]string(nil), cat.union...)
	}
	return append([]string(nil), defaultCodexReasoningEfforts...)
}

func probeCodexReasoningEfforts() (map[string][]string, []string) {
	codexBin, err := exec.LookPath("codex")
	if err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, codexBin, "app-server")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil
	}
	if err := cmd.Start(); err != nil {
		return nil, nil
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"cc-connect","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"model/list","params":{}}`,
	}
	for _, req := range requests {
		if _, err := fmt.Fprintln(stdin, req); err != nil {
			return nil, nil
		}
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				Data []struct {
					ID                        string `json:"id"`
					Model                     string `json:"model"`
					SupportedReasoningEfforts []struct {
						ReasoningEffort string `json:"reasoningEffort"`
					} `json:"supportedReasoningEfforts"`
				} `json:"data"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil || resp.ID != 2 {
			continue
		}
		byModel := make(map[string][]string)
		seenUnion := make(map[string]bool)
		var union []string
		for _, m := range resp.Result.Data {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				mid = strings.TrimSpace(m.Model)
			}
			var efforts []string
			seenModel := make(map[string]bool)
			for _, e := range m.SupportedReasoningEfforts {
				lv := normalizeReasoningEffort(e.ReasoningEffort)
				if lv == "" || seenModel[lv] {
					continue
				}
				seenModel[lv] = true
				efforts = append(efforts, lv)
				if !seenUnion[lv] {
					seenUnion[lv] = true
					union = append(union, lv)
				}
			}
			if mid != "" && len(efforts) > 0 {
				byModel[mid] = efforts
			}
		}
		return byModel, union
	}
	return nil, nil
}

func readCodexReasoningFromCacheFiles() (map[string][]string, []string) {
	codexHome, _ := resolveCodexHome(nil)
	if codexHome == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(codexHome, "models_cache.json"))
	if err != nil {
		return nil, nil
	}
	var payload struct {
		Models []struct {
			Slug                     string `json:"slug"`
			SupportedReasoningLevels []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(b, &payload); err != nil {
		return nil, nil
	}
	byModel := make(map[string][]string)
	seenUnion := make(map[string]bool)
	var union []string
	for _, m := range payload.Models {
		var efforts []string
		seenModel := make(map[string]bool)
		for _, lv := range m.SupportedReasoningLevels {
			e := normalizeReasoningEffort(lv.Effort)
			if e == "" || seenModel[e] {
				continue
			}
			seenModel[e] = true
			efforts = append(efforts, e)
			if !seenUnion[e] {
				seenUnion[e] = true
				union = append(union, e)
			}
		}
		if m.Slug != "" && len(efforts) > 0 {
			byModel[m.Slug] = efforts
		}
	}
	return byModel, union
}
