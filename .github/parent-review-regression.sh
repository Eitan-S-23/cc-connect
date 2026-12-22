#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification/parent-review
files=(agent/codex/relay.go core/relay_supervision.go agent/antigravity/permission_bridge.go core/engine.go cmd/cc-connect/main.go core/relay_live.go)
for file in "${files[@]}"; do
  cp "$file" ".cache/verification/parent-review/$(basename "$(dirname "$file")")-$(basename "$file")"
done
restore() {
  for file in "${files[@]}"; do
    cp ".cache/verification/parent-review/$(basename "$(dirname "$file")")-$(basename "$file")" "$file"
  done
}
trap restore EXIT
expect_failure() {
  local label=$1 package=$2 test=$3 reason=$4
  local log=".cache/verification/parent-review/${label}-before.log"
  if go test -tags 'goolm,no_web' -count=1 -timeout 45s "$package" -run "^${test}$" >"$log" 2>&1; then
    echo "Regression ${label} unexpectedly passed" >&2
    exit 1
  fi
  grep -q "$reason" "$log"
  restore
}
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/codex/relay.go')
s = p.read_text()
assert s.count('"default_mode_request_user_input", "code_mode"') == 1
p.write_text(s.replace('"default_mode_request_user_input", "code_mode"', '"default_mode_request_user_input"'))
PY
expect_failure code-mode ./agent/codex TestRelayCodeModeDoesNotSilentlyDowngradeWorkspaceTasks 'ceiling=readonly'
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_supervision.go')
s = p.read_text()
old = 'if relayReviewsInConversation(a) {\n\t\t\tactor = "main-agent"'
assert s.count(old) == 1
p.write_text(s.replace(old, 'if false && relayReviewsInConversation(a) {\n\t\t\tactor = "main-agent"'))
PY
expect_failure original-main ./core TestRelayOriginalSupervisorWakesBeforeChildFinishes 'agent did not receive task'
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/antigravity/permission_bridge.go')
s = p.read_text()
old = 'if isQuestion {\n\t\tevent.ToolName = "AskUserQuestion"'
assert s.count(old) == 1
p.write_text(s.replace(old, 'if false && isQuestion {\n\t\tevent.ToolName = "AskUserQuestion"'))
PY
expect_failure native-question ./agent/antigravity TestAgyNativeQuestionGetsRealBridgeAnswerInsteadOfEmptyA1 'question structure was lost'
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/engine.go')
s = p.read_text()
old = 'decision := explicitPermissionDecision(content)'
assert s.count(old) == 1
legacy = '''decision := func() string {
    lower := strings.ToLower(strings.TrimSpace(content))
    if isApproveAllResponse(lower) { return "allow-all" }
    if isAllowResponse(lower) { return "allow" }
    if isDenyResponse(lower) { return "deny" }
    return ""
}()'''
p.write_text(s.replace(old, legacy))
PY
expect_failure incidental-consent ./core TestHandlePendingPermission_OrdinaryAssignmentDoesNotGrantConsent 'ordinary assignment was consumed'
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/antigravity/permission_bridge.go')
s = p.read_text()
old = 'return `"` + executable + `" _agy-permission-hook`, nil'
assert s.count(old) == 1
p.write_text(s.replace(old, 'return shellQuote(executable) + " _agy-permission-hook", nil'))
PY
expect_failure windows-hook ./agent/antigravity TestAgyWindowsHookUsesNativeShellQuoting 'Windows hook still uses POSIX quoting'
python3 -B - <<'PY'
from pathlib import Path
p = Path('cmd/cc-connect/main.go')
s = p.read_text()
old = 'if opts.showVersion || len(opts.args) > 0 {'
assert s.count(old) == 1
p.write_text(s.replace(old, 'if false && (opts.showVersion || len(opts.args) > 0) {'))
PY
expect_failure worker-cli ./cmd/cc-connect TestWorkerCLIIsNotASupervisedDaemon 'worker CLI incorrectly entered daemon startup'
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_live.go')
s = p.read_text()
old = 'if capable, ok := agent.(RelayExecutionAgent); ok && !slices.Contains(capable.RelayExecutionPresets(), boundary) {'
assert s.count(old) == 1
p.write_text(s.replace(old, 'if capable, ok := agent.(RelayExecutionAgent); false && ok && !slices.Contains(capable.RelayExecutionPresets(), boundary) {'))
PY
expect_failure unsupported-workspace ./core TestRelayTaskWorkspaceRejectsUnsupportedPresetBeforeReconstruction 'unsupported preset reached workspace reconstruction'
restore
trap - EXIT
bash .github/ci-command.sh parent-review-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core ./agent/codex ./agent/claudecode ./agent/antigravity -run '^Test(Relay(OriginalSupervisor|BusyOriginal|ModelCannot|ReviewControl|Parent|CodeMode|ClaudeSupplement)|Agy(NativeQuestion|ManagedYoloQuestions|UnknownQuestion))'
bash .github/ci-command.sh explicit-consent-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 1m ./core -run '^Test(ExplicitPermission|HandlePendingPermission_|CUJ_Relay6_)'
bash .github/ci-command.sh windows-hook-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 1m ./agent/antigravity ./cmd/cc-connect -run '^Test(Agy(WindowsHook|UnixHook)|WorkerCLI|ActualDaemonStill)'
bash .github/ci-command.sh unsupported-workspace-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 1m ./core -run '^TestRelayTaskWorkspace'
