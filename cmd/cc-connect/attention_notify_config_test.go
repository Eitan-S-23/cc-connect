package main

import (
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
)

func TestAttentionNotifyConfigKeepsDefaultsWhenDisabled(t *testing.T) {
	f := false
	for _, cfg := range []config.AttentionNotifyConfig{{}, {Enabled: &f}} {
		got := attentionNotifyConfig(cfg)
		if got.Enabled || !got.OnTurnComplete || !got.OnQuestion || !got.OnPermission || !got.OnError || !got.OnInterrupted || !got.MentionUser {
			t.Fatalf("disabled config must retain options for /notify on: %+v", got)
		}
	}
}

func TestAttentionNotifyConfigPreservesExplicitOptions(t *testing.T) {
	f := false
	seconds := 30
	got := attentionNotifyConfig(config.AttentionNotifyConfig{
		Enabled: &f, OnTurnComplete: &f, OnBlocked: &f, OnError: &f, MentionUser: &f,
		Content: "custom", MinDurationSecs: &seconds,
	})
	if got.Enabled || got.OnTurnComplete || got.OnQuestion || got.OnPermission || got.OnError || got.OnInterrupted || got.MentionUser || got.Content != "custom" || got.MinDuration != 30*time.Second {
		t.Fatalf("explicit options were lost: %+v", got)
	}
}

func TestAttentionNotifyConfigMapsLegacyBlockedAndErrorToPairs(t *testing.T) {
	f, tr := false, true
	blocked := attentionNotifyConfig(config.AttentionNotifyConfig{OnBlocked: &f})
	if blocked.OnQuestion || blocked.OnPermission || !blocked.OnError || !blocked.OnInterrupted {
		t.Fatalf("on_blocked=false must disable question and permission only: %+v", blocked)
	}
	errorsOff := attentionNotifyConfig(config.AttentionNotifyConfig{OnError: &f})
	if !errorsOff.OnQuestion || !errorsOff.OnPermission || errorsOff.OnError || errorsOff.OnInterrupted {
		t.Fatalf("on_error=false must disable error and interrupted only: %+v", errorsOff)
	}
	allOn := attentionNotifyConfig(config.AttentionNotifyConfig{OnBlocked: &tr, OnError: &tr})
	if !allOn.OnQuestion || !allOn.OnPermission || !allOn.OnError || !allOn.OnInterrupted {
		t.Fatalf("on_blocked/on_error=true must enable both pairs: %+v", allOn)
	}
}
