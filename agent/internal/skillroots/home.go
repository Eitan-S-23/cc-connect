package skillroots

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NativeDir resolves a CLI's own store, never a project/plugin discovery root.
// Relative home overrides are not safe installation targets.
func NativeDir(configKey, suffix string, layers ...[]string) string {
	value := func(key string) string {
		for i := len(layers) - 1; i >= 0; i-- {
			for j := len(layers[i]) - 1; j >= 0; j-- {
				k, v, ok := strings.Cut(layers[i][j], "=")
				if ok && (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
					return v
				}
			}
		}
		return os.Getenv(key)
	}
	var dir string
	if configKey != "" {
		dir = value(configKey)
	}
	if dir == "" {
		key := "HOME"
		if runtime.GOOS == "windows" {
			key = "USERPROFILE"
		}
		home := value(key)
		if !filepath.IsAbs(home) {
			return ""
		}
		dir = filepath.Join(home, suffix)
	}
	if !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) == filepath.Clean(dir) {
		return ""
	}
	return filepath.Join(dir, "skills")
}
