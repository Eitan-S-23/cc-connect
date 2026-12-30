const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const root = fs.realpathSync.native(path.resolve(__dirname, '..'));
if (fs.realpathSync.native(process.cwd()) !== root) throw new Error('Run from the project root');
function inside(target) {
  let parent = path.resolve(root, target);
  const tail = [];
  while (!fs.existsSync(parent)) { tail.unshift(path.basename(parent)); parent = path.dirname(parent); }
  const resolved = path.resolve(fs.realpathSync.native(parent), ...tail);
  const relative = path.relative(root, resolved);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) throw new Error('External output: ' + resolved);
  return resolved;
}
for (const name of ['HOME', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'TEMP', 'TMP']) {
  if (!process.env[name]) throw new Error('Missing project-local environment: ' + name);
  inside(process.env[name]);
}
const cases = [
  { name: 'native-snapshot-receipt', source: 'core/recovery_delivery.go',
    from: 'if delivered && session.acceptRecoveryDelivery(id, snapshot, digest) {',
    to: 'if false && delivered && session.acceptRecoveryDelivery(id, snapshot, digest) {', count: 2,
    package: './core', test: '^TestRecoveryDeliveryFailedTurnDoesNotRepeatAcceptedSnapshot$' },
  { name: 'exhaustion-barrier', source: 'core/context_guard.go',
    from: 'if !ok || !classifier.IsContextWindowExceeded(err) {',
    to: 'if true || !ok || !classifier.IsContextWindowExceeded(err) {',
    package: './core', test: '^TestContextGuardPausesBeforeQueueDrainAndRetainsOriginalThread$' },
  { name: 'saved-thread-compress', source: 'core/engine.go',
    from: 'if starter, ok := agent.(ContextMaintenanceStarter); ok &&',
    to: 'if starter, ok := agent.(ContextMaintenanceStarter); false && ok &&',
    package: './core', test: '^TestContextCompressResumesSavedIDWithoutWorkPromptOrFallback$' },
  { name: 'projection-sync', source: 'agent/codex/context_cleanup.go',
    from: 'if err := projection.apply(ctx, id); err != nil {',
    to: 'if err := error(nil); err != nil {',
    package: './agent/codex', test: '^TestContextCleanupSynchronizesProjectionAndPreservesOffsets$' },
  { name: 'two-store-rollback', source: 'agent/codex/context_cleanup.go',
    from: 'if replaced {', to: 'if false && replaced {',
    package: './agent/codex', test: '^TestContextCleanupRollsBackFileAndProjectionAfterRenameFailure$' },
  { name: 'feishu-clicker-and-route', source: 'platform/feishu/feishu.go',
    from: 'contextMaintenance := strings.HasPrefix(actionVal, "cmd:") && core.IsContextMaintenanceCommand(strings.TrimPrefix(actionVal, "cmd:"))',
    to: 'contextMaintenance := false',
    package: './platform/feishu', test: '^TestContextMaintenanceCardCallbackRequiresVerifiedActorAndChat$' },
];
const directory = inside('.cache/context-maintenance-regressions');
const logs = inside('.cache/verification/context-maintenance');
for (const item of cases) {
  inside(item.source);
  for (const suffix of ['.go', '.json']) inside(path.join(directory, item.name + suffix));
  for (const suffix of ['-before.log', '-after.log']) inside(path.join(logs, item.name + suffix));
}
const focused = inside(path.join(logs, 'focused-after.log'));
fs.mkdirSync(directory, { recursive: true }); fs.mkdirSync(logs, { recursive: true });
function run(args, filename) {
  const result = spawnSync(process.env.GO_BINARY || 'go', ['test', '-tags=goolm,no_web', '-count=1', '-timeout=3m', ...args],
    { cwd: root, env: process.env, encoding: 'utf8', windowsHide: true, maxBuffer: 32 * 1024 * 1024, timeout: 240000 });
  const output = (result.stdout || '') + (result.stderr || '') + (result.error ? '\n' + result.error.message : '');
  fs.writeFileSync(filename, output, { flag: 'wx' });
  return { status: result.status, output };
}
for (const item of cases) {
  const filename = inside(item.source);
  const source = fs.readFileSync(filename, 'utf8').replaceAll('\r\n', '\n');
  if (source.split(item.from).length - 1 !== (item.count || 1)) throw new Error('Mutation anchor changed: ' + item.name);
  const mutant = inside(path.join(directory, item.name + '.go'));
  const overlay = inside(path.join(directory, item.name + '.json'));
  fs.writeFileSync(mutant, source.replaceAll(item.from, item.to), { flag: 'wx' });
  fs.writeFileSync(overlay, JSON.stringify({ Replace: { [filename]: mutant } }), { flag: 'wx' });
  const before = run(['-overlay=' + overlay, item.package, '-run', item.test, '-v'], inside(path.join(logs, item.name + '-before.log')));
  if (before.status === null || before.status === 0 || !before.output.includes('--- FAIL:') || before.output.includes('[build failed]')) {
    throw new Error('Expected behavioral failure was not reproduced: ' + item.name + '\n' + before.output.slice(-12000));
  }
  const after = run([item.package, '-run', item.test, '-v'], inside(path.join(logs, item.name + '-after.log')));
  if (after.status !== 0) throw new Error('Fixed regression failed: ' + item.name + '\n' + after.output.slice(-12000));
  process.stdout.write(item.name + ': failed before, passed after; production source unchanged\n');
}
const after = run(['-race', './core', './agent/codex', './platform/feishu', '-run', 'TestContext|TestRecoveryDelivery|TestRecoveryReceipt|TestRecoveredEnvelope|TestCUJ_Context'], focused);
process.stdout.write(after.output);
if (after.status !== 0) throw new Error('Focused context-maintenance regressions failed');
