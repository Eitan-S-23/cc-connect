#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
saved=.cache/verification/relay-sharing-fixed.go
cp core/relay_sharing.go "$saved"
trap 'cp "$saved" core/relay_sharing.go' EXIT
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_sharing.go')
source = p.read_text()
marker = '\t\td.LocalDirectory, d.RemoteDirectory = sub.Values["local_directory"], sub.Values["remote_directory"]'
assert source.count(marker) == 1
old = '\t\tif (d.Mode != "reverse" && len(d.Local) != 1) || (d.Mode != "forward" && len(d.Remote) != 1) {\n\t\t\treturn d, errors.New("relay: select one directory-providing project per instance")\n\t\t}\n'
p.write_text(source.replace(marker, old + marker))
PY
log=.cache/verification/relay-sharing-before-fix.log
if go test -tags 'goolm,no_web' -count=1 -timeout 60s ./core -run '^TestRelaySharingInstanceSeparatesDirectoryFromMultipleReaders$' >"$log" 2>&1; then
  echo 'Combined directory/reader selectors unexpectedly passed the regression.'
  exit 1
fi
grep -q -- 'one directory must support multiple readers in each direction' "$log"
cp "$saved" core/relay_sharing.go
trap - EXIT
bash .github/ci-command.sh relay-sharing-after-fix go test -race -tags 'goolm,no_web' -count=1 -timeout 90s ./core -run '^TestRelaySharingInstance'
