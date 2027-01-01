package claudecode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func claudeLocalRetryEvidence(request *core.RetryHistoryRequest) {
	for i := range request.Failed {
		cp := &request.Failed[i]
		cp.ChainID, cp.AttemptID = "chain", fmt.Sprintf("attempt-%d", i)
		cp.LocalInputID, cp.LocalInputDigest = fmt.Sprintf("local-input-%d", i), cp.PromptDigest
		cp.LocalResultID, cp.LocalResultDigest = fmt.Sprintf("local-result-%d", i), core.RecoveryContextDigest(strings.Repeat("upstream quota failure ", 40))
	}
	request.Succeeded.ChainID, request.Succeeded.AttemptID, request.Succeeded.Succeeded = "chain", "successful-attempt", true
}

func TestRetryHistoryClaudeLocalSyncReturnsOnlyActuallyCleanedRecords(t *testing.T) {
	config, work, _, _, request := claudeRetryFixture(t, 3, true)
	claudeLocalRetryEvidence(&request)
	result, err := cleanClaudeRetryHistory(context.Background(), config, work, claudeRetryID, request, nil)
	if err != nil || result.Requests != 1 {
		t.Fatal("native cleanup failed", result, err)
	}
	seen := make(map[string]core.RetryHistoryLocalEdit)
	for _, edit := range result.LocalHistoryEdits {
		seen[edit.EntryID] = edit
	}
	if len(seen) != 3 || seen["local-input-2"].Role != "user" || seen["local-result-0"].Content == "" || seen["local-result-2"].Content != "" {
		t.Fatal("Claude native cleanup did not return its exact local edits", result.LocalHistoryEdits)
	}
	for _, protected := range []string{"local-input-0", "local-input-1", "local-result-1"} {
		if _, found := seen[protected]; found {
			t.Fatal("original or useful input was offered for local removal", protected)
		}
	}
}

func TestRetryHistoryClaudeLocalSyncRollbackDoesNotAuthorizeLocalEdits(t *testing.T) {
	config, work, name, original, request := claudeRetryFixture(t, 3, false)
	claudeLocalRetryEvidence(&request)
	result, err := cleanClaudeRetryHistory(context.Background(), config, work, claudeRetryID, request, func() error { return errors.New("after-rename failure") })
	after, readErr := os.ReadFile(name)
	if err == nil || readErr != nil || string(after) != string(original) || len(result.LocalHistoryEdits) != 0 {
		t.Fatal("rolled-back native cleanup authorized local changes", result, err, readErr)
	}
}
