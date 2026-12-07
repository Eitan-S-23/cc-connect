#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/relay-live-workflow-fixed.go
cp core/relay_live.go "$saved"
trap 'cp "$saved" core/relay_live.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_live.go')
source = p.read_text()
fixed = 'isolated := turn.request.Preset != "" && turn.request.Preset != RelayFullAccess'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'isolated := turn.request.Preset != ""'))
PY
log=.cache/verification/relay-workflow-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run '^TestCUJ_RelayWorkflowFullTaskResumesAndStopsFromReceivingChat$' >"$log" 2>&1; then
  echo 'Session-continuity regression unexpectedly passed with isolated full tasks.'
  exit 1
fi
grep -q 'full relay did not resume the daily conversation' "$log"
cp "$saved" core/relay_live.go
trap - EXIT
bash .github/ci-command.sh relay-workflow-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core ./platform/feishu -run 'Test(CUJ_RelayWorkflow|RelayWorkflow|RelayNativeFormWorkflow)'
