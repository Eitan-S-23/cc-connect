const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const root = fs.realpathSync.native(path.resolve(__dirname, '..'));
if (fs.realpathSync.native(process.cwd()) !== root) throw new Error('Run from the project root');
function inside(target) {
  let parent=path.resolve(root,target); const tail=[];
  while(!fs.existsSync(parent)){tail.unshift(path.basename(parent));parent=path.dirname(parent);}
  const real=path.resolve(fs.realpathSync.native(parent),...tail);const rel=path.relative(root,real);
  if(rel==='..'||rel.startsWith('..'+path.sep)||path.isAbsolute(rel))throw new Error('External native-test output');
  return real;
}
for(const name of ['HOME','GOCACHE','GOMODCACHE','GOPATH','GOBIN','GOTMPDIR','TEMP','TMP']){if(!process.env[name])throw new Error('Missing isolated environment '+name);inside(process.env[name]);}
const directory=inside('.cache/retry-native-cli');const cache=inside('.cache/retry-native-npm');
const report=inside('.cache/verification/retry-native-smoke.log');
fs.mkdirSync(directory,{recursive:true});fs.mkdirSync(cache,{recursive:true});fs.mkdirSync(path.dirname(report),{recursive:true});
const npmEnv={...process.env,NPM_CONFIG_CACHE:cache,NPM_CONFIG_UPDATE_NOTIFIER:'false'};
const install=spawnSync(process.platform==='win32'?'npm.cmd':'npm',['install','--prefix',directory,'--ignore-scripts','--no-audit','--no-fund','@openai/codex@0.177.3'],{cwd:root,env:npmEnv,encoding:'utf8',windowsHide:true,shell:process.platform==='win32',timeout:240000,maxBuffer:4*1024*1024});
if(install.status!==0)throw new Error('Pinned native CLI installation failed');
const candidates=[];
function walk(dir,depth=0){if(depth>12)return;for(const item of fs.readdirSync(dir,{withFileTypes:true})){const filename=path.join(dir,item.name);if(item.isDirectory())walk(filename,depth+1);else if(item.isFile()&&item.name===(process.platform==='win32'?'codex.exe':'codex')&&filename.includes(path.sep+'vendor'+path.sep))candidates.push(inside(filename));}}
walk(directory);
if(candidates.length!==1)throw new Error('No unique pinned native executable');
const env={...process.env,CC_RETRY_NATIVE_CODEX:candidates[0]};
// Two isolated cases each keep their 60-second runtime deadline; cold compilation is separate.
const result=spawnSync(process.env.GO_BINARY||'go',['test','-tags=goolm,no_web','-count=1','-timeout=3m','-v','./agent/codex','-run','^TestRetryHistoryNativeCodex(ResumesShortenedInputsWithoutWorkPrompt|SteeredSuccessPreservesSupplement)$'],{cwd:root,env,encoding:'utf8',windowsHide:true,timeout:300000,maxBuffer:8*1024*1024});
const output=(result.stdout||'')+(result.stderr||'');fs.writeFileSync(report,output);
if(result.status!==0||!output.includes('--- PASS: TestRetryHistoryNativeCodexResumesShortenedInputsWithoutWorkPrompt')||!output.includes('--- PASS: TestRetryHistoryNativeCodexSteeredSuccessPreservesSupplement'))throw new Error('Real native original-thread resume failed: '+output.slice(-8000));
process.stdout.write('Pinned native Codex generated local mock turns and read shortened inputs in the original thread; maintenance sent no work prompt or model request.\n');
