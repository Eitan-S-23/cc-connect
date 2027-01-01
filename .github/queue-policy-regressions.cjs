const fs = require('node:fs');
const path = require('node:path');
const cp = require('node:child_process');

const root = fs.realpathSync(process.cwd());
const directory = path.join(root, '.cache/queue-policy-regressions');
function preflight(filename) {
  const absolute = path.resolve(filename);
  const relative = path.relative(root, absolute);
  if (path.isAbsolute(relative) || relative === '..' || relative.startsWith('..' + path.sep)) throw new Error('Output escapes checkout');
  let parent = absolute;
  while (!fs.existsSync(parent)) parent = path.dirname(parent);
  const actual = path.relative(root, fs.realpathSync(parent));
  if (path.isAbsolute(actual) || actual === '..' || actual.startsWith('..' + path.sep)) throw new Error('Linked output escapes checkout');
  for (let current = parent; current !== root; current = path.dirname(current)) {
    if (fs.lstatSync(current).isSymbolicLink()) throw new Error('Linked output refused');
  }
}
preflight(directory);
for (const name of ['GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'HOME']) {
  if (!process.env[name]) throw new Error('Missing project-local output: ' + name);
}
for (const name of ['TEMP', 'TMP', 'TMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'CC_DATA_DIR', 'CODEX_HOME', 'TEST_TELEMETRY_DIR']) {
  if (process.env[name]) preflight(process.env[name]);
}
function replaceOnce(source, before, after) {
  if (!source.includes(before) || source.indexOf(before) !== source.lastIndexOf(before)) throw new Error('Regression anchor changed');
  return source.replace(before, after);
}
function run(test, overlay, label, packagePath) {
  const args = ['test', '-tags=goolm,no_web', '-count=1', '-timeout=4m', '-v'];
  if (overlay) args.push('-overlay=' + overlay);
  args.push(packagePath, '-run=^' + test + '$');
  const result = cp.spawnSync('go', args, { cwd: root, env: process.env, encoding: 'utf8', windowsHide: true, timeout: 600000, maxBuffer: 64 << 20 });
  const output = (result.stdout || '') + (result.stderr || '');
  const log = path.join(directory, label + '.log');
  preflight(log);
  fs.writeFileSync(log, output);
  if (result.error) throw result.error;
  process.stdout.write(output);
  return { status: result.status, output };
}
fs.mkdirSync(directory, { recursive: true });
const regressions = [
  {
    filename: 'core/session_queue.go', test: 'TestSessionQueuePolicyPauseConditions', packagePath: './core',
    mutate: source => replaceOnce(source,
      'if result == queueFailed && v.pauseCondition() == queuePauseError || result == queueSucceeded && v.pauseCondition() == queuePauseSuccess {',
      'if result == queueFailed && !v.Continue {'),
  },
  {
    filename: 'core/session_queue_policy.go', test: 'TestSessionQueuePolicyCompletionEvidence', packagePath: './core',
    mutate: source => replaceOnce(replaceOnce(source,
      'if text == "" || isSilentReply(text) {\n\t\treturn 0\n\t}',
      'if text == "" || isSilentReply(text) {\n\t\treturn queueSucceeded\n\t}'),
      'if queueErrorReply(event.Content) || queueErrorReply(text) {\n\t\treturn queueFailed\n\t}',
      'if queueErrorReply(event.Content) || queueErrorReply(text) {\n\t\treturn queueSucceeded\n\t}'),
  },
  {
    filename: 'core/attention_notify.go', test: 'TestSessionQueuePolicyNotificationMatrix', packagePath: './core',
    mutate: source => replaceOnce(source,
      '\tif n.queue != nil {\n\t\tn.finishQueueAttention(success, silent)\n\t\treturn\n\t}\n', ''),
  },
  {
    filename: 'core/engine.go', test: 'TestSessionQueuePolicyDoesNotLeakToBackgroundOrManualTurns', packagePath: './core',
    mutate: source => replaceOnce(source,
      '\t\t\t\t// Background events have no active queue execution receipt.\n\t\t\t\tattention.queue = nil\n', ''),
  },
  {
    filename: 'platform/feishu/card_form.go', test: 'TestSessionQueuePolicyNativeCreationAndNotificationSelection', packagePath: './platform/feishu',
    mutate(source) {
      const start = source.indexOf('\t\t\tif k == "notify_events" || k == "mention_events" {');
      const end = source.indexOf('\n\t\t\ts, ok := v.(string)', start);
      if (start < 0 || end < 0) throw new Error('Native multiselect regression anchor changed');
      return source.slice(0, start) + source.slice(end);
    },
  },
  {
    filename: 'core/session_handoff_remote_test.go', test: 'TestRemoteHandoffFixturePlatformInitialization', packagePath: './core',
    mutate: source => replaceOnce(replaceOnce(source,
      '\tright.b.platformLifecycleMu.Unlock()\n\tconnectFixtures(t, left, right)\n',
      '\tright.b.platformLifecycleMu.Unlock()\n'),
      '\trequire.Nil(t, right.rm.peers, "Install the handoff platform before starting remote peer readers")',
      '\tconnectFixtures(t, left, right)\n\trequire.Nil(t, right.rm.peers, "Install the handoff platform before starting remote peer readers")'),
  },
  {
    filename: 'core/session_handoff_test.go', test: 'TestHandoffCardCaptureIgnoresPeerSetup', packagePath: './core',
    mutate: source => replaceOnce(source, '\tif !isTestHandoffInvitationCard(card) {\n\t\treturn nil\n\t}\n', ''),
  },
];
for (const { filename, test, packagePath, mutate } of regressions) {
  const currentPath = path.join(root, filename);
  const current = fs.readFileSync(currentPath, 'utf8').replaceAll('\r\n', '\n');
  const replacement = path.join(directory, test + '.go');
  const overlay = path.join(directory, test + '.json');
  preflight(replacement); preflight(overlay);
  fs.writeFileSync(replacement, mutate(current));
  fs.writeFileSync(overlay, JSON.stringify({ Replace: { [currentPath]: replacement } }));
  const before = run(test, overlay, test + '-before', packagePath);
  if (before.status === 0 || !before.output.includes('--- FAIL: ' + test) || before.output.includes('[build failed]')) throw new Error('Previous behavior did not reproduce the regression');
  const after = run(test, null, test + '-after', packagePath);
  if (after.status !== 0 || !after.output.includes('--- PASS: ' + test)) throw new Error('Fixed regression did not pass');
}
process.stdout.write('All seven queue policy, background isolation, native callback and handoff fixture regressions fail before and pass after the change.\n');
