// Operator-side release inventory. This module does not run artifacts, mount a
// disk image, contact CI, access signing keys, or write output files.
import fs from 'node:fs';
import path from 'node:path';
import {createHash} from 'node:crypto';
import {inspectDMG} from './macos-native-artifacts.mjs';
import {verifyOfficePrimary, verifyPackagedOffice} from './office-runtime-carrier.mjs';
import {peBuildFingerprint} from './release-reproducibility.mjs';

const sha = /^[a-f0-9]{64}$/;
const cfgLimit=1024*1024;
const catalogLimit=16*1024*1024;
const installersLimit=8*2**30;
const object = v => v !== null && typeof v === 'object' && !Array.isArray(v);
const local = p => !/^[\\/]{2}|:\/\//.test(p) && path.isAbsolute(p);
const samePath = (l,r) => path.relative(l,r) === '';
const recordText = t => typeof t==='string' && t.trim()===t && t.length>0 && t.length<=300 && !/[\x00-\x1f\x7f]/.test(t);
const segments = name => recordText(name) && name.split('/').every(s =>
  s && s!=='.' && s!=='..' && !/[:\\<>*?"|]|[ .]$/.test(s) && !/^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(s));
const trustSource = (source,kinds) => object(source) && kinds.includes(source.kind) &&
  recordText(source.reference) && !/^(?:unknown|unverified|tbd|未知|待核实)$/i.test(source.reference);
const ids = /^\d{1,5}\.\d{1,5}\.\d{1,5}(?:[-+][0-9A-Za-z.-]+)?$/;
const production = v => typeof v==='string' && ids.test(v) && !/^0\.0\.0(?:[-+]|$)/.test(v);
const missing = text => ({status:'missing',reason:text});
const invalid = text => ({status:'invalid',reason:text});

function realLocal(p,directory) {
  if (typeof p!=='string'||!local(p)) throw Error('Use an explicit absolute local path');
  const absolute=path.resolve(p);
  const entry=fs.lstatSync(absolute);
  if (entry.isSymbolicLink() || !(directory ? entry.isDirectory() : entry.isFile()) ||
      !samePath(absolute,fs.realpathSync(absolute))) throw Error('Links, junctions and special files are not accepted');
  return absolute;
}

function localPath(root,name,directory) {
  if (!segments(name)) throw Error('Use a relative file path within artifactRoot (no links or traversal)');
  let target=realLocal(root,true);
  const parts=name.split('/');
  for (const part of parts.slice(0,-1)) target=realLocal(path.join(target,part),true);
  return realLocal(path.join(target,parts.at(-1)),directory);
}

function bytes(file,limit) {
  const st=fs.lstatSync(file);
  if (!st.isFile() || st.isSymbolicLink() || st.size<1 || st.size>limit) throw Error('Unexpected artifact size or file type');
  const data=fs.readFileSync(file);
  if (data.length!==st.size) throw Error('Artifact changed during offline preflight');
  return data;
}
const json = data => JSON.parse(data.toString('utf8').replace(/^\uFEFF/,''));
const readSHA = data => createHash('sha256').update(data).digest('hex');
export function readReadinessConfig(file) {
  if (typeof file!=='string'||/^[\\/]{2}|:\/\/|\x00/.test(file)) throw Error('Use a local readiness config file');
  return json(bytes(realLocal(path.resolve(file),false),cfgLimit));
}

// A source label is supplied by the operator, not authenticated by this tool.
// Without both source declaration and independently obtained expected bytes,
// leave the artifact entirely unopened (including untrusted local paths).
async function artifact(root,spec,kinds,check,{directory=false,hashField='sha256'}={}) {
  if (spec==null) return {report:missing('No local artifact was supplied')};
  if (!object(spec)) return {report:invalid('Expected an artifact object')};
  const answer={
    ...(recordText(spec.path)?{path:spec.path}:{}),
    ...(trustSource(spec.source,kinds)?{source:{kind:spec.source.kind,reference:spec.source.reference}}:{}),
    ...(typeof spec[hashField]==='string'&&sha.test(spec[hashField])?{expectedSHA256:spec[hashField]}:{})
  };
  if (!answer.source) return {report:{...answer,status:'unverified-source',reason:'Supply approved source kind and reference: '+kinds.join(' or ')}};
  if (!answer.expectedSHA256) return {report:{...answer,status:'missing-trust',reason:'Supply an independently obtained lowercase SHA-256 ('+hashField+')'}};
  if (!root) return {report:{...answer,...missing('No artifactRoot was supplied')}};
  let measured;
  try {
    const file=localPath(root,spec.path,directory);
    const setDigest = digest => {
      measured=digest;
      if (digest!==answer.expectedSHA256) throw Error('SHA-256 differs from the independently supplied expectation');
    };
    const value=await check(file,setDigest);
    return {value, report:{...answer,status:'offline-verified',sha256:measured}};
  } catch (err) {
    if (typeof err.observedSHA256==='string'&&sha.test(err.observedSHA256)) measured=err.observedSHA256;
    return {report:{...answer,...(measured===undefined?{}:{sha256:measured}),
      ...(err.code==='ENOENT'?missing('Path absent or a required component is missing'):invalid(err.message))}};
  }
}

function group(status,artifacts,blockers,next) {
  return {status,artifacts,blockers,next};
}
const verified = r => r.report.status==='offline-verified';
const aggregate = (entries,blockers) => entries.every(x=>x.report.status==='missing') ? 'missing' :
  entries.every(verified)&&!blockers.length ? 'offline-inputs-verified' : 'blocked';

function strictlyOlder(prior,next) {
  if (!production(prior)||!/^\d{1,5}\.\d{1,5}\.\d{1,5}$/.test(prior)||!production(next)) return false;
  const a=prior.split('.').map(Number), b=next.split(/[-+]/)[0].split('.').map(Number);
  return a.map((v,i)=>v-b[i]).find(d=>d!==0)<0;
}

export async function buildCandidateReadiness(config, release) {
  if (!object(config)||config.schemaVersion!==1) throw Error('Expected a schemaVersion: 1 readiness config');
  const {artifactRoot:root, office, windows:w, macos:m, catalog:c, catalogPublicKeys, ...other}=config;
  if (Object.keys(other).some(k=>k!=='schemaVersion')) throw Error('Unknown readiness config field');
  for (const [key,spec] of Object.entries({office,windows:w,macos:m,catalog:c})) {
    if (spec!=null&&!object(spec)) throw Error(key+' must be an object when supplied');
  }
  if (root!=null&&(typeof root!=='string'||!local(root))) throw Error('artifactRoot must be an absolute local directory');

  const offices=['primary-runtime','staged-runtime'];
  const officeKind=office?.kind;
  const carrier=officeKind==null&&office==null ? {report:missing('No Office carrier path or independent Office tree digest')} :
    !offices.includes(officeKind) ? {report:invalid('Office kind must be primary-runtime or staged-runtime')} :
    await artifact(root,office,officeKind==='primary-runtime'?['approved-materials']:['trusted-build-run'],(dir,setDigest)=>{
      if (officeKind==='staged-runtime') {
        // Office's historical helper resolves internal vendor aliases. Confine
        // its traversal to the explicitly selected candidate runtime root.
        realLocal(path.join(dir,'vendor','deepseek-harness'),true);
        const proof=verifyPackagedOffice(dir,office.treeSHA256);
        if (!proof) throw Error('Staged runtime does not carry independently bundled Office');
        setDigest(proof.treeSHA256);
        return proof;
      }
      const proof=verifyOfficePrimary(dir,office.treeSHA256);
      setDigest(proof.treeSHA256);
      return proof;
    },{directory:true,hashField:'treeSHA256'});
  const officeBlockers=[];
  if (verified(carrier)&&officeKind==='primary-runtime') officeBlockers.push('No staged same-Host Office receipt or matching native LibreOffice Kit evaluated');

  const installer=async(file,setDigest)=>{
    if (!file.toLowerCase().endsWith('.exe')||fs.statSync(file).size>installersLimit) throw Error('Expected a Windows .exe installer');
    // The NSIS loader architecture is not the installed payload architecture.
    // Use the existing PE check and its exact hash, never the normalized hash.
    setDigest((await peBuildFingerprint(file)).sha256);
  };
  const winCandidate=await artifact(root,w?.candidate,['trusted-build-run'],installer);
  const winPrevious=await artifact(root,w?.previous,['verified-release'],installer);
  const identity=await artifact(root,w?.stageIdentity,['trusted-build-run'],(file,setDigest)=>{
    const data=bytes(file,cfgLimit);setDigest(readSHA(data));
    return release.windowsIdentity(json(data),w.arch,w.candidate?.version,w.candidate?.sha256);
  });
  const windowsBlockers=[];
  if (w!=null) {
    if (w.arch!=='amd64') windowsBlockers.push('Expected the supported Windows amd64 candidate target');
    if (!production(w.candidate?.version)) windowsBlockers.push('Missing or invalid candidate version');
    if (!strictlyOlder(w.previous?.version,w.candidate?.version)) windowsBlockers.push('A distinct, strictly older stable MyGo release is required');
    if (winCandidate.report.sha256&&winCandidate.report.sha256===winPrevious.report.sha256) windowsBlockers.push('Current and prior installers contain the same bytes');
    if (identity.report.source&&winCandidate.report.source&&identity.report.source.reference!==winCandidate.report.source.reference) windowsBlockers.push('Candidate and stage identity must come from the same build run and attempt');
    try {release.expectedWindowsCatalogTrust(w.candidate?.version,w.sourceCommit,catalogPublicKeys);}
    catch {windowsBlockers.push('Supply the exact candidate source revision and independent public catalog keyring');}
  }

  const dmg=await artifact(root,m?.candidate,['trusted-signing-run'],async(file,setDigest)=>{
    inspectDMG(file);
    setDigest(await release.digest(file));
  });
  const preSign=await artifact(root,m?.preSign,['trusted-build-run'],(file,setDigest)=>{
    const data=bytes(file,cfgLimit);setDigest(readSHA(data));
    return json(data);
  });
  const macBlockers=[];
  if (m!=null) {
    if (!['amd64','arm64'].includes(m.arch)) macBlockers.push('Select the published macOS architecture');
    if (typeof m.team!=='string'||!/^[A-Z0-9]{10}$/.test(m.team)) macBlockers.push('Supply the expected Apple signing Team ID from trusted configuration');
    if (!production(m.candidate?.version)) macBlockers.push('Missing or invalid macOS candidate version');
    let expected;
    try {expected=release.expectedCatalogTrust(m.candidate?.version,m.sourceCommit,m.candidateBuildID,catalogPublicKeys);}
    catch {macBlockers.push('Supply the exact candidate version, commit, build run attempt and independent public catalog keyring');}
    if (expected&&verified(preSign)) {
      try {release.compareCompiledCatalogTrust(preSign.value,expected);}
      catch (err) {macBlockers.push(err.message);}
    }
  }

  const catalogFile=await artifact(root,c?.file,['trusted-build-run','approved-signing-service'],(file,setDigest)=>{
    const data=bytes(file,catalogLimit);setDigest(readSHA(data));return data;
  });
  const signature=await artifact(root,c?.signature,['approved-signing-service'],(file,setDigest)=>{
    const data=bytes(file,1024);setDigest(readSHA(data));return data.toString('ascii');
  });
  const catalogBlockers=[];
  let exactSignatureVerified=false;
  if (verified(catalogFile)&&verified(signature)) {
    try {
      release.verifyCatalogSignature(catalogFile.value,signature.value,catalogPublicKeys);
      const data=json(catalogFile.value);
      if (data?.schemaVersion!==2||data.application!=='whaleisle-mygo'||!Array.isArray(data.releases)||
          data.catalogTrustSHA256!==release.catalogTrustFingerprint(catalogPublicKeys)) throw Error('Unexpected signed catalog schema, product or keyring');
      exactSignatureVerified=true;
    } catch (err) {catalogBlockers.push(err.message);}
  }
  return {schemaVersion:1,mode:'offline-input-readiness',artifactRoot:root??null,platformAcceptance:'not-run',publicationAuthorized:false,
    sourceProof:'Operator declarations; this tool does not authenticate their origin',
    office:group(verified(carrier)?(officeBlockers.length?'materials-only':'offline-inputs-verified'):carrier.report.status,{carrier:{...carrier.report,kind:officeKind??null}},
      officeBlockers,'Requires a provisioned native Kit, compiled Office pin and future isolated Windows skills/recovery check'),
    windows:group(aggregate([winCandidate,winPrevious,identity],windowsBlockers),{candidate:{kind:'windows-pe-installer',...winCandidate.report},previous:{kind:'windows-pe-installer',...winPrevious.report},stageIdentity:{kind:'windows-stage-identity',...identity.report}},
      windowsBlockers,'No installer ran; still require trusted hosted clean/upgrade jobs, installed payload/Host trust and prior-data readback'),
    macos:group(aggregate([dmg,preSign],macBlockers),{dmg:{kind:'udif-dmg',...dmg.report},preSign:{kind:'pre-sign-trust-report',...preSign.report}},macBlockers,
      'DMG header and exact bytes only; no Apple signature, notarization, actual app architecture, launch or preview was verified'),
    catalog:{...group(aggregate([catalogFile,signature],catalogBlockers),{file:catalogFile.report,signature:signature.report},catalogBlockers,
      'A detached catalog signature does not establish Apple or Windows publisher signatures or authorize release'), exactSignatureVerified}
  };
}
