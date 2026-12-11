#!/usr/bin/env bash
set -euo pipefail
mkdir -p .cache/verification/native-workflows
python3 -B - <<'PY'
from pathlib import Path
import subprocess

cases = [
    ('direction', 'core/relay_batch.go', 'i.ReceiverOffered = pair[1] == members[0]', 'i.ReceiverOffered = false', './core', '^TestRelayInitiatorConsentLocalDirections$', 'initiator was asked|receiver approvals'),
    ('reminder', 'core/relay_batch_notices.go', 'remind := group.pending', 'remind := false && group.pending', './core', '^TestRelayApprovalReminderOnlyNewRequestAfterTTL$', 'new request after TTL'),
    ('model-route', 'agent/antigravity/model_route.go', 'routed = "gemini-api://" + model', 'routed = model', './agent/antigravity', '^TestAgyAutomaticModelRoute$', 'route grok4.7'),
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
        Path('.cache/verification/native-workflows', name+'-before.log').write_text(log)
        assert result.returncode != 0 and '--- FAIL:' in log, name+' did not reproduce'
        assert any(item in log for item in evidence.split('|')), name+' failed for another reason'
    finally:
        target.write_bytes(original)
PY
bash .github/ci-command.sh native-workflows-after-fix go test -json -race -tags 'goolm,no_web' -count=1 -timeout 3m ./core ./agent/antigravity ./platform/feishu -run '^TestRelayInitiatorConsent|^TestRelayApprovalReminder|^TestAgyAutomaticModelRoute|^TestProjectCreationOneRestart|^TestProjectCreationNativeForm|^TestRestartNotifyDurable|^TestRestartNotifyGateway|^TestUpdateStandaloneCommand'
