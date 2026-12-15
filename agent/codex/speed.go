package codex

import "strings"

func normalizeSpeedMode(mode string) (string, bool) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	mode = strings.NewReplacer("-", "", "_", "", " ", "").Replace(mode)
	switch mode {
	case "", "standard", "fast", "ultrafast":
		return mode, true
	default:
		return "", false
	}
}

// Codex's service-tier names are distinct from the UI labels. "default"
// explicitly selects standard speed, overriding a saved accelerated tier.
func speedServiceTier(mode string) string {
	switch mode {
	case "standard":
		return "default"
	case "fast":
		return "priority"
	case "ultrafast":
		return "ultrafast"
	default:
		return ""
	}
}

func (a *Agent) SetSpeedMode(mode string) {
	if mode, valid := normalizeSpeedMode(mode); valid {
		a.mu.Lock()
		a.speedMode = mode
		a.mu.Unlock()
	}
}

func (a *Agent) GetSpeedMode() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.speedMode
}

func (a *Agent) AvailableSpeedModes() []string {
	return []string{"standard", "fast", "ultrafast"}
}
