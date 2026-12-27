#!/usr/bin/env bash
set -euo pipefail
bash .github/release-env.sh
mkdir -p .cache/verification/handoff
python3 -B - <<'PY'
from pathlib import Path
import subprocess

root = Path.cwd().resolve()
cases = [
    ('caption-form', 'core/session_queue_actions.go',
     'return e.queueAdmissionForm(v, i+1, false), ""',
     'return e.queueAdmissionForm(v, i+1, true), ""',
     '^TestSessionQueueSaveCaptionCollapsesForm$'),
    ('queued-recipient', 'core/session_handoff.go',
     'if msg.UserID != user || !privateHandoffUserMessage(p, msg)',
     'if msg.UserID != user || msg.queueReceipt != nil || !privateHandoffUserMessage(p, msg)',
     '^TestHandoffQueuedRecipientMessage$'),
    ('known-rejection', 'core/engine.go',
     'msg.queueReceipt.result.Store(queueNotSent)',
     'msg.queueReceipt.result.Store(0)',
     '^TestHandoffRejectedQueueIsKnownNotSent$'),
    ('remote-revocation', 'core/session_handoff_remote.go',
     'if err := rm.peers.Call(ctx, t.node, "handoff_check", req, &check); err != nil {',
     'if err := func() error { check.State = "valid"; return nil }(); err != nil {',
     '^TestRemoteHandoffRejectsChangedAuthority$/^source-unbound$'),
    ('snapshot-integrity', 'core/session_handoff_remote.go',
     'hex.EncodeToString(sum[:]) != req.SHA256',
     'hex.EncodeToString(sum[:]) == ""',
     '^TestRemoteHandoffWireIntegrityAndIdempotency$'),
]
for name, filename, fixed, previous, test in cases:
    target = root / filename
    assert target.resolve().is_relative_to(root)
    original = target.read_bytes()
    source = original.decode()
    assert source.count(fixed) == 1, name
    try:
        target.write_text(source.replace(fixed, previous))
        result = subprocess.run(['go', 'test', '-tags', 'goolm,no_web', '-count=1',
                                 '-timeout', '90s', './core', '-run', test],
                                capture_output=True, text=True)
        log = result.stdout + result.stderr
        (root / '.cache/verification/handoff' / (name + '-before.log')).write_text(log)
        assert result.returncode != 0 and '--- FAIL:' in log, name + ' did not reproduce\n' + log[-6000:]
        assert '[build failed]' not in log, name + ' failed to compile'
    finally:
        target.write_bytes(original)
PY
bash .github/ci-command.sh handoff-after-fix go test -json -race -tags 'goolm,no_web' -count=1 -timeout 5m ./core ./internal/relaypeer -run 'TestRemoteHandoff|TestHandoff|TestSessionHandoff|TestSessionQueueSaveCaption|TestCUJ_Handoff'
