#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/engine-native-form-fixed.go
cp core/engine.go "$saved"
trap 'cp "$saved" core/engine.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/engine.go')
source = p.read_text()
needle = 'if IsNativeFormCommand(msg.Content) {'
assert source.count(needle) == 1
legacy = 'if msg.Content == "/provider new submit" || msg.Content == "/provider new cancel" || msg.Content == "/relay peer submit" || msg.Content == "/relay peer cancel" || msg.Content == "/upgrade auth submit" || msg.Content == "/upgrade auth cancel" {'
source = source.replace(needle, legacy)
feedback = '\n\t\t} else {\n\t\t\te.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayPeerFormExpired))\n\t\t}'
assert source.count(feedback) == 1
p.write_text(source.replace(feedback, '\n\t\t}'))
PY
log=.cache/verification/native-form-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./platform/feishu -run '^TestRelayNativeFormEngine_SelectionRefreshPreviewAndBindingRemoval$' >"$log" 2>&1; then
  echo 'Regression unexpectedly passed with the broken form dispatcher.'
  exit 1
fi
grep -q 'callback was discarded or only returned a loading toast' "$log"
echo 'Confirmed: the real Feishu callback regression fails with the old dispatcher.'
cp "$saved" core/engine.go
trap - EXIT
bash .github/ci-command.sh native-form-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 2m ./platform/feishu -run '^TestRelayNativeFormEngine_'
