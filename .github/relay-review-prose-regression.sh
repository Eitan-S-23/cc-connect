#!/usr/bin/env bash
set -euo pipefail
directory=.cache/verification/review-prose
mkdir -p "$directory"
file=core/relay_supervision_policy.go
cp "$file" "$directory/original.go"
restore() { cp "$directory/original.go" "$file"; }
trap restore EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_supervision_policy.go')
s = p.read_text()
fixed = r'''authorization(?:\\*["']\s*|\s*)[:=]'''
assert s.count(fixed) == 1
p.write_text(s.replace(fixed, 'authorization'))
PY
if go test -tags 'goolm,no_web' -count=1 -timeout 30s ./core -run '^TestRelayReviewAuthorizationProseReachesInheritedConsent$' >"$directory/before.log" 2>&1; then
  echo 'Blanket authorization-word filter unexpectedly accepted delegation prose.' >&2
  exit 1
fi
grep -q 'ordinary authorization prose treated as credential' "$directory/before.log"
restore
trap - EXIT
bash .github/ci-command.sh review-prose-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 1m ./core -run '^TestRelayReview(AuthorizationProse|TaskFilename|CredentialToken)'
