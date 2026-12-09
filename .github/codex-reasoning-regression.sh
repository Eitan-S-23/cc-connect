#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/codex-reasoning-fixed.go
cp agent/codex/codex.go "$saved"
trap 'cp "$saved" agent/codex/codex.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/codex/codex.go')
source = p.read_text()
fixed = 'func (a *Agent) ReasoningEffortAppliesPerTurn() bool { return true }'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, fixed.replace('return true', 'return false')))
PY
log=.cache/verification/codex-reasoning-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 90s ./agent/codex ./platform/feishu -run '^TestCodexReasoning(EnginePreservesHistoryAndNextExecTurn|NativeCardPreservesConversation)$' >"$log" 2>&1; then
  echo 'Reasoning selection unexpectedly preserved history with the old reset behavior.'
  exit 1
fi
grep -q -- '--- FAIL: TestCodexReasoningEnginePreservesHistoryAndNextExecTurn' "$log"
grep -q -- '--- FAIL: TestCodexReasoningNativeCardPreservesConversation' "$log"
cp "$saved" agent/codex/codex.go
trap - EXIT
bash .github/ci-command.sh codex-reasoning-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 2m ./agent/codex ./platform/feishu ./core -run '^Test(CodexReasoning|ReasoningPerTurn|AgentPreferences)'
