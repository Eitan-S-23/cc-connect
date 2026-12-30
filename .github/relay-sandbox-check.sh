#!/usr/bin/env bash
set -euo pipefail
root="$(git rev-parse --show-toplevel)"
target="$root/.cache/relay-codex-contract"
case "$(realpath -m "$target")" in "$root"/*) ;; *) exit 1 ;; esac
mkdir -p "$target"
archive="$target/codex.tar.gz"
curl --fail --location --retry 2 --max-time 180 --output "$archive" \
  https://github.com/openai/codex/releases/download/rust-v0.163.0/codex-x86_64-unknown-linux-musl.tar.gz
printf '%s  %s\n' beb339e8ecd9ba057a6bb2dc81ad8ca474812edfbf0fc5056ca818797648dde4 "$archive" | sha256sum --check --status
python3 -B - "$archive" "$target" <<'PY'
import pathlib, sys, tarfile
archive, target = sys.argv[1:]
with tarfile.open(archive) as bundle:
    entries = bundle.getmembers()
    if len(entries) != 1 or entries[0].name != 'codex-x86_64-unknown-linux-musl' or not entries[0].isfile():
        raise SystemExit('unexpected Codex archive members')
    bundle.extractall(target, filter='data')
pathlib.Path(target, 'codex-x86_64-unknown-linux-musl').chmod(0o700)
PY
export CC_TEST_CODEX_BIN="$target/codex-x86_64-unknown-linux-musl"
bash .github/ci-command.sh provider-real-resume go test -tags goolm,no_web -count=1 -timeout 2m ./agent/codex -run "^TestSwitchProviderRealCodexResume$" -v
bash .github/ci-command.sh relay-real-sandbox go test -tags 'goolm,no_web' -count=1 -timeout 3m ./agent/codex -run '^TestRelayCodexRealSandbox$' -v
bash .github/ci-command.sh context-real-maintenance go test -tags 'goolm,no_web' -count=1 -timeout 3m ./agent/codex -run '^TestManualCompactRealAppServer$' -v
