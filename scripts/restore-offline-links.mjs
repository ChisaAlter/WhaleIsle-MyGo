// Ordinary-user Windows junction/hardlink restoration. No elevation or policy changes.
import fs from 'node:fs';import path from 'node:path';import crypto from 'node:crypto';import {fileURLToPath} from 'node:url';
import {verifyOfficialHostArtifacts} from './current-host-readiness.mjs';
const fileSHA256=p=>crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
export function assertSafeRelativePath(relative,message='Unsafe candidate path'){
 if(typeof relative!=='string'||!relative||relative.includes('\\')||path.isAbsolute(relative)||relative.split('/').some(p=>!p||p==='.'||p==='..'||p.includes(':')||/[\x00-\x1f<>"|?*]/.test(p)||/[. ]$/.test(p)||/^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)/i.test(p))){
  throw Error(message);
 }
}
export function planLinks(root,manifest){
 root=path.resolve(root);if(manifest.runtime_verified!==false||manifest.targetPlatform!=='win32'||manifest.targetArch!=='x64')throw Error('Expected unverified Windows x64 candidate');
 const safe=relative=>{assertSafeRelativePath(relative,'Unsafe candidate path');return path.join(root,...relative.split('/'));};
 const planned=[];const names=new Set();
 for(const item of manifest.links){const link=safe(item.path),target=safe(item.target),folded=link.toLowerCase();if(names.has(folded)||folded===target.toLowerCase()||!['directory','file'].includes(item.kind))throw Error('Invalid duplicate/self link');names.add(folded);planned.push({...item,link,target});}
 function parents(p){let current=path.dirname(p);while(current!==root){const st=fs.lstatSync(current,{throwIfNoEntry:false});if(st?.isSymbolicLink()||names.has(current.toLowerCase()))throw Error('Link path has redirected ancestor');if(st&&!st.isDirectory())throw Error('Non-directory parent');current=path.dirname(current);}}
 const rootReal=fs.realpathSync(root);if(rootReal!==root)throw Error('Candidate root must not be redirected');
 for(const item of planned){parents(item.link);parents(item.target);const source=fs.lstatSync(item.target,{throwIfNoEntry:false});if(!source||source.isSymbolicLink()||(item.kind==='directory'?!source.isDirectory():!source.isFile()))throw Error(`Missing physical link target: ${item.path}`);
  const existing=fs.lstatSync(item.link,{throwIfNoEntry:false});if(existing){if(item.kind==='directory'){if(!existing.isSymbolicLink()||fs.realpathSync(item.link)!==item.target)throw Error(`Refuse unexpected existing directory: ${item.path}`);}else if(!existing.isFile()||existing.isSymbolicLink()||existing.ino!==source.ino||existing.dev!==source.dev)throw Error(`Refuse unexpected existing file: ${item.path}`);item.exists=true;}
 }
 return planned;
}
export function verifyCandidateIntegrity(root,status,opts={}){
 root=fs.realpathSync(path.resolve(root));
 const resolvedStatus=status??JSON.parse(fs.readFileSync(path.join(root,'candidate-status.json'),'utf8'));
 if(resolvedStatus.runtime_verified!==false||resolvedStatus.targetPlatform!=='win32'||resolvedStatus.targetArch!=='x64')throw Error('Expected unverified Windows x64 candidate');
 verifyOfficialHostArtifacts(path.join(root,'runtime/vendor'),resolvedStatus.sourceBuilds?.host,opts);
 if(typeof resolvedStatus.linksManifestSHA256!=='string'||!/^[0-9a-f]{64}$/.test(resolvedStatus.linksManifestSHA256))throw Error('Candidate status lacks linksManifestSHA256');
 const linksPath=path.join(root,'candidate-links.json');
 if(fileSHA256(linksPath)!==resolvedStatus.linksManifestSHA256)throw Error('Candidate link manifest changed');
 const linkManifest=JSON.parse(fs.readFileSync(linksPath,'utf8'));
 const plan=planLinks(root,linkManifest);
 if(!resolvedStatus.exeSHA256||fileSHA256(path.join(root,'whaleisle.exe'))!==resolvedStatus.exeSHA256)throw Error('Candidate executable missing or changed');
 if(!resolvedStatus.terminalSHA256||fileSHA256(path.join(root,'ghostty-vt.dll'))!==resolvedStatus.terminalSHA256)throw Error('Candidate terminal library missing or changed');
 if(resolvedStatus.previewHelperSHA256&&fileSHA256(path.join(root,'whaleisle-preview.exe'))!==resolvedStatus.previewHelperSHA256)throw Error('Candidate preview helper missing or changed');
 const expectedFiles=resolvedStatus.runtimeFiles;
 if(!expectedFiles||typeof expectedFiles!=='object'||Array.isArray(expectedFiles)||Object.keys(expectedFiles).length===0)throw Error('Candidate status lacks runtimeFiles integrity map');
 const restoredHardlinks=new Set(plan.filter(item=>item.exists&&item.kind==='file').map(item=>path.relative(root,item.link).split(path.sep).join('/')));
 const runtimeDir=path.join(root,'runtime');
 if(!fs.statSync(runtimeDir,{throwIfNoEntry:false})?.isDirectory())throw Error('Candidate runtime directory missing');
 const actualFiles=new Map();
 function walkRuntime(dir){
  for(const entry of fs.readdirSync(dir,{withFileTypes:true})){
   const full=path.join(dir,entry.name);
   if(entry.isSymbolicLink())continue;
   if(entry.isDirectory()){walkRuntime(full);continue;}
   if(!entry.isFile())throw Error(`Unexpected non-file entry in candidate runtime: ${path.relative(root,full)}`);
   const rel=path.relative(root,full).split(path.sep).join('/');
   if(restoredHardlinks.has(rel))continue;
   actualFiles.set(rel,fileSHA256(full));
  }
 }
 walkRuntime(runtimeDir);
 for(const [rel,expectedHash] of Object.entries(expectedFiles)){
  assertSafeRelativePath(rel,'Unsafe runtime file entry in candidate status');
  if(typeof expectedHash!=='string'||!/^[0-9a-f]{64}$/.test(expectedHash))throw Error(`Invalid runtimeFiles digest for ${rel}`);
  if(actualFiles.get(rel)!==expectedHash)throw Error(`Candidate runtime file missing or changed: ${rel}`);
 }
 for(const rel of actualFiles.keys())if(!Object.hasOwn(expectedFiles,rel))throw Error(`Unexpected extra runtime file in candidate: ${rel}`);
 return {status:resolvedStatus,plan};
}
export function restore(root,opts={}){if(process.platform!=='win32')throw Error('Restore only on Windows; static planning is cross-platform');const {plan}=verifyCandidateIntegrity(root,undefined,opts);let created=0;for(const item of plan){if(item.exists)continue;fs.mkdirSync(path.dirname(item.link),{recursive:true});if(item.kind==='directory')fs.symlinkSync(item.target,item.link,'junction');else fs.linkSync(item.target,item.link);created++;}return {created,runtime_verified:false,status:'links-restored-native-runtime-unverified'};}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){try{console.log(JSON.stringify(restore(path.resolve(process.argv[2]||path.dirname(fileURLToPath(import.meta.url)))),null,2));}catch(e){console.error(e.message);process.exitCode=1;}}
