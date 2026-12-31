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
function run(test, overlay, label, packagePath = './core') {
  const args = ['test', '-tags=goolm,no_web', '-count=1', '-timeout=4m', '-v'];
  if (overlay) args.push('-overlay=' + overlay);
  args.push(packagePath, '-run=' + test);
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
const isolationRegressions = [
  ['core/restart_notify_durable_test.go', 'readRestartReceiptForTest(', 'TestRestartNotifyReceiptObservationWaitsForJournalWriter', './core'],
  ['agent/codex/retry_history_native_test.go', 'nativeRetrySmokeArgs(', 'TestRetryHistoryNativeSmokeDisablesBackgroundPluginDiscovery', './agent/codex'],
  ['agent/antigravity/session.go', 'startAntigravityCommand(', 'TestAgyStderrRemainsReadableAfterProcessExit', './agent/antigravity'],
];
for (const [filename, name, test, packagePath] of isolationRegressions) {
  const currentPath = path.join(root, filename);
  const current = fs.readFileSync(currentPath, 'utf8').replaceAll('\r\n', '\n');
  const [start, end] = functionSpan(current, name);
  let original = current.slice(start, end);
  if (packagePath === './core') {
    original = 'func readRestartReceiptForTest(dataDir string) ([]byte, error) {\n\treturn os.ReadFile(filepath.Join(dataDir, "run", "restart_notify"))\n}\n\n';
  } else if (packagePath === './agent/antigravity') {
    original = 'func startAntigravityCommand(cmd *exec.Cmd) (io.ReadCloser, io.ReadCloser, error) {\n' +
      '\tstdout, err := cmd.StdoutPipe()\n\tif err != nil { return nil, nil, err }\n' +
      '\tstderr, err := cmd.StderrPipe()\n\tif err != nil { _ = stdout.Close(); return nil, nil, err }\n' +
      '\tif err = cmd.Start(); err != nil { _ = stdout.Close(); _ = stderr.Close(); return nil, nil, err }\n' +
      '\treturn stdout, stderr, nil\n}\n\n';
  } else {
    for (const setting of ['features.plugins=false', 'features.plugin_discovery_prefetch=false', 'features.recommended_plugins=false',
      'features.apps=false', 'plugins._default.enabled=false', 'check_for_update_on_startup=false']) {
      const escaped = setting.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
      const pattern = new RegExp(',\\s*"-c",\\s*"' + escaped + '"');
      if (!pattern.test(original)) throw new Error('Native isolation mutation anchor changed');
      original = original.replace(pattern, '');
    }
  }
  const replacement = path.join(directory, test + '.go');
  const overlay = path.join(directory, test + '.json');
  preflight(replacement); preflight(overlay);
  fs.writeFileSync(replacement, current.slice(0, start) + original + current.slice(end));
  fs.writeFileSync(overlay, JSON.stringify({ Replace: { [currentPath]: replacement } }));
  const before = run('^' + test + '$', overlay, test + '-before', packagePath);
  if (before.status === 0 || !before.output.includes('--- FAIL: ' + test) || before.output.includes('[build failed]')) throw new Error('Unisolated behavior did not reproduce the regression');
  const after = run('^' + test + '$', null, test + '-after', packagePath);
  if (after.status !== 0 || !after.output.includes('--- PASS: ' + test)) throw new Error('Fixed isolation regression did not pass');
}
process.stdout.write('All five queue/access and verification-isolation regressions fail before and pass after the fix.\n');
