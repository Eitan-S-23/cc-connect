#!/usr/bin/env bash
set -euo pipefail

baseline=0c520f44dd85401e9907ca363d0e190d6d56cfa1
git merge-base --is-ancestor "$baseline" HEAD
printf 'Checking cumulative Go changes from %s to %s\n' "$baseline" "$(git rev-parse HEAD)"

go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.4
lint_dir="$(go env GOBIN)"
if [[ -z "$lint_dir" ]]; then lint_dir="$(go env GOPATH)/bin"; fi
"$lint_dir/golangci-lint" run --new-from-rev "$baseline" --max-same-issues=0 --max-issues-per-linter=0 ./...
