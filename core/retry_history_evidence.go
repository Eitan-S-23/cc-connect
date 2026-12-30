package core

import (
	"errors"
	"regexp"
	"strings"
)

var retryHistoryRateLimit = regexp.MustCompile(`(?i)(?:rate[_ -]?limit|too many requests|(?:^|[\s"':=])429(?:$|[\s,"'}]))`)
var retryHistoryServerFailure = regexp.MustCompile(`(?i)(?:server_error|upstream_error|overloaded_error|(?:^|[\s"':=])50[0234](?:$|[\s,"'}]))`)

func retryHistoryFailureKind(err error) string {
	if err == nil || errors.Is(err, ErrSessionResumeUnsafe) {
		return ""
	}
	text := err.Error()
	if retryHistoryRateLimit.MatchString(text) {
		return "rate_limit"
	}
	if retryHistoryServerFailure.MatchString(text) {
		return "server_error"
	}
	return ""
}

func (e *Engine) retryHistoryError(state *interactiveState, err error) string {
	state.mu.Lock()
	agent := state.agent
	state.mu.Unlock()
	if agent == nil {
		agent = e.agent
	}
	return e.contextMaintenanceError(agent, err)
}

// Evidence is captured in the owning live turn, never reconstructed by searching
// unrelated logs. Adapters must still match the native input and reject useful work.
func (cp RetryHistoryCheckpoint) HasBridgeFailureProof(success RetryHistoryCheckpoint) bool {
	return cp.ThreadID != "" && cp.ThreadID == success.ThreadID && cp.StoreDigest != "" && cp.StoreDigest == success.StoreDigest &&
		cp.ChainID != "" && cp.ChainID == success.ChainID && cp.AttemptID != "" && success.AttemptID != "" && cp.AttemptID != success.AttemptID &&
		!cp.Succeeded && success.Succeeded && (cp.FailureKind == "rate_limit" || cp.FailureKind == "server_error")
}

func RetryHistoryReplacement(text string) string {
	if len(text) > len("[retry]") {
		return "[retry]"
	}
	if len(text) > 1 {
		return "."
	}
	return text
}

func (state *interactiveState) retryHistoryLogFields(outcome string, terminal bool) []any {
	state.mu.Lock()
	defer state.mu.Unlock()
	run := state.retryHistory
	if run == nil {
		return nil
	}
	cp := run.current
	if outcome == "failed" {
		cp = run.lastResult
	} else if cp == nil {
		cp = run.succeeded
	}
	if cp == nil || strings.TrimSpace(cp.ChainID) == "" {
		return nil
	}
	return []any{"chain_id", cp.ChainID, "request_id", cp.AttemptID, "checkpoint_thread", cp.ThreadID, "native_offset", cp.Offset,
		"prefix_sha256", cp.PrefixDigest, "prompt_sha256", cp.PromptDigest, "outcome", outcome, "native_terminal", terminal,
		"failure_kind", cp.FailureKind}
}
