package config

import (
	"testing"
	"time"
)

func TestDisplayCompletionTimezoneOverrideAndValidation(t *testing.T) {
	cfg := &Config{}
	at := time.Date(2026, 12, 5, 16, 1, 0, 0, time.UTC)
	if at.In(EffectiveCompletionLocation(cfg, nil)).Day() != 6 {
		t.Fatal("default completion time must use UTC+08:00")
	}
	utc, local := "UTC", "Local"
	cfg.Display.CompletionTimezone = &utc
	proj := &ProjectConfig{Display: &DisplayConfig{CompletionTimezone: &local}}
	if EffectiveCompletionLocation(cfg, nil) != time.UTC || EffectiveCompletionLocation(cfg, proj) != time.Local {
		t.Fatal("project/global timezone precedence lost")
	}
	bad := "not/a/timezone"
	proj.Display.CompletionTimezone = &bad
	if err := validateDisplayConfig("projects.display", proj.Display); err == nil {
		t.Fatal("invalid timezone accepted")
	}
	berlin := "Europe/Berlin"
	proj.Display.CompletionTimezone = &berlin
	if err := validateDisplayConfig("projects.display", proj.Display); err != nil {
		t.Fatal("embedded IANA database unavailable", err)
	}
	_, offset := at.In(EffectiveCompletionLocation(cfg, proj)).Zone()
	if offset != 60*60 {
		t.Fatal("IANA timezone offset ignored")
	}
}
