#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/claude-session-store-fixed.go
cp agent/claudecode/session_store.go "$saved"
trap 'cp "$saved" agent/claudecode/session_store.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/claudecode/session_store.go')
source = p.read_text()
fixed = 'configDir, err := claudeSessionConfigDir(env, workDir, spawnOpts)'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'configDir, err := os.UserHomeDir(); configDir = filepath.Join(configDir, ".claude")'))
PY
log=.cache/verification/claude-session-store-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./agent/claudecode -run '^TestSessionStoreUsesRuntimeEnvironment$/project_home$' >"$log" 2>&1; then
  echo 'Configured session store regression unexpectedly passed.'
  exit 1
fi
grep -q 'configured conversation was not found' "$log"
cp "$saved" agent/claudecode/session_store.go
trap - EXIT
bash .github/ci-command.sh claude-session-store-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./agent/claudecode -run 'Test(SessionStore|ValidateSessionIDInProject)'
