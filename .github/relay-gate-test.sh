#!/usr/bin/env bash
# Both workflows run the same growing Relay race suite in the core package.
set -euo pipefail

relay_budget() {
  awk '/go test .*Test\(Relay\|CUJ_Relay\|PrivateChat\|ConfigRelay/ {
    for (i = 1; i < NF; i++)
      if ($i == "-timeout" && $(i+1) ~ /^[1-9][0-9]*m$/) print $(i+1) + 0
  }' ".github/workflows/$1.yml"
}

live=$(relay_budget relay-live)
release=$(relay_budget release-fork)
if [[ ! $live =~ ^[0-9]+$ || ! $release =~ ^[0-9]+$ ]] || (( release < live )); then
  echo "Expected one bounded Relay suite per workflow and release >= live (minutes: release=$release, live=$live)" >&2
  exit 1
fi
