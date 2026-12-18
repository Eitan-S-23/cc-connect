package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// This is live tool documentation, like AgentSystemPromptHeader. It is supplied
// only by an explicit administrator action and never written to memory files.
func (rm *RelayManager) buildRelaySetupGuide(ctx context.Context, op relaySetupOperation) (string, string, error) {
	targets, err := rm.BoundTargets(op.Owner.Project, op.Owner.Session)
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CC Connect Relay usage (%s). Current project: %q.\n", relaySetupVersion, op.Owner.Project)
	b.WriteString("The user explicitly requested this instruction in the existing conversation. This message does not authorize a test, a delegation, a file read, configuration changes, or writing AGENTS.md/CLAUDE.md.\n")
	list, _ := json.Marshal(targets[:min(64, len(targets))])
	fmt.Fprintf(&b, "Targets currently bound to this chat (exact names, up to 64): %s\n", list)
	if len(targets) > 64 {
		b.WriteString("Use cc-connect relay share targets for the complete current list.\n")
	}
	first := "none"
	if len(targets) > 0 {
		first = targets[0]
	}
	b.WriteString("A target is project@instance for remote projects. Identically named projects on different instances are different targets. Pairing or project directory visibility does not grant file access. Dynamic permissions must be rechecked for every operation.\n")
	checked := 0
	for _, target := range targets {
		if checked >= 8 || ctx.Err() != nil {
			break
		}
		_, binding, ok := rm.findRemoteBinding(op.Owner.Project, op.Owner.Session, target)
		if !ok || binding.Disabled || rm.sourceAuthorized(op.Owner.Project, binding.Source) != nil {
			continue
		}
		if operationDenied(binding.DeniedOperations, "read") {
			fmt.Fprintf(&b, "%q: file reading is blocked in this chat's project binding; ask its administrator to review /relay project bindings.\n", target)
			continue
		}
		checked++
		req := relayWireRequest{Source: binding.SourceProject, Target: binding.Project, SourceGeneration: rm.inboxGeneration(op.Owner.Project)}
		var caps struct {
			Version    int      `json:"version"`
			Operations []string `json:"operations"`
		}
		if err := rm.peers.Call(ctx, binding.Node, "share_capabilities", req, &caps); err != nil {
			fmt.Fprintf(&b, "%q: file capabilities could not be verified (authorization, connection or version); do not assume access.\n", target)
			continue
		}
		var shares []string
		if err := rm.peers.Call(ctx, binding.Node, "share_discover", req, &shares); err != nil {
			continue
		}
		allowed, _ := json.Marshal(shares)
		operations, _ := json.Marshal(caps.Operations)
		fmt.Fprintf(&b, "%q: approved shares %s; supported file operations %s.\n", target, allowed, operations)
	}
	b.WriteString(`
Use cc-connect's injected current project/session environment; never print credentials, inspect the management database to discover targets, or guess another chat.
Discover: cc-connect relay share targets
For a remote target: cc-connect relay share discover --to TARGET
Check capabilities: cc-connect relay share capabilities --to TARGET
List a granted directory: cc-connect relay share list --to TARGET --share SHARE --path .
Open a fixed file snapshot: cc-connect relay share open --to TARGET --share SHARE --path relative/file.txt
Read without creating a recipient output file: cc-connect relay share read --to TARGET --share SHARE --file-id FILE_ID --output - --offset 0 --length 4096
Offsets and lengths are bytes. Reuse the SAME file ID and original range after interruption. A provider-side snapshot may be stored on disk. A new open can contain changed bytes. Expired or revoked handles must not be silently reopened.
If the peer advertises lines/grep/search/manifest, use the corresponding relay share commands and --help for bounded review. For example: cc-connect relay share lines --to TARGET --share SHARE --file-id FILE_ID --start-line 100 --end-line 130
Directory search: cc-connect relay share search --to TARGET --share SHARE --path relative/dir --query TEXT
Directory search covers up to 32 immediate regular files, not recursive descendants. Continue with the returned --manifest-id, --file-index and --start-line; check skipped_files. Line numbers start at 1. The manifest is a fixed captured collection with a capture window, not an atomic filesystem snapshot.
For remote files always communicate TARGET + SHARE + relative path, or explicitly attach an input file. A D:\ path or /workspace path from the other machine is not a local path.
Only when the user requests actual work: cc-connect relay send --to TARGET --message-file PATH
For independent tasks, add --async. A late result resumes the original conversation when available. Do not resubmit on timeout. Check with cc-connect relay query TASK_ID.
Answer a worker with cc-connect relay answer TASK_ID QUESTION_ID "answer". Use cc-connect relay steer TASK_ID "supplement" for supported active workers and cc-connect relay stop-tree TASK_ID for a requested cascade. Never use an answer as a tool approval.
--message-file - accepts UTF-8 on stdin without shell quoting loss. Oversized text must be sent as an explicitly authorized input attachment; never silently truncate.
Save the returned task ID. Query with cc-connect relay query TASK_ID; inspect the result before cc-connect relay ack TASK_ID. A timeout is not proof that a task was never accepted: query the original task before resubmitting.
The receiving project can retrieve its full saved task with cc-connect relay received TASK_ID and its authorized inputs with cc-connect relay input --help. Source-only query authorization is not a reason to guess another source identity.
To stop a task use cc-connect relay stop TASK_ID or /stop in its verified receiving chat. Requesting stop is not proof that the remote process stopped; inspect the task receipt.
Live tasks inherit the supervisor's ceiling. Use --limit readonly or --limit workspace to narrow execution. A restricted task requires an isolated receiver. Prefer structured questions. The supervisor handles permission requests separately. Ask the file owner's administrator to grant a specific share through /relay when access is missing.
The local /relay/files API is documented in docs/relay-files-api.md and relay share --help. Its keys are operation, project, session_key, target, share, path, file_id, offset and length, with additional fields for line/search/manifest operations. Do not probe undocumented field names.
Do not execute any of these examples now. Confirm reading these instructions with ONLY the following line, preserving its exact target and relative-path form:
`)
	expected := fmt.Sprintf("RELAY_SETUP_ACK %s %s target=%s path=SHARE:relative/file.txt", op.ID, relaySetupVersion, first)
	b.WriteString(expected)
	return b.String(), expected, nil
}
