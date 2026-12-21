#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/claude-default-relay-fixed.go
cp agent/claudecode/relay.go "$saved"
trap 'cp "$saved" agent/claudecode/relay.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/claudecode/relay.go')
s = p.read_text()
fixed = 'func (a *Agent) RelayDelegationCeiling() string { return a.RelayExecutionCeiling() }'
assert s.count(fixed) == 1
p.write_text(s.replace(fixed, ''))
PY
log=.cache/verification/claude-default-relay-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 45s ./agent/claudecode -run '^TestRelayClaudeDefaultDispatchRetainsNativePermissionPolicy$/default$' >"$log" 2>&1; then
  echo 'Default Claude dispatch regression unexpectedly passed without the adapter policy.'
  exit 1
fi
grep -q 'native Claude dispatch incorrectly narrowed' "$log"
cp "$saved" agent/claudecode/relay.go
trap - EXIT
bash .github/ci-command.sh relay-default-permissions go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./agent/claudecode ./core -run '^TestRelay(ClaudeDefault|ClaudeRootDefault|DefaultSupervisor|TaskWorkspace)'
