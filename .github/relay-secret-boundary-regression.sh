#!/usr/bin/env bash
set -euo pipefail
directory=.cache/verification/review-boundary
mkdir -p "$directory"
file=core/relay_supervision_policy.go
cp "$file" "$directory/original.go"
restore() { cp "$directory/original.go" "$file"; }
trap restore EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_supervision_policy.go')
s = p.read_text()
fixed = r'|(?:\b|\\[bfnrt]|\\u00[01][0-9a-f])sk-[a-z0-9_-]{12,}'
assert s.count(fixed) == 1
p.write_text(s.replace(fixed, r'|sk-[a-z0-9_-]{12,}'))
PY
if go test -tags 'goolm,no_web' -count=1 -timeout 30s ./core -run '^TestRelayReviewTaskFilenameNotSecret$' >"$directory/before.log" 2>&1; then
  echo 'The pre-fix substring filter unexpectedly accepted task filenames.' >&2
  exit 1
fi
grep -q 'ordinary task filename treated as credential' "$directory/before.log"
restore
trap - EXIT
bash .github/ci-command.sh review-boundary-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 1m ./core -run '^TestRelayReview(TaskFilename|CredentialToken)'
