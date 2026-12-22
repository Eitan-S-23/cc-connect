#!/usr/bin/env bash
set -euo pipefail
directory=.cache/verification/source-consent
mkdir -p "$directory"
file=core/relay_supervision.go
cp "$file" "$directory/original.go"
restore() { cp "$directory/original.go" "$file"; }
trap restore EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_supervision.go')
s = p.read_text()
fixed = 'sourceConsent = rm.inheritedTaskToolConsent(t, 0)'
assert s.count(fixed) == 1
p.write_text(s.replace(fixed, 'sourceConsent = nil'))
PY
if go test -tags 'goolm,no_web' -count=1 -timeout 45s ./core -run '^TestRelaySourceModeConsentSkipsPerToolReviews$' >"$directory/before.log" 2>&1; then
  echo 'Missing source-mode inheritance unexpectedly passed the lifecycle regression.' >&2
  exit 1
fi
grep -q 'decision missing' "$directory/before.log"
restore
trap - EXIT
bash .github/ci-command.sh source-consent-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 2m ./core ./agent/codex ./agent/claudecode ./agent/antigravity -run '^Test(Relay(SourceModeConsent|CodexUnattended|ClaudeUnattended)|AgyRelayUnattended|CUJ_Relay6_ExistingYOLO)'
