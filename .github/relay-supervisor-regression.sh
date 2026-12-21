#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification
agent=agent/claudecode/relay.go
cards=core/relay_review_cards.go
cp "$agent" .cache/verification/supervisor-agent-fixed.go
cp "$cards" .cache/verification/supervisor-cards-fixed.go
restore() {
  cp .cache/verification/supervisor-agent-fixed.go "$agent"
  cp .cache/verification/supervisor-cards-fixed.go "$cards"
}
trap restore EXIT
expect_regression() {
  local label=$1 package=$2 test=$3 reason=$4
  local log=".cache/verification/supervisor-before-${label}.log"
  if go test -tags 'goolm,no_web' -count=1 -timeout 45s "$package" -run "^${test}$" >"$log" 2>&1; then
    echo "Supervisor regression ${label} unexpectedly passed."
    exit 1
  fi
  grep -q "$reason" "$log"
  restore
}
python3 -B - <<'PY'
from pathlib import Path
p = Path('agent/claudecode/relay.go')
s = p.read_text()
start = s.index('func (a *Agent) RelayToolReviewAutomatic() bool {')
end = s.index('\n}\n', start) + 2
p.write_text(s[:start] + 'func (a *Agent) RelayToolReviewAutomatic() bool { return a.GetMode() == "bypassPermissions" }' + s[end:])
PY
expect_regression default ./agent/claudecode TestRelayClaudeDefaultSupervisorCanReviewWithoutYOLO 'skipped supervisor review'
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_review_cards.go')
s = p.read_text()
assert s.count('case "session":') == 1
p.write_text(s.replace('case "session":', 'case "session-unsupported":'))
PY
expect_regression session ./core TestRelayHumanReviewSessionAuthorizationIsScoped 'session approval unavailable'
python3 -B - <<'PY'
from pathlib import Path
p = Path('core/relay_review_cards.go')
s = p.read_text()
line = '\te.notifyBlocked(p, reply, t.SourceRoute.User, "", e.i18n.T("relay_review_attention"), true)\n'
assert s.count(line) == 1
p.write_text(s.replace(line, ''))
PY
expect_regression mention ./core TestRelayHumanReviewEscalationMentionsOriginalAdministrator 'approval escalation did not mention'
trap - EXIT
bash .github/ci-command.sh relay-supervisor-fixed go test -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core ./agent/claudecode -run '^TestRelay(ClaudeDefaultSupervisor|DefaultSupervisor|HumanReview|Review|SupervisorWith)'
