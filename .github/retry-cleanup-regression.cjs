const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const root = fs.realpathSync.native(path.resolve(__dirname, '..'));
if (fs.realpathSync.native(process.cwd()) !== root) throw new Error('Run from the project root');
function inside(target) {
  let parent = path.resolve(root, target);
  const tail = [];
  while (!fs.existsSync(parent)) { tail.unshift(path.basename(parent)); parent = path.dirname(parent); }
  const real = path.resolve(fs.realpathSync.native(parent), ...tail);
  const relative = path.relative(root, real);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) throw new Error('Regression output escapes project');
  return real;
}
for (const name of ['HOME', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOBIN', 'GOTMPDIR', 'TEMP', 'TMP']) {
  if (!process.env[name]) throw new Error('Missing isolated environment: ' + name);
  inside(process.env[name]);
}
const cases = [
  { name: 'same-turn-supplement', source: 'agent/codex/retry_history.go', from: 'success.users < 1', to: 'success.users != 1', pkg: './agent/codex', test: '^TestRetryHistoryCodexSuccessWithSteeredInputPreservesSupplement$' },
  { name: 'foreign-thread-success', source: 'agent/codex/retry_history.go', from: 'success.foreignThread ||', to: 'false ||', pkg: './agent/codex', test: '^TestRetryHistoryCodexRejectsForeignThreadSuccess$' },
  { name: 'settled-success-window', source: 'agent/codex/retry_history.go', from: 'request.SuccessEnd(int64(len(original)))', to: 'int64(len(original))', pkg: './agent/codex', test: '^TestRetryHistoryCodexSettledWindowPreservesLaterWork$' },
  { name: 'thread-backup-isolation', source: 'agent/codex/context_cleanup.go', from: 'backupDirectory = core.RetryHistoryBackupDirectory(id)', to: 'backupDirectory = encryptedBackupDirectory', pkg: './agent/codex', test: '^TestRetryHistoryCodexBackupsIgnoreUnrelatedEncryptedHistory$' },
  { name: 'immutable-maintenance-evidence', source: 'core/retry_history_pending.go', from: 'request.Failed = slices.Clone(request.Failed)', to: '_ = request.Failed', pkg: './core', test: '^TestRetryHistoryPendingReceiptsAreBoundedClonedAndPersistent$' },
  { name: 'maintenance-only-retry', source: 'core/retry_history_pending.go', from: 'e.completeRetryHistory(state, session, sm, key, gen)', to: '_ = runtime.Send("incorrect maintenance work prompt", "", nil, nil)', pkg: './core', test: '^TestCUJ_Retry3_RefusedMaintenanceSurvivesReloadAndRetriesWithoutWork$' },
  { name: 'free-disk-space', source: 'core/retry_history_space.go', from: 'available < uint64(pending)*3+retryHistoryDiskReserveBytes', to: 'false', pkg: './core', test: '^TestRetryHistoryDiskSpaceReservesBackupReplacementAndRollback$' },
  { name: 'invalid-free-space-counts', source: 'core/retry_history_space.go', from: 'if blocks < 0 || blockSize <= 0 || uint64(blocks) > ^uint64(0)/uint64(blockSize) {', to: 'if false {', pkg: './core', test: '^TestRetryHistoryDiskSpaceRejectsInvalidOrOverflowedBlockCounts$' },
  { name: 'committed-receipt-settlement', source: 'core/retry_history_pending.go', from: 'if status != "committed" {', to: 'if true {', pkg: './core', test: '^TestRetryHistoryMaintenanceSettlementFailureHoldsQueues$' },
  { name: 'local-history-settlement', source: 'core/retry_history.go', from: 'localChanges, settleErr = settleRetryCleanupReceipt(session, sm, pendingID)', to: 'settleErr = removeRetryCleanupReceipt(session, sm, pendingID)', pkg: './core', test: '^TestRetryHistoryLocalSyncCommittedMaintenance$' },
  { name: 'local-original-input-protection', source: 'core/retry_history_local.go', from: 'if cp.KeepRequest {', to: 'if false {', pkg: './core', test: '^TestRetryHistoryLocalSyncCandidateRejectsUnsafeReferences/original$' },
];
const requested = process.argv.slice(2);
if (requested.some(name => !cases.some(item => item.name === name))) throw new Error('Unknown regression');
const directory = inside('.cache/retry-cleanup-regressions');
const logs = inside('.cache/verification/retry-cleanup');
fs.mkdirSync(directory, { recursive: true });
fs.mkdirSync(logs, { recursive: true });
function run(args, file) {
  const result = spawnSync(process.env.GO_BINARY || 'go', ['test', '-tags=goolm,no_web', '-count=1', '-timeout=3m', ...args], {
    cwd: root, env: process.env, encoding: 'utf8', windowsHide: true, timeout: 240000, maxBuffer: 16 * 1024 * 1024,
  });
  const output = (result.stdout || '') + (result.stderr || '');
  fs.writeFileSync(file, output);
  return { status: result.status, output };
}
for (const item of cases.filter(item => !requested.length || requested.includes(item.name))) {
  const sourceFile = inside(item.source);
  const source = fs.readFileSync(sourceFile, 'utf8').replaceAll('\r\n', '\n');
  if (source.split(item.from).length !== 2) throw new Error('Mutation anchor changed: ' + item.name);
  const mutant = inside(path.join(directory, item.name + '.go'));
  const overlay = inside(path.join(directory, item.name + '.json'));
  fs.writeFileSync(mutant, source.replace(item.from, item.to));
  fs.writeFileSync(overlay, JSON.stringify({ Replace: { [sourceFile]: mutant } }));
  const before = run(['-overlay=' + overlay, item.pkg, '-run', item.test, '-v'], inside(path.join(logs, item.name + '-before.log')));
  if (before.status === null || before.status === 0 || !before.output.includes('--- FAIL:') || before.output.includes('[build failed]')) {
    throw new Error('Behavioral failure not reproduced: ' + item.name + '\n' + before.output.slice(-5000));
  }
  const after = run([item.pkg, '-run', item.test, '-v'], inside(path.join(logs, item.name + '-after.log')));
  if (after.status !== 0) throw new Error('Fixed regression failed: ' + item.name + '\n' + after.output.slice(-5000));
  process.stdout.write(item.name + ': fails without fix, passes with fix; production source unchanged\n');
}
