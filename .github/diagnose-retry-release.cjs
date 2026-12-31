const fs=require('node:fs');
const path=require('node:path');
const root=fs.realpathSync.native(path.resolve(__dirname,'..'));
if(fs.realpathSync.native(process.cwd())!==root)throw new Error('Run from project root');
const repo='Eitan-S-23/cc-connect',sha='a0160164e3988cd3c0d5856973f539b0d6becac8';
const tag='fork-v1.5.1-beta.86+retry-evidence.1',run=52861025535,job=163660515687;
const headers={'User-Agent':'cc-connect-retry-release-diagnostics',Authorization:'Bearer '+process.env.GH_TOKEN,Accept:'application/vnd.github+json'};
async function api(endpoint){const response=await fetch('https://api.github.com/repos/'+repo+'/'+endpoint,{headers,signal:AbortSignal.timeout(45000)});if(!response.ok)throw new Error('Original Actions metadata HTTP '+response.status);return response.json();}
async function main(){
  if(!process.env.GH_TOKEN)throw new Error('Existing Actions read authorization required');
  const r=await api('actions/runs/'+run),ref=await api('git/ref/tags/'+encodeURIComponent(tag)),j=await api('actions/jobs/'+job);
  if(r.head_sha!==sha||r.head_branch!==tag||r.name!=='Release (fork)'||ref.object.type!=='commit'||ref.object.sha!==sha||j.run_id!==run||j.name!=='release'||j.conclusion!=='failure'||!j.steps.some(s=>s.name==='Verify updater contracts against all release archives'&&s.conclusion==='failure'))throw new Error('Original failed release identity changed');
  const response=await fetch('https://api.github.com/repos/'+repo+'/actions/jobs/'+job+'/logs',{headers,signal:AbortSignal.timeout(45000)});
  if(!response.ok)throw new Error('Original job logs HTTP '+response.status);
  const body=await response.text();if(body.length>32*1024*1024)throw new Error('Oversized original log');
  const safe=body.replaceAll(process.env.GH_TOKEN,'[redacted]');
  const directory=path.join(root,'.cache/retry-release-diagnostics');
  let existing=directory;while(!fs.existsSync(existing))existing=path.dirname(existing);
  const actual=path.relative(root,fs.realpathSync.native(existing));if(actual==='..'||actual.startsWith('..'+path.sep)||path.isAbsolute(actual))throw new Error('External diagnostic output');
  fs.mkdirSync(directory,{recursive:true});fs.writeFileSync(path.join(directory,'original-archive-check.log'),safe,{flag:'wx'});
  const lines=safe.split(/\r?\n/),selected=new Set();
  for(let i=0;i<lines.length;i++)if(/--- FAIL:|error:|Error:|error obtaining|FAIL\s|pattern .*:|cannot find|no such file|::error|Verify updater contracts/.test(lines[i]))for(let k=Math.max(0,i-6);k<Math.min(lines.length,i+25);k++)selected.add(k);
  const output=(selected.size?[...selected].map(i=>lines[i]):lines.slice(-100)).join('\n').slice(0,24000);
  const escaped=output.replaceAll('%','%25').replaceAll('\r','%0D').replaceAll('\n','%0A');
  process.stdout.write('::error title=Original archive verification failure::'+escaped+'\n');
  process.stdout.write(JSON.stringify({run,job,sha,tag,diagnosticOnly:true,published:false})+'\n');
}
main().catch(error=>{process.stderr.write(error.message+'\n');process.exitCode=1;});
