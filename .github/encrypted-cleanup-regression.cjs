const fs = require('node:fs');
const path = require('node:path');
const cp = require('node:child_process');

const root = fs.realpathSync.native(path.resolve(__dirname, '..'));
if (fs.realpathSync.native(process.cwd()) !== root) throw new Error('Run from the project root');
function checked(target) {
  let parent = path.resolve(root, target);
  const tail = [];
  while (!fs.existsSync(parent)) {
    tail.unshift(path.basename(parent));
    parent = path.dirname(parent);
  }
  const resolved = path.join(fs.realpathSync.native(parent), ...tail);
  const relative = path.relative(root, resolved);
  if (path.isAbsolute(relative) || relative.split(path.sep).includes('..')) {
    throw new Error('Regression output escapes the project: ' + resolved);
  }
  return resolved;
}

for (const name of ['HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TEMP', 'TMP',
  'TMPDIR', 'GOTMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN',
  'XDG_CACHE_HOME', 'XDG_CONFIG_HOME', 'XDG_DATA_HOME']) {
  if (process.env[name]) checked(process.env[name]);
}
const mutations = [
  {
    name: 'missing-command',
    source: 'core/engine.go',
    from: '\tcase "clean-encrypted":\n\t\te.cmdCleanEncrypted(p, msg, args)\n',
    to: '',
    packages: ['./core'],
    tests: '^TestCUJ_EC1_MenuAndSameWindowContinuation$',
    failure: 'TestCUJ_EC1_MenuAndSameWindowContinuation',
  },
  {
    name: 'missing-queue-barrier',
    source: 'core/engine.go',
    from: '\t\tif state.encryptedQueueHeld {\n\t\t\tsession.Unlock(lockGen)',
    to: '\t\tif false && state.encryptedQueueHeld {\n\t\t\tsession.Unlock(lockGen)',
    packages: ['./core'],
    tests: '^TestCUJ_EC3_PendingQueueWaitsForEncryptedHistoryRepair$',
    failure: 'TestCUJ_EC3_PendingQueueWaitsForEncryptedHistoryRepair',
  },
  {
    name: 'shared-queue-budget',
    source: 'core/auto_retry.go',
    from: '\tr.encryptedRepairAttempted = false\n',
    to: '',
    packages: ['./core'],
    tests: '^TestCUJ_EC2_QueuedOriginalTurnGetsOwnRepairBudget$',
    failure: 'TestCUJ_EC2_QueuedOriginalTurnGetsOwnRepairBudget',
  },
  {
    name: 'missing-callback-actor',
    source: 'platform/feishu/feishu.go',
    from: '\tencryptedCleanup := strings.HasPrefix(actionVal, "cmd:") && core.IsEncryptedCleanupCommand(strings.TrimPrefix(actionVal, "cmd:"))',
    to: '\tencryptedCleanup := false',
    packages: ['./platform/feishu'],
    tests: '^TestEncryptedCleanupCardCallbackVerifiedActorAndOriginalRoute$',
    failure: 'unverified callback reached the engine',
  },
];
const directory = checked('.cache/encrypted-cleanup-regressions');
const logs = checked('.cache/verification');
const outputs = mutations.map(m => ({
  ...m,
  original: checked(m.source),
  mutant: checked(path.join(directory, m.name + '.go')),
  overlay: checked(path.join(directory, m.name + '.json')),
  log: checked(path.join(logs, 'encrypted-before-' + m.name + '.log')),
}));
const fixedLog = checked(path.join(logs, 'encrypted-cleanup-fixed.log'));
// Check every controlled destination before creating any of them.
for (const output of outputs) {
  for (const target of [output.mutant, output.overlay, output.log]) checked(target);
}
fs.mkdirSync(directory, { recursive: true });
fs.mkdirSync(logs, { recursive: true });
function run(args, log) {
  const result = cp.spawnSync(process.env.GO_BINARY || 'go', args, {
    cwd: root, env: process.env, encoding: 'utf8', timeout: 240000,
    maxBuffer: 32 * 1024 * 1024, windowsHide: true,
  });
  const output = (result.stdout || '') + (result.stderr || '') + (result.error ? '\n' + result.error.message : '');
  fs.writeFileSync(log, output, { flag: 'wx' });
  return { ...result, output };
}
for (const mutation of outputs) {
  const source = fs.readFileSync(mutation.original, 'utf8').replaceAll('\r\n', '\n');
  if (source.split(mutation.from).length !== 2) throw new Error('Mutation anchor changed: ' + mutation.name);
  fs.writeFileSync(mutation.mutant, source.replace(mutation.from, mutation.to), { flag: 'wx' });
  fs.writeFileSync(mutation.overlay, JSON.stringify({ Replace: { [mutation.original]: mutation.mutant } }), { flag: 'wx' });
  const result = run(['test', '-overlay=' + mutation.overlay, '-tags=goolm,no_web',
    '-count=1', '-timeout=90s', ...mutation.packages, '-run', mutation.tests, '-v'], mutation.log);
  if (result.status === 0 || result.status === null || !result.output.includes(mutation.failure) ||
    result.output.includes('[build failed]')) {
    process.stdout.write(result.output);
    throw new Error('Expected behavioral regression was not reproduced: ' + mutation.name);
  }
  console.log('Reproduced: ' + mutation.name + ' (production files unchanged)');
}
const fixed = run(['test', '-json', '-race', '-tags=goolm,no_web', '-count=1', '-timeout=3m',
  './core', './agent/codex', './platform/feishu',
  '-run', 'TestEncryptedCleanup|TestCUJ_EC|TestManagedSkillClaudeRelayLimits'], fixedLog);
process.stdout.write(fixed.output);
if (fixed.status !== 0) throw new Error('Fixed encrypted-cleanup regressions failed');
