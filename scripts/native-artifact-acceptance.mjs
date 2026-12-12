// Evidence from the final artifact, separate from the staging metadata. A
// release operator must obtain receipts from a trusted, isolated acceptance job.
import fs from 'node:fs';
import path from 'node:path';
import {createHash, createPublicKey, verify} from 'node:crypto';
import {spawnSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {verifyRuntime} from './current-host.mjs';
import {officeReceiptFile, verifyPackagedOffice} from './office-runtime-carrier.mjs';
import {buildCandidateReadiness,readReadinessConfig} from './candidate-readiness.mjs';
const hex = /^[0-9a-f]{64}$/;
export async function digest(file) {
  const h = createHash('sha256');
  const st = fs.lstatSync(file);
  if (!st.isFile() || st.isSymbolicLink()) throw Error('Expected regular artifact: ' + file);
  for await (const b of fs.createReadStream(file)) h.update(b);
  return h.digest('hex');
}
const officeReceiptPath = 'runtime/' + officeReceiptFile;
const keyFiles = ['whaleisle.exe','whaleisle-preview.exe','ghostty-vt.dll','terminal-runtime.json','runtime/node/node.exe'];
async function windowsPayload(root) {
  const vendor = path.join(root, 'runtime/vendor');
  const host = await verifyRuntime(vendor);
  const names = keyFiles.concat(fs.existsSync(path.join(vendor,'current-host-build.json')) ?
    ['runtime/vendor/current-host-build.json'] :
    ['runtime/vendor/host-session-runtime.json','runtime/vendor/runtime-graph.json']);
  if (verifyPackagedOffice(path.join(root,'runtime'))) names.push(officeReceiptPath);
  const files = {};
  for (const n of names) files[n] = await digest(path.join(root, n));
  return {files, hostSourceCommit: host.sourceCommit, hostReadinessGuard: host.safetyPatch?.id};
}
export function compareAcceptance(e, expected) {
  for (const k of ['schemaVersion','application','platform','arch','version','installerSHA256','hostSourceCommit','hostReadinessGuard']) {
    if (e?.[k] !== expected[k]) throw Error('Final installer acceptance mismatch: ' + k);
  }
  if (!hex.test(e.installerSHA256) || !e.files || typeof e.files !== 'object' ||
      Object.keys(e.files).length !== Object.keys(expected.files).length ||
      Object.entries(expected.files).some(([n,h])=>!hex.test(h)||e.files[n]!==h)) throw Error('Final installed payload differs from the intended build');
}
async function expectedReceipt(root, installer, arch, version) {
  return {schemaVersion:1,application:'whaleisle-mygo',platform:'windows',arch,version,
    installerSHA256:await digest(installer),...await windowsPayload(root)};
}

function windowsIdentity(e, arch, version, installerHash) {
  if (e?.schemaVersion!==1 || e.application!=='whaleisle-mygo' || e.platform!=='windows' ||
      e.version!==version || e.arch!==arch || !hex.test(installerHash) || e.installerSHA256!==installerHash ||
      !/^[a-f0-9]{40,64}$/.test(e.hostSourceCommit ?? '') || !e.hostReadinessGuard) throw Error('Windows candidate identity does not name the expected installer and Host');
  const metadata = Object.hasOwn(e.files ?? {},'runtime/vendor/current-host-build.json') ?
    ['runtime/vendor/current-host-build.json'] : ['runtime/vendor/host-session-runtime.json','runtime/vendor/runtime-graph.json'];
  const names = [...keyFiles,...metadata];
  if (Object.hasOwn(e.files ?? {},officeReceiptPath)) names.push(officeReceiptPath);
  if (Object.keys(e.files ?? {}).length!==names.length || names.some(name=>!hex.test(e.files[name] ?? ''))) throw Error('Incomplete Windows candidate payload identity');
  return e;
}
export async function verifyWindowsAcceptance(inputs, stage, installer, arch, version, expectedTrust) {
  const expected = await expectedReceipt(stage,installer,arch,version);
  for (const scenario of ['clean','upgrade']) {
    const file = inputs?.[scenario];
    if (!file) throw Error('A trusted final installer acceptance receipt is required: '+scenario);
    const e = JSON.parse(fs.readFileSync(file,'utf8').replace(/^\uFEFF/,''));
    if (e.scenario !== scenario) throw Error('Wrong acceptance scenario: '+scenario);
    compareAcceptance(e, expected);
    compareCompiledCatalogTrust(e.compiledCatalogTrust, expectedTrust);
  }
  return expected.installerSHA256;
}
function decode64(s,n){
  if(typeof s!=='string')throw Error('Expected standard base64');
  const b=Buffer.from(s,'base64'); if(b.length!==n||b.toString('base64')!==s)throw Error('Invalid base64 length or encoding');return b;
}

function canonicalCatalogKeys(rawKeys) {
  if (typeof rawKeys !== 'string' || !rawKeys) throw Error('Configure the trusted Ed25519 catalog public keys');
  const keys = rawKeys.split(',');
  keys.forEach(key => decode64(key, 32));
  return [...new Set(keys)].sort();
}
export function catalogTrustFingerprint(rawKeys) {
  const material = 'whaleisle-native-catalog-keyring-v1\n' + canonicalCatalogKeys(rawKeys).join('\n') + '\n';
  return createHash('sha256').update(material).digest('hex');
}
function releaseCatalogTrust(version, sourceCommit, candidateBuildID, rawKeys) {
  if (typeof version !== 'string' || !/^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/.test(version) ||
      !/^[a-f0-9]{40,64}$/.test(sourceCommit ?? '')) throw Error('Exact candidate version and source commit are required');
  return {schemaVersion:1, version, sourceCommit, candidateBuildID, cleanSource:true, catalogTrustSHA256:catalogTrustFingerprint(rawKeys)};
}
export function expectedCatalogTrust(version, sourceCommit, candidateBuildID, rawKeys) {
  if (!/^[1-9]\d*\.[1-9]\d*$/.test(candidateBuildID ?? '')) throw Error('Exact macOS candidate build run/attempt is required');
  return releaseCatalogTrust(version, sourceCommit, candidateBuildID, rawKeys);
}
export function expectedWindowsCatalogTrust(version, sourceCommit, rawKeys) {
  // The runner attempt is provenance in the external receipt, not a salt in
  // Windows binary bytes, which are independently built and compared.
  return releaseCatalogTrust(version, sourceCommit, '', rawKeys);
}
export function compareCompiledCatalogTrust(actual, expected) {
  if (!hex.test(expected?.catalogTrustSHA256 ?? '')) throw Error('Missing independently expected update trust fingerprint');
  for (const k of ['schemaVersion','version','sourceCommit','candidateBuildID','cleanSource','catalogTrustSHA256']) {
    if (actual?.[k] !== expected[k]) throw Error('Candidate catalog trust report mismatch: ' + k);
  }
}
export function probeCompiledCatalogTrust(executable, expected) {
  const env=process.platform==='win32' ? {SystemRoot:process.env.SystemRoot} : {};
  const probe=spawnSync(executable,['--print-native-catalog-trust'],{encoding:'utf8',env,timeout:10000,maxBuffer:4096,windowsHide:true});
  if (probe.error || probe.status!==0) throw Error('Unable to read offline update trust from the desktop executable', {cause:probe.error});
  let report;
  try { report=JSON.parse(probe.stdout); } catch { throw Error('Invalid offline update trust report'); }
  compareCompiledCatalogTrust(report,expected);
  return report;
}
export function verifyMacOSAcceptance(receipt, expected) {
  for (const k of ['schemaVersion','application','platform','arch','version','installerSHA256','desktopSHA256','hostSourceCommit',
    'hostReadinessGuard','team','catalogTrustSHA256','sourceCommit','candidateBuildID','previewSigned','windowShown']) {
    if (receipt?.[k] !== expected[k]) throw Error('Final macOS DMG differs from build acceptance: ' + k);
  }
  if (!hex.test(receipt.installerSHA256) || !hex.test(receipt.desktopSHA256) || !hex.test(receipt.catalogTrustSHA256) ||
      !/^[a-f0-9]{40,64}$/.test(receipt.sourceCommit ?? '') || !/^[1-9]\d*\.[1-9]\d*$/.test(receipt.candidateBuildID ?? '') ||
      receipt.previewSigned !== true || receipt.windowShown !== true) throw Error('Incomplete final macOS acceptance evidence');
}
export function verifyCatalogSignature(bytes, signature, rawKeys) {
  const sig=decode64(signature.trim(),64), header=Buffer.from('302a300506032b6570032100','hex');
  const keys=canonicalCatalogKeys(rawKeys).map(s=>createPublicKey({key:Buffer.concat([header,decode64(s,32)]),type:'spki',format:'der'}));
  if(!keys.some(k=>verify(null,bytes,k,sig)))throw Error('No pinned release key verified the detached catalog signature');
}
if (process.argv[1] && path.resolve(process.argv[1])===fileURLToPath(import.meta.url)) {
  try {
    const [mode,...args]=process.argv.slice(2);
    if (mode==='readiness' && args.length<=1) {
      const config=args[0] ? readReadinessConfig(args[0]) : {schemaVersion:1};
      const report=await buildCandidateReadiness(config,{digest,windowsIdentity,expectedCatalogTrust,expectedWindowsCatalogTrust,
        compareCompiledCatalogTrust,verifyCatalogSignature,catalogTrustFingerprint});
      console.log(JSON.stringify(report,null,2));
    } else if (mode==='installed-windows' && args.length===8) {
      if (process.platform!=='win32'||process.env.GITHUB_ACTIONS!=='true'||process.env.RUNNER_ENVIRONMENT!=='github-hosted') throw Error('Run final installer acceptance on a fresh GitHub-hosted Windows runner');
      const [scenario,installed,stage,installer,arch,version,expectedHash,out]=args;
      if (!['clean','upgrade'].includes(scenario))throw Error('Invalid install scenario');
      const e=await expectedReceipt(installed,installer,arch,version);
      if (!hex.test(expectedHash)||e.installerSHA256!==expectedHash)throw Error('The tested installer changed');
      const expected=fs.lstatSync(stage).isDirectory() ? await expectedReceipt(stage,installer,arch,version) : windowsIdentity(JSON.parse(fs.readFileSync(stage,'utf8').replace(/^\uFEFF/,'')),arch,version,e.installerSHA256);
      compareAcceptance(e,expected);
      const trust=expectedWindowsCatalogTrust(version,process.env.GITHUB_SHA,process.env.WHALEISLE_CATALOG_PUBLIC_KEYS);
      const compiledCatalogTrust=probeCompiledCatalogTrust(path.join(installed,'whaleisle.exe'),trust);
      fs.writeFileSync(out,JSON.stringify({...e,scenario,compiledCatalogTrust},null,2)+'\n',{flag:'wx'});
    } else if (mode==='check-windows-catalog-trust-inputs' && args.length===1) {
      expectedWindowsCatalogTrust(args[0],process.env.GITHUB_SHA,process.env.WHALEISLE_CATALOG_PUBLIC_KEYS);
    } else if (mode==='prepare-windows-identity' && args.length===5) {
      const [stage,installer,arch,version,out]=args;
      const e=await expectedReceipt(stage,installer,arch,version);
      fs.writeFileSync(out,JSON.stringify(e,null,2)+'\n',{flag:'wx'});
    } else if(mode==='prepare-signed-output'&&args.length===3){
      const [candidate,rawKeys,newDir]=args,dir=path.resolve(newDir);
      if(fs.existsSync(dir))throw Error('Signed output directory must not yet exist');
      const bytes=fs.readFileSync(candidate),sig=fs.readFileSync(candidate+'.sig','ascii');
      verifyCatalogSignature(bytes,sig,rawKeys);
      const obj=JSON.parse(bytes.toString('utf8'));
      if(obj.application!=='whaleisle-mygo'||obj.schemaVersion!==2||!Array.isArray(obj.releases))throw Error('Invalid native catalog');
      if(obj.catalogTrustSHA256!==catalogTrustFingerprint(rawKeys))throw Error('Signing keys differ from the keyring accepted in the candidate catalog');
      const tmp=fs.mkdtempSync(path.join(path.dirname(dir),'.whale-catalog-'));
      try{
        fs.writeFileSync(path.join(tmp,'WhaleIsle-MyGo-releases.json.sig'),sig.trim()+'\n',{flag:'wx'});
        fs.writeFileSync(path.join(tmp,'WhaleIsle-MyGo-releases.json'),bytes,{flag:'wx'});
        fs.renameSync(tmp,dir);
      }catch(e){fs.rmSync(tmp,{recursive:true,force:true});throw e;}
    } else if(mode==='verify-catalog'&&args.length===2){
      const [catalog,publicKeys]=args;verifyCatalogSignature(fs.readFileSync(catalog),fs.readFileSync(catalog+'.sig','ascii'),publicKeys);
    } else throw Error('Usage: readiness [offline-inputs.json] | installed-windows ... | check-windows-catalog-trust-inputs <version> | prepare-windows-identity <stage> <installer> <arch> <version> <out> | verify-catalog <catalog> <public-keys> | prepare-signed-output <unsigned-catalog-with-.sig> <public-keys> <fresh-output-directory>');
  } catch(e){console.error(e.message);process.exitCode=1;}
}
