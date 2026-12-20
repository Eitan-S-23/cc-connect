package claudecode

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// Use the same environment precedence as StartSession without starting its
// provider proxy or reading credentials into a different project's store.
func (a *Agent) sessionProjectDir() (string, error) {
	configDir, workDir, err := a.sessionStorePaths()
	if err != nil {
		return "", err
	}
	return findProjectDirInConfigDir(configDir, workDir), nil
}

func (a *Agent) ManagedSkillDir(_ string) string {
	if a.GetRunAsUser() != "" {
		return ""
	}
	configDir, workDir, err := a.sessionStorePaths()
	if err != nil || configDir == workDir || filepath.Dir(configDir) == configDir {
		return ""
	}
	return filepath.Join(configDir, "skills")
}

func (a *Agent) sessionStorePaths() (string, string, error) {
	a.mu.RLock()
	workDir, spawnOpts := a.workDir, a.spawnOpts
	env := append([]string(nil), a.configEnv...)
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		for key, value := range a.providers[a.activeIdx].Env {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, a.sessionEnv...)
	a.mu.RUnlock()
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return "", "", fmt.Errorf("claudecode: resolve work_dir: %w", err)
	}
	env = core.FilterEnvForSpawn(core.MergeEnv(os.Environ(), env), spawnOpts)
	configDir, err := claudeSessionConfigDir(env, workDir, spawnOpts)
	return configDir, workDir, err
}

func claudeSessionConfigDir(env []string, workDir string, spawnOpts core.SpawnOptions) (string, error) {
	lookup := func(key string) string {
		for i := len(env) - 1; i >= 0; i-- {
			name, value, ok := strings.Cut(env[i], "=")
			if ok && (name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)) {
				return value
			}
		}
		return ""
	}
	configDir := lookup("CLAUDE_CONFIG_DIR")
	if configDir == "" {
		homeKey := "HOME"
		if runtime.GOOS == "windows" {
			homeKey = "USERPROFILE"
		}
		home := lookup(homeKey)
		if spawnOpts.IsolationMode() {
			account, err := user.Lookup(spawnOpts.RunAsUser)
			if err != nil {
				return "", fmt.Errorf("claudecode: resolve session owner: %w", err)
			}
			home = account.HomeDir
		}
		if home == "" {
			return "", fmt.Errorf("claudecode: cannot determine session home")
		}
		configDir = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(configDir) {
		configDir = filepath.Join(workDir, configDir)
	}
	return filepath.Clean(configDir), nil
}

func (a *Agent) sessionFile(sessionID string) (string, error) {
	if sessionID == "" || sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "/\\:") {
		return "", fmt.Errorf("claudecode: invalid session ID")
	}
	dir, err := a.sessionProjectDir()
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", fmt.Errorf("claudecode: project dir not found")
	}
	return filepath.Join(dir, sessionID+".jsonl"), nil
}
