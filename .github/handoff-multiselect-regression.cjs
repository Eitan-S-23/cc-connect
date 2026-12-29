const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const root = fs.realpathSync(path.resolve(__dirname, '..'));
function inside(target) {
  let existing = path.resolve(root, target);
  const tail = [];
  while (!fs.existsSync(existing)) {
    tail.unshift(path.basename(existing));
    const parent = path.dirname(existing);
    if (parent === existing) throw new Error('Unresolved output: ' + target);
    existing = parent;
  }
  const resolved = path.resolve(fs.realpathSync(existing), ...tail);
  const relative = path.relative(root, resolved);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) {
    throw new Error('Output outside the project: ' + resolved);
  }
  return resolved;
}

for (const name of ['HOME', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOTMPDIR']) {
  if (!process.env[name]) throw new Error('Missing project-local environment: ' + name);
  inside(process.env[name]);
}
const output = inside('.cache/verification/handoff-multiselect');
fs.mkdirSync(output, { recursive: true });
const env = { ...process.env, GOENV: 'off', GOWORK: 'off', GOTOOLCHAIN: 'local', GOTELEMETRY: 'off' };
const cases = [
  ['multi-select', 'core/session_handoff_picker.go',
    'Options: options, Multi: true', 'Options: options, Multi: false',
    './core', '^TestHandoffPickerUsesNativeMultiSelectAndStackedButtons$'],
  ['callback-values', 'platform/feishu/card_form.go',
    'strings.HasPrefix(action, "cmd:/handoff ") || ', '',
    './platform/feishu', '^TestHandoffFormMultiSelectionKeepsOriginalChatAndValues$'],
  ['callback-route', 'platform/feishu/feishu.go',
    'providerTransfer := handoffCard || relayCard', 'providerTransfer := (handoffCard && false) || relayCard',
    './platform/feishu', '^TestHandoffFormMultiSelectionKeepsOriginalChatAndValues$'],
  ['mobile-rows', 'platform/feishu/card_form.go',
    'if form.StackButtons {', 'if form.StackButtons && false {',
    './platform/feishu', '^TestHandoffFormStacksLongMobileActions$'],
  ['duplicate-submit', 'core/session_handoff_picker.go',
    'if d.submitted {', 'if d.submitted && false {',
    './core', '^TestHandoffBatchSharesOneSnapshotAndRequiresEachConsent$'],
  ['shared-snapshot', 'core/session_handoff_batch.go',
    'target, snapshot := d.results[i].target, d.snapshot',
    'target, snapshot := d.results[i].target, handoffHistory(ctx, d.source, d.ref, e.agent)',
    './core', '^TestHandoffBatchSharesOneSnapshotAndRequiresEachConsent$'],
  ['retry-known-only', 'core/session_handoff_batch.go',
    'if result.state == handoffFailed {', 'if result.state != handoffPending {',
    './core', '^TestHandoffBatchRetriesOnlyKnownFailures$'],
  ['cross-page-selection', 'core/session_handoff_picker.go',
    'if !offered[token] {', 'if false && !offered[token] {',
    './core', '^TestHandoffPickerSelectionSurvivesPagingSearchAndRefresh$'],
  ['local-lost-reply', 'core/session_handoff.go',
    'if keepUnknown && attempted {', 'if false && keepUnknown && attempted {',
    './core', '^TestHandoffBatchLostLocalReplyDoesNotResend$'],
  ['text-receipt-controls', 'core/session_handoff_picker.go',
    'text += "\\n" + button.Text + ": " + strings.TrimPrefix(button.Data, "cmd:")',
    'text += "\\n" + button.Text',
    './core', '^TestHandoffTextReceiptsExposeControls$'],
];

function run(packageName, test, label) {
  const result = spawnSync('go', ['test', '-tags', 'goolm,no_web', '-count=1', '-timeout', '3m', packageName, '-run', test],
    { cwd: root, env, encoding: 'utf8', maxBuffer: 32 * 1024 * 1024, windowsHide: true });
  const log = (result.stdout || '') + (result.stderr || '');
  fs.writeFileSync(inside(path.join(output, label + '.log')), log);
  if (result.error) throw result.error;
  return { status: result.status, log };
}

for (const [name, filename, fixed, previous, packageName, test] of cases) {
  const target = inside(filename);
  const original = fs.readFileSync(target);
  const text = original.toString('utf8');
  if (text.split(fixed).length !== 2) throw new Error('Mutation anchor is not unique: ' + name);
  try {
    fs.writeFileSync(target, text.replace(fixed, previous));
    const before = run(packageName, test, name + '-before');
    if (before.status === 0 || !before.log.includes('--- FAIL:') || before.log.includes('[build failed]')) {
      throw new Error(name + ' did not reproduce a behavioral regression:\n' + before.log.slice(-5000));
    }
  } finally {
    fs.writeFileSync(target, original);
  }
  const after = run(packageName, test, name + '-after');
  if (after.status !== 0) throw new Error(name + ' failed after restoration:\n' + after.log.slice(-5000));
  process.stdout.write(name + ': failed before, passed after\n');
}

const result = run('./core', 'Handoff', 'all-core-handoff-after');
if (result.status !== 0) throw new Error(result.log.slice(-5000));
const cards = run('./platform/feishu', 'Handoff', 'all-feishu-handoff-after');
if (cards.status !== 0) throw new Error(cards.log.slice(-5000));
process.stdout.write('Handoff multi-select regression gate passed.\n');
