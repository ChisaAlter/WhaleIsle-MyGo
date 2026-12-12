// Only a successful, explicitly allowlisted build on the same repository,
 // revision and branch may supply runnable installer acceptance inputs.
import fs from 'node:fs';
import path from 'node:path';
import {execFileSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';

const targets=new Set(['windows-amd64','darwin-arm64','darwin-amd64']);
const number = /^[1-9]\d*$/;
export function trustedArtifactRun(meta,{run,workflow,repository,commit,branch,workflowPath}) {
  if (!number.test(run ?? '') || !number.test(workflow ?? '') || !number.test(String(meta?.run_attempt)) ||
      !/^[a-f0-9]{40,64}$/.test(commit ?? '') || !repository || !branch ||
      String(meta?.id)!==run || String(meta.workflow_id)!==workflow || meta.conclusion!=='success' ||
      !['push','workflow_dispatch'].includes(meta.event) || meta.repository?.full_name!==repository ||
      meta.head_repository?.full_name!==repository || meta.head_sha!==commit || meta.head_branch!==branch ||
      (workflowPath && meta.path?.split('@')[0]!==workflowPath)) throw Error('Artifact producer is not the trusted successful run for the current revision');
  return String(meta.run_attempt);
}
export function artifactContract(kind,target,attempt) {
  if(!targets.has(target)||!number.test(attempt)) throw Error('Unknown release target or run attempt');
  if(kind==='materials') return {folder:'mygo-release-materials',name:'mygo-materials-'+target+'-attempt-'+attempt};
  if(kind==='build') return {folder:'mygo-release-inputs',name:(target==='windows-amd64'?'mygo-acceptance-':'mygo-build-')+target+'-attempt-'+attempt};
  if(kind==='signed'&&target.startsWith('darwin-')) return {folder:'mygo-signed-inputs',name:'mygo-signed-'+target+'-attempt-'+attempt};
  throw Error('Unknown release artifact kind');
}
if(process.argv[1] && path.resolve(process.argv[1])===fileURLToPath(import.meta.url)) {
  const e=process.env, [target,kind='build']=process.argv.slice(2);
  if(e.GITHUB_ACTIONS!=='true'||e.RUNNER_ENVIRONMENT!=='github-hosted'||!targets.has(target)||!e.RUNNER_TEMP||
      !/^[\w.-]+\/[\w.-]+$/.test(e.GITHUB_REPOSITORY ?? '')) throw Error('Expected a trusted disposable runner');
  for(const v of [e.SOURCE_RUN,e.BUILD_WORKFLOW])if(!number.test(v??''))throw Error('Source run and configured workflow ID must be specified');
  const meta=JSON.parse(execFileSync('gh',['api','repos/'+e.GITHUB_REPOSITORY+'/actions/runs/'+e.SOURCE_RUN],{encoding:'utf8'}));
  const attempt=trustedArtifactRun(meta,{run:e.SOURCE_RUN,workflow:e.BUILD_WORKFLOW,repository:e.GITHUB_REPOSITORY,
    commit:e.GITHUB_SHA,branch:e.GITHUB_REF_NAME,workflowPath:kind==='build'?'.github/workflows/native-release-candidates.yml':undefined});
  const contract=artifactContract(kind,target,attempt), dest=path.join(e.RUNNER_TEMP,contract.folder);
  fs.mkdirSync(dest);
  execFileSync('gh',['run','download',e.SOURCE_RUN,'--repo',e.GITHUB_REPOSITORY,'--name',contract.name,'--dir',dest],{stdio:'inherit'});
  // Generated from the GitHub API response, never supplied by the payload.
  fs.writeFileSync(path.join(dest,'source-run.json'),JSON.stringify({run:e.SOURCE_RUN,attempt,sourceCommit:e.GITHUB_SHA})+'\n',{flag:'wx'});
}
