// Data-only Windows Office preflight; never launches an interpreter or document.
import fs from 'node:fs';
import path from 'node:path';
import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';

export const officeReceiptFile = 'office-payload.json';
const {version:hostVersion} = JSON.parse(fs.readFileSync(new URL('./runtime-pin.json',import.meta.url),'utf8'));
const hex = /^[a-f0-9]{64}$/;
const version = /^\d+\.\d+\.\d+(?:[+-][0-9A-Za-z.-]+)?$/;
const hash = b => createHash('sha256').update(b).digest('hex');
const own = (o, k) => Object.hasOwn(o, k);

function statIf(file) {
  try { return fs.lstatSync(file); } catch (e) { if (e.code !== 'ENOENT') throw e; }
}
function within(dir, file) {
  const relative = path.relative(dir, file);
  return relative !== '' && relative !== '..' && !relative.startsWith('..'+path.sep) && !path.isAbsolute(relative);
}
function resolvedBelow(dir, file) {
  const resolved = fs.realpathSync(file);
  if (!within(dir, resolved)) throw Error('Office Host dependency escaped the verified runtime');
  return resolved;
}
function plain(file, directory = false) {
  const st = fs.lstatSync(file);
  if (st.isSymbolicLink() || !(directory ? st.isDirectory() : st.isFile())) {
    throw Error('Office carrier requires plain files and directories: '+path.basename(file));
  }
  return st;
}
function metadata(file) {
  const st = plain(file);
  if (st.size < 1 || st.size > 1024 * 1024) throw Error('Office metadata file has an invalid size');
  const bytes = fs.readFileSync(file);
  return {value:JSON.parse(bytes), sha256:hash(bytes)};
}
function pe64(file) {
  const st = plain(file), handle = fs.openSync(file,'r');
  try {
    const header = Buffer.alloc(64);
    if (fs.readSync(handle,header,0,64,0)!==64 || header.readUInt16LE(0)!==0x5a4d) throw Error('not PE');
    const offset = header.readUInt32LE(60);
    if (offset < 64 || offset + 26 > Math.min(st.size,1024*1024) ||
        fs.readSync(handle,header,0,26,offset)!==26 || header.readUInt32LE(0)!==0x4550 ||
        header.readUInt16LE(4)!==0x8664 || header.readUInt16LE(24)!==0x20b) throw Error('not x64 PE');
  } catch (error) {
    throw Error('Office carrier requires a Windows x64 PE: '+path.basename(file),{cause:error});
  } finally { fs.closeSync(handle); }
}

// Explicit independent trust is a SHA-256 over the actual relative files, not
// runtime.json.payloadDigest (which may describe the upstream download lock).
export function officeTreeSHA256(root, copyInto) {
  plain(root,true);
  root=fs.realpathSync(root);
  if (copyInto && (copyInto===root || within(root,copyInto) || within(copyInto,root))) {
    throw Error('Office carrier may not overlap its source');
  }
  const h=createHash('sha256').update('whaleisle-office-payload-v1\0');
  const seen=new Set(), chunk=Buffer.allocUnsafe(256*1024);
  function add(dir, relative) {
    for (const name of fs.readdirSync(dir).sort((a,b)=>Buffer.compare(Buffer.from(a),Buffer.from(b)))) {
      const r=relative ? relative+'/'+name : name;
      const folded=r.toLowerCase();
      if (/[:\\\0\r\n]|[ .]$/.test(name) || /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(name) ||
          seen.has(folded) || seen.size>=150_000) throw Error('Unsafe or ambiguous Office carrier path');
      seen.add(folded);
      const input=path.join(dir,name), dest=copyInto&&path.join(copyInto,...r.split('/'));
      const st=fs.lstatSync(input);
      if (st.isDirectory() && !st.isSymbolicLink()) {
        if (dest) fs.mkdirSync(dest);
        add(input,r);
      } else {
        if (!st.isFile() || st.isSymbolicLink()) throw Error('Office carrier must not contain filesystem links or special files');
        const from=fs.openSync(input, 'r');
        let to;
        try {
          const actual=fs.fstatSync(from);
          if (!actual.isFile()||actual.dev!==st.dev||actual.ino!==st.ino||actual.size!==st.size) throw Error('Office carrier changed during read');
          if (dest) to=fs.openSync(dest,'wx');
          h.update(r+'\0'+st.size+'\0');
          let total=0, n;
          while ((n=fs.readSync(from,chunk,0,chunk.length,null))>0) {
            h.update(chunk.subarray(0,n));
            if (to!==undefined && fs.writeSync(to,chunk,0,n)!==n) throw Error('Short write in Office stage');
            total+=n;
          }
          if (total!==st.size) throw Error('Office carrier changed during read');
        } finally {
          if (to!==undefined) fs.closeSync(to);
          fs.closeSync(from);
        }
      }
    }
  }
  add(root,'');
  return h.digest('hex');
}

