#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/new-session-fixed.go
cp core/engine.go "$saved"
trap 'cp "$saved" core/engine.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/engine.go')
source = p.read_text()
anchor = '\t// NewSession selects a fresh record; the previous conversation must remain\n'
assert source.count(anchor) == 1
legacy = '\told := sessions.GetOrCreateActive(msg.SessionKey)\n\told.SetAgentSessionID("", "")\n\told.ClearHistory()\n\tsessions.Save()\n'
p.write_text(source.replace(anchor, legacy + anchor))
PY
log=.cache/verification/new-session-before-fix.log
test_name='^TestCUJ_B1_NewCreatesIndependentSession$/preserves_archived_conversation'
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run "$test_name" >"$log" 2>&1; then
  echo 'Archived-conversation regression unexpectedly passed.'
  exit 1
fi
grep -q 'REGRESSION: /new discarded the archived conversation' "$log"
cp "$saved" core/engine.go
trap - EXIT
bash .github/ci-command.sh new-session-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core -run "$test_name"
