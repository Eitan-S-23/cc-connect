#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/relay-selection-fixed.go
cp core/relay_selection_changes.go "$saved"
trap 'cp "$saved" core/relay_selection_changes.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_selection_changes.go')
source = p.read_text()
fixed = 'if d.Existing == "complete" {'
assert source.count(fixed) == 1
p.write_text(source.replace(fixed, 'if true {'))
PY
log=.cache/verification/relay-selection-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run '^TestRelayAddingLocalProjectPreservesOldReverseAndShowsMissingInbox$' >"$log" 2>&1; then
  echo 'Old-project approval regression unexpectedly passed without its fix.'
  exit 1
fi
grep -q -- '--- FAIL: TestRelayAddingLocalProjectPreservesOldReverseAndShowsMissingInbox' "$log"
cp "$saved" core/relay_selection_changes.go
trap - EXIT
bash .github/ci-command.sh relay-selection-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 90s ./core -run '^TestRelay(Adding|ApprovalsGroup|UnregisteredRecipient|ReusedRelationships|InboxConfirmation|NoticeMigration)'
