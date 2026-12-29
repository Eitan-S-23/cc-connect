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

for (const name of ['HOME', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'TEMP', 'TMP']) {
  if (!process.env[name]) throw new Error('Missing project-local environment: ' + name);
  inside(process.env[name]);
}
const output = inside('.cache/verification/relay-ps-wake');
const cases = [
  ['source-anchor', 'core/relay_continuation.go',
    'r.MessageID = st.currentMessageID', 'r.MessageID = ""',
    './core', '^TestRelayWakePreservesOriginalMessageID$'],
  ['completion-anchor', 'core/relay_continuation.go',
    'MessageID: r.MessageID', 'MessageID: ""',
    './core', '^TestRelayWakePreservesOriginalMessageID$'],
  ['review-anchor', 'core/relay_review_conversation.go',
    'MessageID: r.MessageID', 'MessageID: ""',
    './core', '^TestRelayReviewWakePreservesOriginalMessageID$'],
  ['legacy-turn', 'core/session_queue_actions.go',
    'allowed := state.busySession == session &&',
    'allowed := state.currentMessageID != "" && state.busySession == session &&',
    './core', '^TestSessionQueueSteerLegacyWakeWithoutMessageID$'],
  ['runtime-identity', 'core/session_queue_actions.go',
    'allowed := state.busySession == session &&', 'allowed :=',
    './core', '^TestSessionQueueSteerLegacyWakeRejectsUnsafeTurns$'],
  ['turn-generation', 'core/session_queue_actions.go',
    'messageID, gen, e.startedAt.UnixNano()', 'messageID, uint64(0), e.startedAt.UnixNano()',
    './core', '^TestSessionQueueSteerLegacyWakeConfirmationPinsTurn$'],
  ['durable-anchor', 'internal/relaytask/store.go',
    'json:"message_id,omitempty"', 'json:"discarded_message_id,omitempty"',
    './internal/relaytask', '^TestRelaySourceRouteKeepsMessageIDPrivateAndDurable$'],
];
for (const [, filename] of cases) inside(filename);
for (const [name] of cases) {
  inside(path.join(output, name + '-before.log'));
  inside(path.join(output, name + '-after.log'));
}
fs.mkdirSync(output, { recursive: true });
const env = { ...process.env, GOENV: 'off', GOWORK: 'off', GOTOOLCHAIN: 'local', GOTELEMETRY: 'off' };

function run(packages, test, label) {
  const result = spawnSync('go', ['test', '-tags', 'goolm,no_web', '-count=1', '-timeout', '3m', ...packages, '-run', test],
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
    const before = run([packageName], test, name + '-before');
    if (before.status === null || before.status === 0 || !before.log.includes('--- FAIL:') || before.log.includes('[build failed]')) {
      throw new Error(name + ' did not reproduce a behavioral regression:\n' + before.log.slice(-5000));
    }
  } finally {
    fs.writeFileSync(target, original);
  }
  const after = run([packageName], test, name + '-after');
  if (after.status !== 0) throw new Error(name + ' failed after restoration:\n' + after.log.slice(-5000));
  process.stdout.write(name + ': failed before, passed after\n');
}

const result = run(['./core', './platform/feishu', './internal/relaytask'],
  'TestRelayWake|TestRelayReviewWake|TestSessionQueueSteer|TestRelaySourcePins|TestRelaySourceRoute|TestCUJ_Relay7', 'all-after');
if (result.status !== 0) throw new Error(result.log.slice(-10000));
process.stdout.write('Parent wake and original-chat queue-to-PS regression gate passed.\n');
