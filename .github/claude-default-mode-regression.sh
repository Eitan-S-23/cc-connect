#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/claude-explicit-default-fixed.go
cp agent/claudecode/session.go "$saved"
trap 'cp "$saved" agent/claudecode/session.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/claudecode/session.go')
s = p.read_text()
fixed = '\tinnerArgs = append(innerArgs, "--permission-mode", mode)\n'
assert s.count(fixed) == 1
old = '\tif mode != "" && mode != "default" {\n\t' + fixed + '\t}\n'
p.write_text(s.replace(fixed, old))
PY
log=.cache/verification/claude-explicit-default-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./agent/claudecode -run '^TestNewClaudeSession_ExplicitDefaultModeOverridesNativeAuto$/fresh$' >"$log" 2>&1; then
  echo 'Explicit Claude default mode regression unexpectedly passed without the flag.'
  exit 1
fi
grep -q 'native permission mode must be explicit' "$log"
cp "$saved" agent/claudecode/session.go
trap - EXIT
bash .github/ci-command.sh claude-explicit-default go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./agent/claudecode -run '^TestNewClaudeSession_ExplicitDefaultModeOverridesNativeAuto$'
