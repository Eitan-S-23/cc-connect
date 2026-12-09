#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/relay-message-fixed.go
cp cmd/cc-connect/relay_message.go "$saved"
trap 'cp "$saved" cmd/cc-connect/relay_message.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('cmd/cc-connect/relay_message.go')
source = p.read_text()
fixed = 'if (messageSet || fileSet) && len(positional) > 0 {'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'if false {'))
PY
log=.cache/verification/relay-message-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./cmd/cc-connect -run '^TestRelayMessageRejectsPreviouslyDiscardedTrailingArguments$' >"$log" 2>&1; then
  echo 'Discarded-message regression unexpectedly passed without its fix.'
  exit 1
fi
grep -q -- '--- FAIL: TestRelayMessageRejectsPreviouslyDiscardedTrailingArguments' "$log"
cp "$saved" cmd/cc-connect/relay_message.go
trap - EXIT
bash .github/ci-command.sh relay-message-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 90s ./cmd/cc-connect -run '^TestRelayMessage'

saved=.cache/verification/relay-file-api-fixed.go
cp core/relay_peer_api.go "$saved"
trap 'cp "$saved" core/relay_peer_api.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_peer_api.go')
source = p.read_text()
fixed = '\t\terr = relaySharedReadError(err, req.Project, req.Target)\n'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, ''))
PY
log=.cache/verification/relay-file-permission-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run '^TestRelayFilePermissionDenialNamesTargetAndAuthorizationEntry$' >"$log" 2>&1; then
  echo 'File authorization guidance regression unexpectedly passed without its fix.'
  exit 1
fi
grep -q -- '--- FAIL: TestRelayFilePermissionDenialNamesTargetAndAuthorizationEntry' "$log"
cp "$saved" core/relay_peer_api.go
trap - EXIT
bash .github/ci-command.sh relay-file-permission-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 90s ./core -run '^TestRelayFile(PermissionDenial|ReadGuidance)'
