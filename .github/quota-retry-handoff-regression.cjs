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
  { name: 'fresh-native-first-input', source: 'core/recovery_delivery.go',
    from: 'if !ok || !fresh.IsFreshRecoverySession(id) {', to: 'if true || !ok || !fresh.IsFreshRecoverySession(id) {',
    package: './core', test: '^TestRecoveryFirstDispatchDoesNotRequireAnExistingRollout$' },
  { name: 'persistent-handoff-acceptance', source: 'core/session_handoff.go',
    from: 'e.reply(p, detacher.DetachCardFormReply(msg.ReplyCtx), notice)', to: '_ = detacher',
    package: './core', test: '^TestHandoffAcceptanceHasAPersistentMessageInsteadOfALongToast$' },
  { name: 'source-acceptance-receipt', source: 'core/session_handoff.go',
    from: 'h.notifyAccepted(h.to.name)', to: '_ = h',
    package: './core', test: '^TestHandoffAcceptanceNotifiesSourceOnceAndKeepsItsConversation$' },
  { name: 'quota-native-token', source: 'core/provider_quota_settings.go',
    from: '&& validQuotaFormID(args[3])', to: '&& false',
    package: './platform/feishu', test: '^TestProviderQuotaNativeSettingsSaveRefreshAndRejectStaleActor$' },
  { name: 'quota-native-fields', source: 'platform/feishu/card_form.go',
    from: 'strings.HasPrefix(action, "cmd:/usage quota ") || ', to: '',
    package: './platform/feishu', test: '^TestProviderQuotaNativeSettingsSaveRefreshAndRejectStaleActor$' },
  { name: 'codex-retry-request-cleanup', source: 'agent/codex/retry_history.go',
    from: 'if safe && role == "user" && !cp.KeepRequest', to: 'if false && safe && role == "user" && !cp.KeepRequest',
    package: './agent/codex', test: '^TestRetryHistoryCodexCleansOnlyFailedChainAndSynchronizesProjection$' },
  { name: 'claude-retry-request-cleanup', source: 'agent/claudecode/retry_history.go',
    from: 'if safe && kind == "user" && !cp.KeepRequest', to: 'if false && safe && kind == "user" && !cp.KeepRequest',
    package: './agent/claudecode', test: '^TestRetryHistoryClaudePreservesLinksUsefulToolsAndOriginalRequest$' },
  { name: 'resumed-queue-event-stream', source: 'core/engine.go',
    from: 'events = runtime.Events()', to: '_ = runtime',
    package: './core', test: '^TestRetryHistoryMaintenanceQueuedTurnReadsTheResumedRuntime$' },
  { name: 'queue-cleanup-mobile-layout', source: 'core/session_queue_card.go',
    from: 'cb.ButtonsEqual(DefaultBtn(t(MsgRetryCleanupTitle), queueActionValue("settings")))',
    to: 'cb.Buttons(DefaultBtn(t(MsgRetryCleanupTitle), queueActionValue("settings")))',
    package: './core', test: '^TestSessionQueueNarrowScreenButtons$' },
  { name: 'unbound-native-first-input', source: 'core/recovery_delivery.go',
    from: 'claimFresh := id == "" || id == ContinueSession', to: 'claimFresh := false',
    package: './core', test: '^TestRecoveryFirstDispatchWithoutNativeIDDoesNotRepeatUnknownInput$' },
];
const requested = process.argv.slice(2);
if (requested.some(name => !cases.some(item => item.name === name))) throw new Error('Unknown regression case');
const selected = requested.length ? cases.filter(item => requested.includes(item.name)) : cases;
const directory = inside('.cache/quota-retry-handoff-regressions');
const logs = inside('.cache/verification/quota-retry-handoff');
for (const item of selected) {
  inside(item.source);
  for (const suffix of ['.go','.json']) inside(path.join(directory,item.name+suffix));
  for (const suffix of ['-before.log','-after.log']) inside(path.join(logs,item.name+suffix));
}
fs.mkdirSync(directory,{recursive:true}); fs.mkdirSync(logs,{recursive:true});
function run(args, filename) {
  const result = spawnSync(process.env.GO_BINARY || 'go', ['test','-tags=goolm,no_web','-count=1','-timeout=3m',...args],
    {cwd:root,env:process.env,encoding:'utf8',windowsHide:true,maxBuffer:32*1024*1024,timeout:240000});
  const output = (result.stdout || '')+(result.stderr || '')+(result.error ? '\n'+result.error.message : '');
  fs.writeFileSync(filename,output,{flag:'wx'});
  return {status:result.status,output};
}
for (const item of selected) {
  const filename=inside(item.source);
  const source=fs.readFileSync(filename,'utf8').replaceAll('\r\n','\n');
  if(source.split(item.from).length-1!==1) throw new Error('Mutation anchor changed: '+item.name);
  const mutant=inside(path.join(directory,item.name+'.go'));
  const overlay=inside(path.join(directory,item.name+'.json'));
  fs.writeFileSync(mutant,source.replace(item.from,item.to),{flag:'wx'});
  fs.writeFileSync(overlay,JSON.stringify({Replace:{[filename]:mutant}}),{flag:'wx'});
  const before=run(['-overlay='+overlay,item.package,'-run',item.test,'-v'],inside(path.join(logs,item.name+'-before.log')));
  if(before.status===null || before.status===0 || !before.output.includes('--- FAIL:') || before.output.includes('[build failed]')) throw new Error('Expected behavioral failure was not reproduced: '+item.name+'\n'+before.output.slice(-12000));
  const after=run([item.package,'-run',item.test,'-v'],inside(path.join(logs,item.name+'-after.log')));
  if(after.status!==0) throw new Error('Fixed regression failed: '+item.name+'\n'+after.output.slice(-12000));
  process.stdout.write(item.name+': failed before, passed after; production source unchanged\n');
}
