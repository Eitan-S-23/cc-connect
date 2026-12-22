package core

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRelayReviewTaskFilenameNotSecret(t *testing.T) {
	for _, command := range []string{
		"mktemp /tmp/claude1-task-lifecycle-20261222-XXXXXX.txt",
		"set -euo pipefail\ntest_file=\"/tmp/claude1-task-lifecycle-20261222-$(date +%s)-$$.txt\"\nset -C\n: > \"$test_file\"",
		`type D:\repo\task-lifecycle-20261222\result.txt`,
	} {
		t.Run(command, func(t *testing.T) {
			request, ok := workerReviewRequest(strings.Repeat("a", 48), reviewTool(command))
			if !ok {
				t.Fatal("ordinary task filename treated as credential")
			}
			encoded, err := json.Marshal(request)
			if err != nil || sensitiveReview.Match(encoded) {
				t.Fatal("ordinary task filename rejected by supervisor request validation", err)
			}
		})
	}
}

func TestRelayReviewCredentialTokenStillBlocked(t *testing.T) {
	for _, command := range []string{
		"export API_KEY=test",
		"export AUTHORIZATION=opaque-value",
		"export HTTP_AUTHORIZATION = opaque-value",
		`curl -H 'Authorization: Basic opaque-value'`,
		`send {"Authorization":"opaque-value"}`,
		`send {"headers":{"Authorization":"opaque-value"}}`,
		"echo sk-abcdefghijklmnop",
		`echo "sk-proj-abcdefghijklmnop"`,
		"echo value=sk-abcdefghijklmnop",
		"cat /tmp/sk-abcdefghijklmnop",
		"cat /tmp/task-sk-abcdefghijklmnop.txt",
		"echo ghp_abcdefghijklmnop",
		"echo Bearer opaque-value",
		"echo\nsk-abcdefghijklmnop",
		"echo\tsk-abcdefghijklmnop",
		"echo\rsk-abcdefghijklmnop",
		"echo\x01sk-abcdefghijklmnop",
	} {
		t.Run(command, func(t *testing.T) {
			if _, ok := workerReviewRequest(strings.Repeat("a", 48), reviewTool(command)); ok {
				t.Fatal("credential-bearing tool arguments sent to supervisor")
			}
			encoded, err := json.Marshal(relayReviewRequest{Tool: "Bash", Input: command})
			if err != nil || !sensitiveReview.Match(encoded) {
				t.Fatal("credential-bearing supervisor request no longer rejected", err)
			}
		})
	}
}

func TestRelayReviewAuthorizationProseReachesInheritedConsent(t *testing.T) {
	f, a, task := startSourceConsentTask(t)
	command := "cc-connect relay send --to claude --async --message-file - <<'EOF'\n" +
		"AUTHORIZATION-INHERITANCE ACCEPTANCE RULE\n" +
		"Use existing source YOLO tool authorization, not per-tool model approvals.\n" +
		"Only automatic inherited tool authorization within existing limits is allowed.\nEOF"
	request, ok := workerReviewRequest(task.ID, reviewTool(command))
	if !ok {
		t.Fatal("ordinary authorization prose treated as credential")
	}
	encoded, err := json.Marshal(request)
	if err != nil || sensitiveReview.Match(encoded) {
		t.Fatal("authorization prose rejected after nested request encoding", err)
	}
	f.as.events <- reviewTool(command)
	awaitDecision(t, f.as, "allow")
	saved, err := f.rm.tasks.Get(task.ID)
	if err != nil || len(saved.ReviewAudit) != 1 || saved.ReviewAudit[0].Actor != "source-mode" || len(a.reviews) != 0 {
		t.Fatal("delegation prose lost existing original-source consent", err)
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "delegation request accepted"}
}

func TestRelayReviewTaskFilenameReachesOriginalSupervisor(t *testing.T) {
	f, a, source, gen := startConversationReview(t, true)
	t.Cleanup(func() { source.UnlockWithoutUpdate(gen) })
	r := f.request()
	r.Async = true
	response, err := f.rm.Send(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	liveAwaitPrompt(t, f.as)
	command := "mktemp /tmp/claude1-task-lifecycle-20261222-XXXXXX.txt"
	f.as.events <- reviewTool(command)
	st := f.a.interactiveStates[f.a.interactiveKeyForSessionKey(r.SessionKey)]
	select {
	case prompt := <-st.agentSession.(*steerCardWorker).inputs:
		if !strings.Contains(prompt, command) {
			t.Fatal("original supervisor received a different tool request")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ordinary task filename bypassed original supervisor review")
	}
	task, err := f.rm.tasks.Get(response.TaskID)
	if err != nil || task.ReviewState != "agent" {
		t.Fatal("original supervisor review missing", err)
	}
	if err := f.rm.modelReview("a", r.SessionKey, task.ID, task.ReviewID, `{"Decision":"allow"}`); err != nil {
		t.Fatal(err)
	}
	awaitDecision(t, f.as, "allow")
	task, err = f.rm.tasks.Get(task.ID)
	if err != nil || len(task.ReviewAudit) != 1 || task.ReviewAudit[0].Actor != "main-agent" || len(a.reviews) != 0 {
		t.Fatal("original supervisor audit missing or separate reviewer created", err)
	}
	f.as.events <- Event{Type: EventResult, Done: true, Content: "approved fixture command"}
}