function primaryManifest(root) {
  const {value:m,sha256}=metadata(path.join(root,'runtime.json'));
  if (m?.platform!=='win32' || m.arch!=='x64'||!version.test(m.desktopVersion??'')||
      !version.test(m.node??'')||!version.test(m.python??'')||!hex.test(m.payloadDigest??'')||
      !m.pythonPackages||Array.isArray(m.pythonPackages)||typeof m.pythonPackages!=='object'||Object.keys(m.pythonPackages).length===0||
      Object.entries(m.pythonPackages).some(([k,v])=>!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(k)||typeof v!=='string'||!/^\d[\w.!+-]*$/.test(v))||
      own(m,'components')) throw Error('Unsupported Windows x64 Office primary-runtime manifest');
  pe64(path.join(root,'dependencies/node/bin/node.exe'));
  pe64(path.join(root,'dependencies/python/python.exe'));
  plain(path.join(root,'dependencies/node/node_modules'),true);
  plain(path.join(root,'dependencies/python/Lib/site-packages'),true);
  if (own(m,'pnpm') && (!version.test(m.pnpm)||plain(path.join(root,'dependencies/pnpm/bin/pnpm.mjs')).size===0)) {
    throw Error('Declared pnpm is missing or unsupported');
  }
  return sha256;
}

function inspectHost(harness) {
  const root=fs.realpathSync(harness);
  function pkg(dir,name,expected) {
    const full=resolvedBelow(root,dir);
    const {value:m}=metadata(path.join(full,'package.json'));
    if (m?.name!==name || !version.test(m.version??'') || (expected && m.version!==expected)) {
      throw Error('Unexpected Office Host package: '+name);
    }
    return {full,version:m.version};
  }
  for (const [rel,name] of [
    ['packages/skill/tool-workspace-dependencies','dsh-tool-workspace-dependencies'],
    ['packages/skill/skill-office','dsh-skill-office'],
    ['packages/document/office-kit','dsh-office-kit'],
  ]) {
    const {full}=pkg(path.join(root,rel),'@deepseek-ai/'+name,hostVersion);
    if (!plain(path.join(full,'lib/index.js')).size) throw Error('Office Host package has no compiled entry: '+name);
  }
  const kit=pkg(path.join(root,'packages/document/office-kit/node_modules/@deepseek-ai/libreoffice-kit'),
    '@deepseek-ai/libreoffice-kit');
  const native=pkg(path.join(kit.full,'node_modules/@deepseek-ai/libreoffice-kit-win32-x64'),
    '@deepseek-ai/libreoffice-kit-win32-x64',kit.version);
  const {value:m}=metadata(path.join(native.full,'prebuilds.json'));
  const e=m?.engine;
  if (m?.status!=='built'||m.platform!=='win32-x64'||m.version!==kit.version||
      e?.kind!=='native'||typeof e.executable!=='string'||typeof e.programDirectory!=='string') {
    throw Error('Missing version-matched native Windows Office engine; WASM is not this carrier');
  }
  pe64(resolvedBelow(native.full,path.resolve(native.full,e.executable)));
  plain(resolvedBelow(native.full,path.resolve(native.full,e.programDirectory)),true);
  const assets=resolvedBelow(root,path.join(root,'packages/skill/skill-office/assets'));
  for (const s of ['office','office-docx','office-pptx','office-xlsx']) {
    if (!plain(resolvedBelow(assets,path.join(assets,s,'SKILL.md'))).size) throw Error('Missing bundled Office skill: '+s);
  }
  return kit.version;
}

