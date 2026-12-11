#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/feishu-card-form-fixed.go
cp platform/feishu/card_form.go "$saved"
trap 'cp "$saved" platform/feishu/card_form.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('platform/feishu/card_form.go')
source = p.read_text()
fixed = 'if privateCardCommand(action) {'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'if false && privateCardCommand(action) {'))
PY
log=.cache/verification/feishu-private-chat-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./platform/feishu -run '^TestRelayPrivateChatOldCard' >"$log" 2>&1; then
  echo 'Old-card regression unexpectedly passed without chat verification.'
  exit 1
fi
grep -q -- '--- FAIL: TestRelayPrivateChatOldCard' "$log"
grep -Eq 'old card lost its verified private chat|old access card failed after platform recreation' "$log"
cp "$saved" platform/feishu/card_form.go
trap - EXIT
bash .github/ci-command.sh feishu-private-chat-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./platform/feishu -run '^TestRelayPrivateChat'
