const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const root=fs.realpathSync.native(path.resolve(__dirname,'..'));
if(fs.realpathSync.native(process.cwd())!==root)throw new Error('Run from the project root');
function inside(target){let parent=path.resolve(root,target);const tail=[];while(!fs.existsSync(parent)){tail.unshift(path.basename(parent));parent=path.dirname(parent);}const real=path.resolve(fs.realpathSync.native(parent),...tail),rel=path.relative(root,real);if(rel==='..'||rel.startsWith('..'+path.sep)||path.isAbsolute(rel))throw new Error('Regression output escapes project');return real;}
for(const name of ['HOME','GOCACHE','GOMODCACHE','GOPATH','GOBIN','GOTMPDIR','TEMP','TMP']){if(!process.env[name])throw new Error('Missing isolated environment: '+name);inside(process.env[name]);}
const cases=[
  {name:'codex-live-failure-proof',source:'agent/codex/retry_history.go',from:'bridgeFailure := cp.HasBridgeFailureProof(request.Succeeded)',to:'bridgeFailure := false',pkg:'./agent/codex',test:'^TestRetryHistoryCodexBridgeEvidenceCleansShortInputsWithoutNative429$'},
  {name:'claude-live-failure-proof',source:'agent/claudecode/retry_history.go',from:'!cp.HasBridgeFailureProof(request.Succeeded)',to:'true',pkg:'./agent/claudecode',test:'^TestRetryHistoryClaudeBridgeEvidenceCleansShortInputsWithoutNativeError$'},
  {name:'unrelated-empty-history',source:'agent/codex/context_cleanup.go',from:'if info.Size() == 0 {',to:'if false && info.Size() == 0 {',pkg:'./agent/codex',test:'^TestRetryHistoryCodexUnrelatedEmptyHistoryDoesNotBlockButRealReferencesDo$'},
  {name:'append-only-checkpoint',source:'core/retry_history_capture.go',from:'start = cache.offset',to:'start = 0',pkg:'./core',test:'^TestRetryHistoryCaptureHashesOnlyNewTail$'},
  {name:'short-input-cleanup',source:'core/retry_history_evidence.go',from:'return "."',to:'return text',pkg:'./agent/codex',test:'^TestRetryHistoryCodexBridgeEvidenceCleansShortInputsWithoutNative429$'},
  {name:'live-terminal-classification',source:'core/retry_history.go',from:'cp.FailureKind = retryHistoryFailureKind(failures[0])',to:'cp.FailureKind = ""',pkg:'./core',test:'^TestRetryHistoryLiveFailureProofStaysOutOfPromptAndSurvivesQueueJSON$'},
  {name:'completed-chain-retirement',source:'core/retry_history.go',from:'run.failed, run.succeeded, run.lastResult = nil, nil, nil',to:'run.succeeded, run.lastResult = nil, nil',pkg:'./core',test:'^TestRetryHistoryRefusedCleanupIsNotRetriedAfterEverySuccess$'},
  {name:'existing-native-origin',source:'core/session.go',from:'s.CreationSource = "existing_native"',to:'s.CreationSource = "new"',pkg:'./core',test:'^TestSessionOriginNewExistingAndReboundArePersistedWithoutInventingForks$'},
  {name:'backup-budget',source:'core/retry_history_backup.go',from:'info.Size() > remaining',to:'false',pkg:'./core',test:'^TestRetryHistoryBackupBudgetRetainsExistingEvidence$'},
  {name:'native-projection-api-shape',source:'agent/codex/retry_history_projection.go',from:'projected["type"] = native["type"]',to:'_ = native["type"]',pkg:'./agent/codex',test:'^TestRetryHistoryCodexProjectionNormalizesOnlyNativeAPIRepresentation$'},
];
const requested=process.argv.slice(2);if(requested.some(name=>!cases.some(item=>item.name===name)))throw new Error('Unknown regression');
const directory=inside('.cache/retry-evidence-regressions');const logs=inside('.cache/verification/retry-evidence');
fs.mkdirSync(directory,{recursive:true});fs.mkdirSync(logs,{recursive:true});
function run(args,file){const result=spawnSync(process.env.GO_BINARY||'go',['test','-tags=goolm,no_web','-count=1','-timeout=3m',...args],{cwd:root,env:process.env,encoding:'utf8',windowsHide:true,timeout:240000,maxBuffer:16*1024*1024});const output=(result.stdout||'')+(result.stderr||'');fs.writeFileSync(file,output);return {status:result.status,output};}
for(const item of cases.filter(item=>requested.length===0||requested.includes(item.name))){
  const sourceFile=inside(item.source),source=fs.readFileSync(sourceFile,'utf8').replaceAll('\r\n','\n');if(source.split(item.from).length!==2)throw new Error('Mutation anchor changed: '+item.name);
  const mutant=inside(path.join(directory,item.name+'.go')),overlay=inside(path.join(directory,item.name+'.json'));
  fs.writeFileSync(mutant,source.replace(item.from,item.to));fs.writeFileSync(overlay,JSON.stringify({Replace:{[sourceFile]:mutant}}));
  const before=run(['-overlay='+overlay,item.pkg,'-run',item.test,'-v'],inside(path.join(logs,item.name+'-before.log')));
  if(before.status===null||before.status===0||!before.output.includes('--- FAIL:')||before.output.includes('[build failed]'))throw new Error('Behavioral failure not reproduced: '+item.name+'\n'+before.output.slice(-5000));
  const after=run([item.pkg,'-run',item.test,'-v'],inside(path.join(logs,item.name+'-after.log')));if(after.status!==0)throw new Error('Fixed regression failed: '+item.name+'\n'+after.output.slice(-5000));
  process.stdout.write(item.name+': fails without fix, passes with fix; production source unchanged\n');
}
