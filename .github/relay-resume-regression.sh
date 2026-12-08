#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/relay-resume-fixed.go
cp core/engine.go "$saved"
trap 'cp "$saved" core/engine.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/engine.go')
source = p.read_text()
fixed = 'preserveConversation := turn != nil && (turn.request.Preset == "" || turn.request.Preset == RelayFullAccess)'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'preserveConversation := false'))
PY
log=.cache/verification/relay-resume-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run '^TestRelayLivePreservesUnavailableOriginalConversation$' >"$log" 2>&1; then
  echo 'Unavailable conversation regression unexpectedly allowed a fresh fallback.'
  exit 1
fi
grep -q 'task started in a fresh conversation' "$log"
cp "$saved" core/engine.go
trap - EXIT
bash .github/ci-command.sh relay-resume-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core -run '^TestRelayLivePreservesUnavailableOriginalConversation$'
