package main

import (
	"strings"
	"testing"
)

func TestRelayMessageLimitCannotBeOverridden(t *testing.T) {
	for _, args := range [][]string{{"--limit", "other"}, {"--limit", "readonly", "--limit", "full"}, {"--limit", "readonly"}} {
		req, err := parseRelayMessage(append(args, "worker", "review"), nil, func(string) string { return "source" })
		if (err == nil) != (len(args) == 2 && args[1] == "readonly") || err == nil && req.Limit != "readonly" {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestRelayAsyncPreservesMessageAndTarget(t *testing.T) {
	req, err := parseRelayMessage([]string{"--async", "--to", "worker", "--message", "do work"}, strings.NewReader(""), func(string) string { return "fixture" })
	if err != nil || !req.Async || req.Message != "do work" || req.To != "worker" {
		t.Fatal(err, req)
	}
}

func TestRelayMessagePreservesTargetWorkspace(t *testing.T) {
	req, err := parseRelayMessage([]string{"--to", "worker", "--workspace", ".worktrees/review", "--message", "inspect"}, strings.NewReader(""), func(string) string { return "source" })
	if err != nil || req.Workspace != ".worktrees/review" || req.To != "worker" {
		t.Fatal(err, req)
	}
	if _, err := parseRelayMessage([]string{"--to", "worker", "--workspace", "one", "--workspace", "two", "--message", "inspect"}, strings.NewReader(""), func(string) string { return "source" }); err == nil {
		t.Fatal("duplicate target workspace was accepted")
	}
}

func TestRelayMessageRejectsPreviouslyDiscardedTrailingArguments(t *testing.T) {
	_, err := parseRelayMessage([]string{"--to", "claude2@huawei1", "--message", "partial text", "lost remainder"}, strings.NewReader(""), func(string) string { return "fixture" })
	if err == nil || !strings.Contains(err.Error(), "nothing was sent") {
		t.Fatal(err)
	}
}

func TestRelayMessageStdinPreservesExactText(t *testing.T) {
	text := "A quoted \"task\"\nWindows D:\\repo\\file\nUnicode: \u4e2d\u6587\n"
	req, err := parseRelayMessage([]string{"--to", "b@pc", "--message-file", "-"}, strings.NewReader(text), func(string) string { return "fixture" })
	if err != nil || req.Message != text {
		t.Fatal(req.Message, err)
	}
	for _, invalid := range []string{strings.Repeat("x", 33<<10), strings.Repeat("\n", 20<<10), string([]byte{255}), "  "} {
		if _, err := parseRelayMessage([]string{"--to", "b@pc", "--message-file", "-"}, strings.NewReader(invalid), func(string) string { return "fixture" }); err == nil {
			t.Fatal("invalid message accepted")
		}
	}
}
