import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash,generateKeyPairSync,sign} from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {execFileSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {catalogTrustFingerprint,compareAcceptance,compareCompiledCatalogTrust,expectedCatalogTrust,expectedWindowsCatalogTrust,verifyCatalogSignature,verifyMacOSAcceptance} from './native-artifact-acceptance.mjs';
const receipt={schemaVersion:1,application:'whaleisle-mygo',version:'1.2.3',arch:'amd64',platform:'windows',installerSHA256:'a'.repeat(64),hostSourceCommit:'b'.repeat(40),hostReadinessGuard:'test',files:{'whaleisle.exe':'c'.repeat(64),'runtime/node/node.exe':'d'.repeat(64)}};
test('acceptance binds final installer, target, Host and installed file list',(t)=>{
  compareAcceptance(structuredClone(receipt),receipt);
  for(const override of [{version:'1.2.2'},{platform:'darwin'},{arch:'arm64'},{installerSHA256:'e'.repeat(64)},{hostReadinessGuard:'other'},{files:{}},{files:{...receipt.files,'whaleisle.exe':'e'.repeat(64)}}])assert.throws(()=>compareAcceptance({...receipt,...override},receipt),/acceptance mismatch|payload differs/);
  const tmp=fs.mkdtempSync(path.join(os.tmpdir(),'mygo-input-readiness-'));
  const files=[];
  t.after(()=>{
    // Each recorded path was created by this fixture, never recursively
    // delete a Windows directory built from a user or environment input.
    for(const f of files)fs.unlinkSync(f);
    fs.rmdirSync(tmp);
  });
  const put = (name,data) => {
    const file=path.join(tmp,name);
    fs.writeFileSync(file,data,{flag:'wx'});
    files.push(file);
    return createHash('sha256').update(data).digest('hex');
  };
  const cli=new URL('./native-artifact-acceptance.mjs',import.meta.url);
  const call = (...args) => JSON.parse(execFileSync(process.execPath,[fileURLToPath(cli),'readiness',...args],{encoding:'utf8'}));
  const empty=call();
  for(const kind of ['office','windows','macos','catalog'])assert.equal(empty[kind].status,'missing');
  assert.equal(empty.platformAcceptance,'not-run');
  const pe = Buffer.alloc(84);
  pe.write('MZ');pe.writeUInt32LE(64,60);pe.writeUInt32LE(0x4550,64);
  const oldSHA=put('previous.exe',pe);
  pe.writeUInt32LE(1,76);
  const newSHA=put('candidate.exe',pe);
  const dm=Buffer.alloc(512);dm.write('koly');
  const dmSHA=put('candidate.dmg',dm);
  // Fixed test-only public bytes; no private key or signing operation.
  const key=Buffer.alloc(32,7).toString('base64'), commit='a'.repeat(40);
  const v='1.2.3', runAttempt='123.2';
  const MacJSON=expectedCatalogTrust(v,commit,runAttempt,key);
  const psSHA=put('pre-sign.json',JSON.stringify(MacJSON));
  const winIdentity={...receipt,installerSHA256:newSHA,files:Object.fromEntries([
    'whaleisle.exe','whaleisle-preview.exe','ghostty-vt.dll','terminal-runtime.json',
    'runtime/node/node.exe','runtime/vendor/current-host-build.json'].map(f=>[f,'a'.repeat(64)]))};
  const wiSHA=put('stage-identity.json',JSON.stringify(winIdentity));
  const item=(path,sha256,kind,reference) => ({path,sha256,source:{kind,reference}});
  const cfg={schemaVersion:1,artifactRoot:fs.realpathSync(tmp),catalogPublicKeys:key,
    office:{kind:'primary-runtime',path:'private-dir',source:{kind:'unknown',reference:'unknown'},treeSHA256:'a'.repeat(64)},
    windows:{arch:'amd64',sourceCommit:commit,
      candidate:{...item('candidate.exe',newSHA,'trusted-build-run','run 123 attempt 2'),version:v},
      previous:{...item('previous.exe',oldSHA,'verified-release','published test prior'),version:'1.2.2'},
      stageIdentity:item('stage-identity.json',wiSHA,'trusted-build-run','run 123 attempt 2')},
    macos:{arch:'arm64',sourceCommit:commit,candidateBuildID:runAttempt,team:'ABCDEFGHIJ',
      candidate:{...item('candidate.dmg',dmSHA,'trusted-signing-run','run 124 attempt 1'),version:v},
      preSign:item('pre-sign.json',psSHA,'trusted-build-run','run 123 attempt 2')},
    catalog:{file:item('../not-loaded.json','a'.repeat(64),'unknown','unknown')}
  };
  put('ready.json',JSON.stringify(cfg));
  const report=call(path.join(tmp,'ready.json'));
  assert.equal(report.office.status,'unverified-source');
  assert.equal(report.catalog.artifacts.file.status,'unverified-source');
  assert.equal(report.catalog.exactSignatureVerified,false);
  assert.equal(report.windows.status,'offline-inputs-verified');
  assert.equal(report.windows.artifacts.candidate.sha256,newSHA);
  assert.equal(report.macos.status,'offline-inputs-verified');
  assert.equal(report.platformAcceptance,'not-run');
  assert.equal(report.publicationAuthorized,false);
  assert.equal(JSON.stringify(report).includes(key),false);
  cfg.windows.candidate.sha256='f'.repeat(64);
  cfg.macos.preSign.path='../not-loaded.json';
  cfg.office.source={kind:'approved-materials',reference:'test Office source'};
  delete cfg.office.treeSHA256;
  put('blocked.json',JSON.stringify(cfg));
  const blocked=call(path.join(tmp,'blocked.json'));
  assert.equal(blocked.office.status,'missing-trust');
  assert.equal(blocked.windows.status,'blocked');
  assert.equal(blocked.windows.artifacts.candidate.sha256,newSHA);
  assert.match(blocked.windows.artifacts.candidate.reason,/SHA-256/);
  assert.equal(blocked.macos.artifacts.preSign.status,'invalid');
  assert.match(blocked.macos.artifacts.preSign.reason,/relative file path/);
});
test('exact catalog bytes require a valid detached signature by a configured release key',()=>{
  const pair=generateKeyPairSync('ed25519'), second=generateKeyPairSync('ed25519').publicKey;
  const raw=k=>k.export({format:'jwk'}).x;
  const key=k=>Buffer.from(raw(k),'base64url').toString('base64');
  const bytes=Buffer.from('{"schemaVersion":2}\n'),sig=sign(null,bytes,pair.privateKey).toString('base64');
  verifyCatalogSignature(bytes,sig,key(second)+','+key(pair.publicKey));
  assert.throws(()=>verifyCatalogSignature(bytes,sig,key(second)));
  assert.throws(()=>verifyCatalogSignature(Buffer.from('{"schemaVersion":2}'),sig,key(pair.publicKey)));
  assert.throws(()=>verifyCatalogSignature(bytes,'',key(pair.publicKey)));
  assert.throws(()=>verifyCatalogSignature(bytes,sig,''));
  const expected=expectedCatalogTrust('1.2.3','b'.repeat(40),'123.2',key(second)+','+key(pair.publicKey));
  assert.equal(expected.catalogTrustSHA256,catalogTrustFingerprint(key(pair.publicKey)+','+key(second)+','+key(second)));
  compareCompiledCatalogTrust(structuredClone(expected),expected);
  assert.throws(()=>compareCompiledCatalogTrust({...expected,cleanSource:false},expected),/cleanSource/);
  assert.throws(()=>compareCompiledCatalogTrust({...expected,catalogTrustSHA256:catalogTrustFingerprint(key(second))},expected),/catalogTrustSHA256/);
  const win=expectedWindowsCatalogTrust('1.2.3','b'.repeat(40),key(second)+','+key(pair.publicKey));
  assert.equal(win.candidateBuildID,'');
  compareCompiledCatalogTrust(structuredClone(win),win);
  assert.throws(()=>compareCompiledCatalogTrust(null,win),/catalog trust report mismatch/);
  assert.throws(()=>compareCompiledCatalogTrust({...win,sourceCommit:'c'.repeat(40)},win),/sourceCommit/);
  const mac={...expected,application:'whaleisle-mygo',platform:'darwin',arch:'arm64',installerSHA256:'a'.repeat(64),
    desktopSHA256:'d'.repeat(64),hostSourceCommit:'c'.repeat(40),hostReadinessGuard:'fixture',team:'ABCDEFGHIJ',previewSigned:true,windowShown:true};
  verifyMacOSAcceptance(structuredClone(mac),mac);
  assert.throws(()=>verifyMacOSAcceptance({...mac,candidateBuildID:'123.1'},mac),/candidateBuildID/);
});
test('independent unsigned builds allow only recorded COFF timestamp differences',async()=>{
 const {compareUnsignedBuilds}=await import('./release-reproducibility.mjs');
 const data={sourceCommit:'x',arch:'amd64',platform:'windows',version:'1.2.3',go:'go version go1.27.4',nsis:'v3.13',catalogPublicKeys:'fixture-public',goSumSHA256:'a'.repeat(64),desktopSHA256:'b'.repeat(64),installerSHA256:'c'.repeat(64),buildInstance:'job-a',unsigned:{sha256:'d'.repeat(64),withoutCOFFTimestamp:'e'.repeat(64),coffTimestamp:1}};
 assert.throws(()=>compareUnsignedBuilds(data,data),/different build instances/);
 const next=structuredClone(data);next.buildInstance='job-b';
 assert.equal(compareUnsignedBuilds(data,next).timestampOnly,false);
 next.unsigned.sha256='f'.repeat(64);next.unsigned.coffTimestamp=2;
 assert.equal(compareUnsignedBuilds(data,next).timestampOnly,true);
 next.unsigned.withoutCOFFTimestamp='a'.repeat(64);
 assert.throws(()=>compareUnsignedBuilds(data,next),/Unexplained unsigned/);
});
