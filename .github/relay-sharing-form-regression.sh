#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/native-sharing-form-fixed.go
cp core/native_form.go "$saved"
trap 'cp "$saved" core/native_form.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/native_form.go')
source = p.read_text()
assert source.count('return isSharingReviewFormCommand(command)') == 1
p.write_text(source.replace('return isSharingReviewFormCommand(command)', 'return false'))
PY
log=.cache/verification/native-sharing-form-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./platform/feishu -run '^TestRelaySharingReviewNativeCallbackPreservesFormIdentityAndSelection$' >"$log" 2>&1; then
  echo 'Native sharing approval unexpectedly worked with the old form classifier.'
  exit 1
fi
grep -q -- 'parameterized sharing review was not recognized as a form' "$log"
cp "$saved" core/native_form.go
trap - EXIT
bash .github/ci-command.sh relay-sharing-form-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 90s ./core ./platform/feishu -run '^TestRelaySharingReview'
