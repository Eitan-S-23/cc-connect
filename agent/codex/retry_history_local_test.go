package codex

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func codexLocalRetryEvidence(request *core.RetryHistoryRequest) {
	for i := range request.Failed {
		cp := &request.Failed[i]
		cp.ChainID, cp.AttemptID = "chain", fmt.Sprintf("attempt-%d", i)
		cp.LocalInputID, cp.LocalInputDigest = fmt.Sprintf("local-input-%d", i), cp.PromptDigest
		cp.LocalResultID, cp.LocalResultDigest = fmt.Sprintf("local-result-%d", i), core.RecoveryContextDigest(strings.Repeat("upstream quota limit error ", 30))
	}
	request.Succeeded.ChainID, request.Succeeded.AttemptID, request.Succeeded.Succeeded = "chain", "successful-attempt", true
}

func TestRetryHistoryCodexLocalSyncReturnsOnlyActuallyCleanedRecords(t *testing.T) {
	home, _, _, request, _ := codexRetryFixture(t, 3, true)
	codexLocalRetryEvidence(&request)
	a := &Agent{codexHome: home, workDir: home}
	result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
	if err != nil || result.Requests != 1 {
		t.Fatal("native cleanup failed", result, err)
	}
	seen := make(map[string]core.RetryHistoryLocalEdit)
	for _, edit := range result.LocalHistoryEdits {
		seen[edit.EntryID] = edit
	}
	if len(seen) != 3 || seen["local-input-2"].Role != "user" || seen["local-result-0"].Role != "assistant" || seen["local-result-2"].Role != "assistant" {
		t.Fatal("native cleanup did not return its exact local edits", result.LocalHistoryEdits)
	}
	for _, protected := range []string{"local-input-0", "local-input-1", "local-result-1", "successful-input", "successful-output"} {
		if _, found := seen[protected]; found {
			t.Fatal("original, useful or successful input was offered for local removal", protected)
		}
	}
}

func TestRetryHistoryCodexLocalSyncRejectsProjectionFailureAndDifferentLocalOutput(t *testing.T) {
	for _, mode := range []string{"projection", "different-output"} {
		t.Run(mode, func(t *testing.T) {
			home, name, original, request, db := codexRetryFixture(t, 3, true)
			codexLocalRetryEvidence(&request)
			if mode == "projection" {
				if _, err := db.Exec("UPDATE thread_history_projection_state SET next_rollout_byte_offset=1 WHERE thread_id=?", encryptedCleanupTestID); err != nil {
					t.Fatal(err)
				}
			} else {
				for i := range request.Failed {
					request.Failed[i].LocalResultDigest = core.RecoveryContextDigest("useful different local output")
				}
			}
			a := &Agent{codexHome: home, workDir: home}
			result, err := a.CleanRetryHistory(context.Background(), encryptedCleanupTestID, request)
			if mode == "projection" {
				after, readErr := os.ReadFile(name)
				if err == nil || readErr != nil || len(result.LocalHistoryEdits) != 0 || string(after) != string(original) {
					t.Fatal("rejected native maintenance authorized local edits", result, err)
				}
			} else if err != nil || len(result.LocalHistoryEdits) != 1 || result.LocalHistoryEdits[0].EntryID != "local-input-2" {
				t.Fatal("native failure text was applied to different useful local output", result, err)
			}
		})
	}
}
