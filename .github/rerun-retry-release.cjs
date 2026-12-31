const repo='Eitan-S-23/cc-connect',sha='a0160164e3988cd3c0d5856973f539b0d6becac8';
const tag='fork-v1.5.1-beta.86+retry-evidence.1',run=52861025535,job=163660515687;
const headers={'User-Agent':'cc-connect-pinned-release-rerun',Authorization:'Bearer '+process.env.GH_TOKEN,Accept:'application/vnd.github+json'};
async function api(endpoint){const r=await fetch('https://api.github.com/repos/'+repo+'/'+endpoint,{headers,signal:AbortSignal.timeout(45000)});if(!r.ok)throw new Error('Original metadata HTTP '+r.status);return r.json();}
async function main(){
  if(!process.env.GH_TOKEN)throw new Error('Existing Actions rerun authorization required');
  const original=await api('actions/runs/'+run),ref=await api('git/ref/tags/'+encodeURIComponent(tag)),jobs=await api('actions/runs/'+run+'/jobs?per_page=100');
  if(original.head_sha!==sha||original.head_branch!==tag||original.event!=='push'||original.name!=='Release (fork)'||original.status!=='completed'||original.conclusion!=='failure'||original.run_attempt!==1||ref.object.type!=='commit'||ref.object.sha!==sha||jobs.total_count!==jobs.jobs.length)throw new Error('Original source or first attempt changed; no rerun requested');
  const failed=jobs.jobs.filter(j=>j.conclusion!=='success');
  if(failed.length!==1||failed[0].id!==job||failed[0].name!=='release'||failed[0].conclusion!=='failure'||!failed[0].steps.some(s=>s.name==='Verify updater contracts against all release archives'&&s.conclusion==='failure')||jobs.jobs.filter(j=>/^build \(/.test(j.name)&&j.conclusion==='success').length!==6)throw new Error('Every original verification and six builds must already have passed');
  const logs=await fetch('https://api.github.com/repos/'+repo+'/actions/jobs/'+job+'/logs',{headers,signal:AbortSignal.timeout(45000)});
  if(!logs.ok)throw new Error('Original failure logs HTTP '+logs.status);
  const body=await logs.text();
  if(body.length>32*1024*1024||!body.includes('modernc.org/sqlite@v1.49.1')||!body.includes('TLS handshake timeout')||!body.includes('[setup failed]')||body.includes('--- FAIL: TestForkUpdatePublishedArchiveFixtures'))throw new Error('Failure was not the pinned dependency-download outage');
  const response=await fetch('https://api.github.com/repos/'+repo+'/actions/runs/'+run+'/rerun-failed-jobs',{method:'POST',headers:{...headers,'Content-Type':'application/json'},body:JSON.stringify({enable_debug_logging:false}),signal:AbortSignal.timeout(45000)});
  if(response.status!==201)throw new Error('Exact failed-job rerun HTTP '+response.status+'; no repeated request made');
  process.stdout.write('::notice title=Exact tag failed-job rerun requested::'+JSON.stringify({run,sha,tag,reusedOriginalSixBuilds:true,verificationSkipped:false,localBinaryUploaded:false})+'\n');
}
main().catch(error=>{process.stderr.write(error.message+'\n');process.exitCode=1;});
