#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification/binding-cards
python3 -B - <<'PY'
from pathlib import Path
import subprocess

cases = [
    ('legacy-generation', 'core/relay_binding_display.go', 'if rm.peers == nil {', 'if rm.peers == nil || edge.TargetPeerGeneration == "" {', './core', '^TestRelayReverseBindingGrantAcceptsEqualLegacyGeneration$', 'equal empty legacy generation rejected'),
    ('binding-journal', 'core/relay_binding_display.go', 'if inspection != nil && inspection.ReverseBound {', 'if false && inspection != nil && inspection.ReverseBound {', './core', '^TestRelayBindingInspectionUsesEffectiveOriginalIDAfterReuseAndExpiry$', 'effective original binding hidden'),
    ('work-card-link', 'core/attention_notify.go', 'n.workCard = func(ctx context.Context) (string, error) {', '_ = func(ctx context.Context) (string, error) {', './core', '^TestCUJ_J1_AttentionNotifyReachesUserOnCompleteAndBlock/ExactWorkCard', 'work card notice points to another turn'),
]
for name, filename, fixed, previous, package, test, evidence in cases:
    target = Path(filename)
    original = target.read_bytes()
    source = original.decode()
    assert source.count(fixed) == 1, name
    try:
        target.write_text(source.replace(fixed, previous))
        result = subprocess.run(['go', 'test', '-tags', 'goolm,no_web', '-count=1', '-timeout', '90s', package, '-run', test], capture_output=True, text=True)
        log = result.stdout + result.stderr
        Path('.cache/verification/binding-cards', name+'-before.log').write_text(log)
        assert result.returncode != 0 and '--- FAIL:' in log and evidence in log, name+' did not reproduce for the intended reason\n'+log[-8000:]
    finally:
        target.write_bytes(original)
PY
bash .github/ci-command.sh binding-cards-after-fix go test -json -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core ./internal/relaypeer ./platform/feishu -run 'TestRelayBindingInspection|TestRelayReverseBindingGrant|TestAttentionWorkCard|TestWorkCardLink|TestExecutionPolicy|TestCUJ_J1'
