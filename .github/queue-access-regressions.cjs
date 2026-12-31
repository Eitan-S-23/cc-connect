const fs = require('node:fs');
const path = require('node:path');
const cp = require('node:child_process');

const root = fs.realpathSync(process.cwd());
const directory = path.join(root, '.cache/queue-access-regressions');
function preflight(filename) {
  const absolute = path.resolve(filename);
  const relative = path.relative(root, absolute);
  if (path.isAbsolute(relative) || relative === '..' || relative.startsWith('..' + path.sep)) throw new Error('Output escapes checkout');
  let parent = absolute;
  while (!fs.existsSync(parent)) parent = path.dirname(parent);
  const actual = path.relative(root, fs.realpathSync(parent));
  if (path.isAbsolute(actual) || actual === '..' || actual.startsWith('..' + path.sep)) throw new Error('Linked output escapes checkout');
}
preflight(directory);
for (const name of ['GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'HOME']) {
  if (!process.env[name]) throw new Error('Missing project-local output: ' + name);
}
for (const name of ['TEMP', 'TMP', 'TMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'CC_DATA_DIR', 'CODEX_HOME', 'TEST_TELEMETRY_DIR']) {
  if (process.env[name]) preflight(process.env[name]);
}
const base = 'a0160164e3988cd3c0d5856973f539b0d6becac8';
function functionSpan(source, name) {
  const start = source.indexOf('func ' + name);
  if (start < 0) throw new Error('Missing regression function');
  const next = source.indexOf('\nfunc ', start + 5);
  return [start, next < 0 ? source.length : next];
}
function run(test, overlay, label) {
  const args = ['test', '-tags=goolm,no_web', '-count=1', '-timeout=4m', '-v'];
  if (overlay) args.push('-overlay=' + overlay);
  args.push('./core', '-run=' + test);
  const result = cp.spawnSync('go', args, { cwd: root, env: process.env, encoding: 'utf8', windowsHide: true, timeout: 600000, maxBuffer: 64 * 1024 * 1024 });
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
  ['core/session_queue_card.go', '(e *Engine) queueCard(', 'TestSessionQueueCreationLayouts'],
  ['core/relay_access.go', '(rm *RelayManager) deliverAccessNotices(', 'TestRelayAccessLegacyRequestsDoNotBroadcast'],
];
for (const [filename, name, test] of regressions) {
  const original = cp.spawnSync('git', ['show', base + ':' + filename], { cwd: root, env: { ...process.env, GIT_OPTIONAL_LOCKS: '0' }, encoding: 'utf8', windowsHide: true });
  if (original.status !== 0) throw new Error('Cannot read pinned original source');
  const currentPath = path.join(root, filename);
  const current = fs.readFileSync(currentPath, 'utf8').replaceAll('\r\n', '\n');
  const old = original.stdout.replaceAll('\r\n', '\n');
  const [start, end] = functionSpan(current, name);
  const [oldStart, oldEnd] = functionSpan(old, name);
  const replacement = path.join(directory, test + '.go');
  const overlay = path.join(directory, test + '.json');
  preflight(replacement); preflight(overlay);
  fs.writeFileSync(replacement, current.slice(0, start) + old.slice(oldStart, oldEnd) + current.slice(end));
  fs.writeFileSync(overlay, JSON.stringify({ Replace: { [currentPath]: replacement } }));
  const before = run('^' + test + '$', overlay, test + '-before');
  if (before.status === 0 || !before.output.includes('--- FAIL: ' + test) || before.output.includes('[build failed]')) throw new Error('Original behavior did not reproduce the regression');
  const after = run('^' + test + '$', null, test + '-after');
  if (after.status !== 0 || !after.output.includes('--- PASS: ' + test)) throw new Error('Fixed regression did not pass');
}
process.stdout.write('Both queue/access regressions fail on the original behavior and pass after the fix.\n');
