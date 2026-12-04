// Input-gate fixture only: no target executable, asset download or runtime assembly.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import crypto from 'node:crypto';
import assert from 'node:assert/strict';
import {prepare} from './offline-windows-runtime.mjs';
import {artifacts, supportedCommits} from './current-host.mjs';
import {applyReadinessGuard, indexPath, marker, toolsPath} from './current-host-readiness.mjs';
import {sourceBuildForCommit} from './host-provenance.mjs';
const original=process.argv[2] || process.env.WHALEISLE_CURRENT_ELECTRON_SOURCE;
if(!original) throw new Error('Pass the fixed official source checkout to this configuration fixture.');
const root=fs.mkdtempSync(path.join(os.tmpdir(),'mygo-offline-source-fixture-'));
try {
 const host=path.join(root,'host'),mobile=path.join(root,'mobile'),destination=path.join(root,'candidate');
 fs.mkdirSync(host);fs.mkdirSync(mobile);
 const digest=b=>crypto.createHash('sha256').update(b).digest('hex');
 const hashes={};
 const writeHost=(rel,data)=>{const f=path.join(host,rel);fs.mkdirSync(path.dirname(f),{recursive:true});fs.writeFileSync(f,data);};
 for(const rel of artifacts){const data=rel===indexPath?marker+' /desktop/html-preview/status':'fixture';writeHost(rel,data);hashes[rel]=digest(data);}
 fs.mkdirSync(path.dirname(path.join(host,toolsPath)),{recursive:true});
 fs.copyFileSync(path.join(original,'vendor/deepseek-harness/packages/client/ui-visual-replies/src/tools.ts'),path.join(host,toolsPath));
 fs.chmodSync(path.join(host,toolsPath),0o644);
 const appliedGuard=applyReadinessGuard(host);
 // This deliberately stops preparation at the next independent gate, before any clone.
 fs.writeFileSync(path.join(mobile,'node-build.json'),JSON.stringify({node:'not-a-runtime',abi:'0'}));
 const config={targetPlatform:'win32',targetArch:'x64',inputs:{host,mobile},destination};
 const configFile=path.join(root,'config.json');
 const writeConfig=()=>fs.writeFileSync(configFile,JSON.stringify(config));writeConfig();
 const manifest={schemaVersion:1,buildProfile:'official',sourceCommit:'',safetyPatch:null,artifacts:hashes};
 const writeManifest=()=>fs.writeFileSync(path.join(host,'current-host-build.json'),JSON.stringify(manifest));
 const setPinnedGuard=sourceCommit=>{const pin=sourceBuildForCommit(sourceCommit);manifest.safetyPatch={id:pin.readinessGuard,baseSHA256:appliedGuard.baseSHA256,patchSHA256:pin.readinessPatchSHA256,sourceSHA256:pin.readinessSourceSHA256};};
 for(const sourceCommit of supportedCommits){
  manifest.sourceCommit=sourceCommit;setPinnedGuard(sourceCommit);writeManifest();
  assert.throws(()=>prepare(configFile),/requires the verified Node 24\.19\.0/,`Allowed ${sourceCommit} must reach the next gate`);
 }
 manifest.sourceCommit='f'.repeat(40);writeManifest();assert.throws(()=>prepare(configFile),/Unsupported current Host build provenance/);
 manifest.sourceCommit=supportedCommits[1];manifest.safetyPatch=null;writeManifest();assert.throws(()=>prepare(configFile),/visual readiness safety patch/);
 setPinnedGuard(supportedCommits[1]);manifest.safetyPatch.patchSHA256='0'.repeat(64);writeManifest();assert.throws(()=>prepare(configFile),/visual readiness safety patch/);
 setPinnedGuard(supportedCommits[1]);writeManifest();
 writeHost(artifacts[0],'changed');assert.throws(()=>prepare(configFile),/Current Host artifact missing or changed/);
 writeHost(artifacts[0],'fixture');
 config.targetPlatform='linux';writeConfig();assert.throws(()=>prepare(configFile),/Only explicit win32\/x64/);
 assert.equal(fs.existsSync(destination),false);
 console.log('Offline source gate fixture PASS: 904/e9 accepted; unknown source, missing guard, changed artifact and non-Windows target rejected; no assembly created.');
}finally{fs.rmSync(root,{recursive:true,force:true});}
