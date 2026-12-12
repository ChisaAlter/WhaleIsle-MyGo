// Verify a final signed DMG, not a side-by-side staged .app. Do not run on a
// personal Mac: the launch gate is restricted to a disposable CI account.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {spawnSync,spawn} from 'node:child_process';
import {setTimeout as sleep} from 'node:timers/promises';
import {sha256,inspectMacOSApp,inspectDMG} from './macos-native-artifacts.mjs';
import {inspectEmbeddedPreview} from './macos-preview-bundle.mjs';
import {compareCompiledCatalogTrust,expectedCatalogTrust,probeCompiledCatalogTrust} from './native-artifact-acceptance.mjs';
const [file,arch,version,expectedSHA,team,preSignPath,out]=process.argv.slice(2);
const supported={amd64:'x64',arm64:'arm64'};
if(process.platform!=='darwin'||process.env.RUNNER_ENVIRONMENT!=='github-hosted'||process.env.GITHUB_ACTIONS!=='true'||supported[arch]!==process.arch)throw Error('Use a matching disposable macOS runner');
if(!/^[A-Z0-9]{10}$/.test(team)||!/^[a-f0-9]{64}$/.test(expectedSHA)||!version||!out)throw Error('Configured production team, expected SHA-256, version and new receipt are required');
const preSign=JSON.parse(fs.readFileSync(preSignPath,'utf8'));
const expectedTrust=expectedCatalogTrust(version,process.env.GITHUB_SHA,process.env.CANDIDATE_BUILD_ID,process.env.WHALEISLE_CATALOG_PUBLIC_KEYS);
compareCompiledCatalogTrust(preSign,expectedTrust);
const dmg=fs.realpathSync(file);inspectDMG(dmg);
if(await sha256(dmg)!==expectedSHA)throw Error('DMG digest does not match build inputs');
function run(bin,args){const r=spawnSync(bin,args,{encoding:'utf8',timeout:180000});if(r.error||r.status!==0)throw Error(bin+' failed: '+(r.error?.message||r.stderr));return r;}
const owned=fs.mkdtempSync(path.join(os.tmpdir(),'whaleisle-mac-accept-'));
const mount=path.join(owned,'disk');fs.mkdirSync(mount);let attached=false,child,exit,error,receipt;
try {
  run('/usr/bin/hdiutil',['verify',dmg]);
  run('/usr/bin/hdiutil',['attach','-readonly','-nobrowse','-mountpoint',mount,dmg]);attached=true;
  const app=path.join(mount,'Whale Isle MyGo.app');
  if(fs.lstatSync(app).isSymbolicLink())throw Error('Unexpected bundle alias');
  run('/usr/bin/codesign',['--verify','--deep','--strict','-R','anchor apple generic and identifier "ai.deepseek.harness.gui.mygo" and certificate leaf[subject.OU] = "'+team+'"',app]);
  run('/usr/sbin/spctl',['--assess','--type','execute',app]);
  const info=await inspectMacOSApp(app,arch),preview=inspectEmbeddedPreview(app,arch);
  if(info.version!==version||!info.runtimeIncluded||!preview||preview.teamIdentifier!==team)throw Error('Candidate does not contain the requested version, Host and signed preview');
  const userData=path.join(owned,'data');fs.mkdirSync(userData);
  const trace=path.join(userData,'acceptance-startup.json');
  const exe=path.join(app,info.executable);
  const trust=probeCompiledCatalogTrust(exe,expectedTrust);
  if (trust.catalogTrustSHA256!==preSign.catalogTrustSHA256) throw Error('Signed shell does not carry the pre-sign catalog trust');
  child=spawn(exe,[],{detached:true,stdio:'ignore',env:{PATH:'/usr/bin:/bin:/usr/sbin:/sbin',HOME:os.homedir(),TMPDIR:os.tmpdir(),WHALEISLE_USER_DATA:userData,WHALEISLE_DISABLE_AUTO_UPDATE:'1',WHALEISLE_STARTUP_TRACE:trace}});
  child.once('error',e=>{error=e});child.once('exit',(code,signal)=>{exit={code,signal}});
  let shown=false;
  for(let i=0;i<160;i++){
    if(error||exit)throw Error('Application exited before its window was shown');
    if(fs.existsSync(trace)){const d=JSON.parse(fs.readFileSync(trace,'utf8'));if(d.pid===child.pid&&d.events?.some(e=>e.stage==='window.shown')){shown=true;break;}}
    await sleep(250);
  }
  if(!shown)throw Error('Native window-shown startup evidence was not observed');
  receipt={schemaVersion:1,application:'whaleisle-mygo',platform:'darwin',arch,version,installerSHA256:expectedSHA,desktopSHA256:await sha256(exe),
    hostSourceCommit:info.hostSourceCommit,hostReadinessGuard:info.hostReadinessGuard,team,previewSigned:true,windowShown:true,
    catalogTrustSHA256:trust.catalogTrustSHA256,sourceCommit:trust.sourceCommit,candidateBuildID:trust.candidateBuildID};
} finally {
  if(child?.pid){
    for(const [sig,max] of [['SIGTERM',30],['SIGKILL',15]]){
      try{process.kill(-child.pid,sig);}catch(e){if(e.code!=='ESRCH')throw e;}
      for(let i=0;i<max&&!exit;i++)await sleep(100);
    }
  }
  if(attached)run('/usr/bin/hdiutil',['detach',mount]);
  fs.rmSync(owned,{recursive:true,force:true});
}
if(await sha256(dmg)!==expectedSHA)throw Error('DMG changed during acceptance');
fs.writeFileSync(out,JSON.stringify(receipt,null,2)+'\n',{flag:'wx'});