export function verifyOfficePrimary(source, trustedSHA256) {
  if (typeof trustedSHA256!=='string'||!hex.test(trustedSHA256)) throw Error('An independently trusted Office carrier SHA-256 is required');
  const treeSHA256=officeTreeSHA256(source);
  if (treeSHA256!==trustedSHA256) throw Object.assign(Error('Office primary-runtime differs from the independently trusted digest'),{observedSHA256:treeSHA256});
  return {treeSHA256,runtimeManifestSHA256:primaryManifest(source)};
}

export function verifyPackagedOffice(runtime, trustedSHA256) {
  const primary=path.join(runtime,'primary-runtime'), stamp=path.join(runtime,officeReceiptFile);
  const hasPayload=statIf(primary), hasReceipt=statIf(stamp);
  if (!hasPayload&&!hasReceipt) return null; // No claim of independent Office support.
  if (!hasPayload||!hasReceipt) throw Error('Windows Office carrier missing payload or build receipt');
  const {value:r}=metadata(stamp);
  if (trustedSHA256!==undefined && (!hex.test(trustedSHA256)||r?.treeSHA256!==trustedSHA256)) {
    throw Error('Staged Office receipt differs from the independently trusted tree digest');
  }
  if (r?.schemaVersion!==1||r.platform!=='win32'||r.arch!=='x64'||!hex.test(r.treeSHA256??'')||
      !hex.test(r.runtimeManifestSHA256??'')||r.kitVersion!==inspectHost(path.join(runtime,'vendor/deepseek-harness'))||
      r.treeSHA256!==officeTreeSHA256(primary)||r.runtimeManifestSHA256!==primaryManifest(primary)) {
    throw Error('Windows Office carrier differs from its verified build receipt');
  }
  return r;
}

export function stageOfficeRuntime(source, trustedSHA256, runtime) {
  const {treeSHA256,runtimeManifestSHA256}=verifyOfficePrimary(source,trustedSHA256);
  const kitVersion=inspectHost(path.join(runtime,'vendor/deepseek-harness'));
  runtime=fs.realpathSync(runtime);
  const output=path.join(runtime,'primary-runtime'), stamp=path.join(runtime,officeReceiptFile);
  if (statIf(output)||statIf(stamp)) throw Error('Office stage destination must be fresh');
  fs.mkdirSync(output);
  if (officeTreeSHA256(source,output)!==treeSHA256||officeTreeSHA256(output)!==treeSHA256) {
    throw Error('Office carrier changed while staging; discard the incomplete stage');
  }
  const receipt={schemaVersion:1,platform:'win32',arch:'x64',treeSHA256,runtimeManifestSHA256,kitVersion};
  fs.writeFileSync(stamp,JSON.stringify(receipt,null,2)+'\n',{flag:'wx'});
  return receipt;
}

if (process.argv[1]&&fileURLToPath(import.meta.url)===path.resolve(process.argv[1])) {
  const [mode,...args]=process.argv.slice(2);
  try {
    if (mode==='stage'&&args.length===3) console.log(JSON.stringify(stageOfficeRuntime(...args)));
    else if (mode==='verify'&&args.length===1) console.log(JSON.stringify(verifyPackagedOffice(...args)));
    else throw Error('Usage: office-runtime-carrier.mjs stage <primary-runtime> <trusted-sha256> <fresh-stage/runtime> | verify <stage/runtime>');
  } catch (e) { console.error(e.message); process.exitCode=1; }
}
