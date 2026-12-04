// Package an explicitly unverified portable candidate. No target execution.
import fs from 'node:fs';import path from 'node:path';import crypto from 'node:crypto';import {fileURLToPath} from 'node:url';
import {normalizeWindowsLayout} from './offline-windows-layout.mjs';
import {assertSafeRelativePath,planLinks} from './restore-offline-links.mjs';
const sha=p=>crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
const remap=f=>f.startsWith('host/')?'runtime/vendor/'+f.slice(5):f.startsWith('mobile/')?'runtime/vendor/dshd-remote/'+f.slice(7):f.startsWith('node/')?'runtime/node/'+f.slice(5):f.startsWith('target-packages/')?'runtime/'+f:f;
function copyFile(source,target){fs.mkdirSync(path.dirname(target),{recursive:true});if(/\.(json|ya?ml|toml|ini|conf|env)$/i.test(source))fs.copyFileSync(source,target);else{try{fs.linkSync(source,target);}catch(e){if(e&&e.code==='EXDEV')fs.copyFileSync(source,target);else throw e;}}}
function copyTree(source,target){const st=fs.lstatSync(source);if(st.isSymbolicLink())throw Error('Unexpected target package link');if(st.isDirectory()){fs.mkdirSync(target,{recursive:true});for(const f of fs.readdirSync(source))copyTree(path.join(source,f),path.join(target,f));}else copyFile(source,target);}
const GIB=1024**3;
const isCopyConfig=p=>/\.(json|ya?ml|toml|ini|conf|env)$/i.test(p);
const safeFileSize=p=>{const st=fs.statSync(p,{throwIfNoEntry:false});return st?.isFile()?st.size:0;};
function dirBytes(dir,copyAll=true){const st=fs.lstatSync(dir,{throwIfNoEntry:false});if(!st)return 0;if(st.isSymbolicLink())return 0;if(st.isFile())return copyAll||isCopyConfig(dir)?st.size:0;if(!st.isDirectory())return 0;let total=0;for(const n of fs.readdirSync(dir))total+=dirBytes(path.join(dir,n),copyAll);return total;}
function stripWindowsExtendedPrefix(p){if(/^\\\\\?\\UNC\\/i.test(p))return '\\\\'+p.slice(8);if(/^\\\\[?.]\\[A-Za-z]:([\\/]|$)/.test(p))return p.slice(4);if(/^\\\?\?\\[A-Za-z]:([\\/]|$)/.test(p))return p.slice(4);return p;}
function canonicalVolumeRoot(targetPath,platform=process.platform){if(platform==='win32'){const cleaned=stripWindowsExtendedPrefix(targetPath);const root=(path.win32.parse(cleaned).root||path.win32.parse(path.win32.resolve(cleaned)).root).replaceAll('/','\\');return root.toUpperCase();}return path.parse(path.resolve(targetPath)).root;}
export function resolveExistingRealpath(targetPath,opts={}){
 const platform=opts.platform??process.platform;
 const realpathSync=opts.realpathSync||fs.realpathSync;
 const pathApi=platform==='win32'?path.win32:path.posix;
 const cleaned=platform==='win32'?stripWindowsExtendedPrefix(targetPath):targetPath;
 let current=pathApi.isAbsolute(cleaned)?pathApi.normalize(cleaned):path.resolve(cleaned);
 if(!opts.realpathSync&&platform!==process.platform)return current;
 const suffix=[];
 while(true){
  try{
   const real=realpathSync(current);
   const resolvedReal=platform==='win32'?stripWindowsExtendedPrefix(real):real;
   return suffix.length?pathApi.join(resolvedReal,...suffix.reverse()):resolvedReal;
  }catch(err){
   const code=err&&typeof err==='object'?err.code:undefined;
   if((code==='ENOENT'||code==='ENOTDIR')&&pathApi.dirname(current)!==current){suffix.push(pathApi.basename(current));current=pathApi.dirname(current);continue;}
   return current;
  }
 }
}
function sameVolume(a,b,opts={}){
 const platform=opts.platform??process.platform;
 const realA=resolveExistingRealpath(a,opts),realB=resolveExistingRealpath(b,opts);
 const sa=fs.statSync(realA,{throwIfNoEntry:false}),sb=fs.statSync(realB,{throwIfNoEntry:false});
 if(!sa||!sb||sa.dev!==sb.dev)return false;
 if(platform==='win32')return canonicalVolumeRoot(realA,platform)===canonicalVolumeRoot(realB,platform);
 return true;
}
export function validateCandidateManifestPaths(source,m){
 const seenTargets=new Set();
 for(const f of Object.keys(m.files||{})){
  assertSafeRelativePath(f,'Unsafe source manifest path');
  if(f.includes('/.bin/'))continue;
  const mapped=remap(f);
  assertSafeRelativePath(mapped,'Unsafe candidate file path');
  const folded=mapped.toLowerCase();
  if(seenTargets.has(folded))throw Error(`Conflicting normalized candidate path: ${mapped}`);
  seenTargets.add(folded);
 }
 for(const f of Object.keys(m.links||{})){
  assertSafeRelativePath(f,'Unsafe source link path');
  if(f.includes('/.bin/'))continue;
  const mappedLink=remap(f);
  assertSafeRelativePath(mappedLink,'Unsafe candidate link path');
  const target=fs.realpathSync(path.join(source,f)),relative=path.relative(source,target);
  if(relative==='..'||relative.startsWith('..'+path.sep)||path.isAbsolute(relative))throw Error('Source link escapes graph');
  const rawRel=relative.split(path.sep).join('/');
  assertSafeRelativePath(rawRel,'Unsafe source link target');
  let mappedTarget=remap(rawRel);
  if(f.startsWith('mobile/')&&mappedTarget.startsWith('runtime/target-packages/')){
   const suffix=mappedTarget.slice('runtime/target-packages/'.length);
   mappedTarget='runtime/vendor/dshd-remote/.target-packages/'+suffix;
  }
  assertSafeRelativePath(mappedTarget,'Unsafe candidate link target');
  const foldedLink=mappedLink.toLowerCase();
  if(foldedLink===mappedTarget.toLowerCase()||seenTargets.has(foldedLink))throw Error(`Conflicting normalized candidate link path: ${mappedLink}`);
  seenTargets.add(foldedLink);
 }
}
export function estimatePackageCopyBytes(source,destParent,m,c,opts={}){
 if(typeof opts.estimatedBytes==='number')return opts.estimatedBytes;
 const platform=opts.platform??process.platform;
 const crossVolume=opts.crossVolume??!sameVolume(source,destParent,{...opts,platform});
 let total=256*1024;
 for(const f of Object.keys(m.files||{})){assertSafeRelativePath(f,'Unsafe source manifest path');if(f.includes('/.bin/'))continue;if(crossVolume||isCopyConfig(f))total+=safeFileSize(path.join(source,f));}
 const copiedPackages=new Set();
 for(const f of Object.keys(m.links||{})){
  assertSafeRelativePath(f,'Unsafe source link path');
  if(f.includes('/.bin/'))continue;
  let target;try{target=fs.realpathSync(path.join(source,f));}catch{continue;}
  const relative=path.relative(source,target);
  if(relative==='..'||relative.startsWith('..'+path.sep)||path.isAbsolute(relative))throw Error('Source link escapes graph');
  const mapped=remap(relative.split(path.sep).join('/'));
  if(f.startsWith('mobile/')&&mapped.startsWith('runtime/target-packages/')){
   const pkgName=mapped.slice('runtime/target-packages/'.length).split('/')[0];
   if(!copiedPackages.has(pkgName)){copiedPackages.add(pkgName);total+=dirBytes(path.join(source,'target-packages',pkgName),crossVolume);}
  }
 }
 if(!sameVolume(path.dirname(c.exe),destParent,{...opts,platform}))total+=safeFileSize(c.exe);
 if(c.previewHelper&&!sameVolume(path.dirname(c.previewHelper),destParent,{...opts,platform}))total+=safeFileSize(c.previewHelper);
 const termSame=sameVolume(c.terminalDir,destParent,{...opts,platform});
 for(const f of ['ghostty-vt.dll','ghostty-vt.dll.LICENSE','terminal-runtime.json'])if(!termSame||isCopyConfig(f))total+=safeFileSize(path.join(c.terminalDir,f));
 if(c.resources)total+=dirBytes(c.resources);
 return total;
}
export function assertDestinationSpace(source,root,m,c,opts={}){
 const platform=opts.platform??process.platform;
 const statfsFn=opts.statfsSync||fs.statfsSync;
 const destParent=path.dirname(root);
 const resolvedParent=resolveExistingRealpath(destParent,{...opts,platform});
 const st=statfsFn(resolvedParent);
 const freeBytes=Number(st.bavail)*Number(st.bsize);
 const requiredBytes=estimatePackageCopyBytes(source,resolvedParent,m,c,{...opts,platform});
 const resolvedVolume=canonicalVolumeRoot(resolveExistingRealpath(root,{...opts,platform}),platform);
 const isWinCDrive=platform==='win32'&&resolvedVolume==='C:\\';
 const reserveBytes=isWinCDrive?(opts.cDriveReserveBytes??(requiredBytes>=GIB?50*GIB:0)):0;
 if(!Number.isFinite(freeBytes)||freeBytes<requiredBytes+reserveBytes){
  throw Error(`Insufficient destination free space on ${resolvedVolume} for ${root}: requires ${requiredBytes} bytes copy plus ${reserveBytes} bytes reserve, only ${freeBytes} bytes free`);
 }
}
export function packageCandidate(config,opts={}){const removeDir=opts.rmSync||fs.rmSync;const c=JSON.parse(fs.readFileSync(config)),source=path.resolve(c.source),root=path.resolve(c.destination);if(fs.existsSync(root)||root.startsWith(source+path.sep)||source.startsWith(root+path.sep))throw Error('Fresh separate destination required');const m=JSON.parse(fs.readFileSync(path.join(source,'offline-preparation.json')));if(m.status!=='prepared'||m.runtime_verified!==false)throw Error('Expected unverified prepared graph');
 if(sha(c.exe)!==c.exeSHA256||sha(path.join(c.terminalDir,'ghostty-vt.dll'))!==c.terminalSHA256)throw Error('EXE/terminal input changed');
 // Optional explicit, hash-pinned companion; never discover or execute a helper from a workspace.
 if(c.previewHelper&&(!/^[0-9a-f]{64}$/.test(c.previewHelperSHA256||'')||sha(c.previewHelper)!==c.previewHelperSHA256))throw Error('Preview helper input changed or lacks SHA256');
 if(!c.previewHelper&&c.previewHelperSHA256)throw Error('Preview helper path missing');
 validateCandidateManifestPaths(source,m);
 fs.mkdirSync(path.dirname(root),{recursive:true});
 assertDestinationSpace(source,root,m,c,opts);
 const stage=fs.mkdtempSync(path.join(path.dirname(root),'.'+path.basename(root)+'.staging-'));
 let links,layout,result;
 try{
  for(const [f,expectedSha] of Object.entries(m.files)){if(f.includes('/.bin/'))continue;const srcPath=path.join(source,f);if(typeof expectedSha!=='string'||!/^[0-9a-f]{64}$/.test(expectedSha))throw Error(`Source manifest lacks valid SHA256 for ${f}`);if(sha(srcPath)!==expectedSha)throw Error(`Source prepared file changed or invalid digest: ${f}`);copyFile(srcPath,path.join(stage,remap(f)));}
  links=[];for(const f of Object.keys(m.links)){if(f.includes('/.bin/'))continue;const target=fs.realpathSync(path.join(source,f)),relative=path.relative(source,target);if(relative==='..'||relative.startsWith('..'+path.sep)||path.isAbsolute(relative))throw Error('Source link escapes graph');let mapped=remap(relative.split(path.sep).join('/'));
  if(f.startsWith('mobile/')&&mapped.startsWith('runtime/target-packages/')){const suffix=mapped.slice('runtime/target-packages/'.length),name=suffix.split('/')[0];const packageTarget=path.join(stage,'runtime/vendor/dshd-remote/.target-packages',name);if(!fs.existsSync(packageTarget))copyTree(path.join(stage,'runtime/target-packages',name),packageTarget);mapped='runtime/vendor/dshd-remote/.target-packages/'+suffix;}
  links.push({path:remap(f),target:mapped,kind:fs.statSync(target).isDirectory()?'directory':'file'});}
  if(c.previewHelper)copyFile(c.previewHelper,path.join(stage,'whaleisle-preview.exe'));
  copyFile(c.exe,path.join(stage,'whaleisle.exe'));for(const f of ['ghostty-vt.dll','ghostty-vt.dll.LICENSE','terminal-runtime.json'])copyFile(path.join(c.terminalDir,f),path.join(stage,f));
  if(c.resources){fs.cpSync(c.resources,path.join(stage,'resources'),{recursive:true,dereference:false});}
  fs.writeFileSync(path.join(stage,'restore-offline-links.mjs'),"export * from './candidate-tools/restore-offline-links.mjs';\r\nimport path from 'node:path';\r\nimport {fileURLToPath} from 'node:url';\r\nimport {restore} from './candidate-tools/restore-offline-links.mjs';\r\nif(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){try{console.log(JSON.stringify(restore(path.resolve(process.argv[2]||path.dirname(fileURLToPath(import.meta.url)))),null,2));}catch(e){console.error(e.message);process.exitCode=1;}}\r\n");
  const toolsDir=path.join(stage,'candidate-tools');fs.mkdirSync(toolsDir,{recursive:true});
  for(const name of ['activate-offline-candidate.mjs','verify-offline-native.mjs','restore-offline-links.mjs','current-host.mjs','current-host-readiness.mjs','host-provenance.mjs','session-runtime.mjs','session-runtime-readiness.mjs','session-runtime-graph.mjs','windows-background-runtime.mjs','stage-third-party-plugins.mjs','mobile-runtime.mjs','mobile-runtime-assets.json','offline-windows-runtime.mjs','offline-windows-layout.mjs'])fs.copyFileSync(fileURLToPath(new URL('./'+name,import.meta.url)),path.join(toolsDir,name));
  fs.copyFileSync(fileURLToPath(new URL('../internal/hostprovenance/host-provenance.json',import.meta.url)),path.join(toolsDir,'host-provenance.json'));
  fs.writeFileSync(path.join(stage,'VERIFY-AND-ACTIVATE.cmd'),'@echo off\r\n"%~dp0runtime\\node\\node.exe" "%~dp0candidate-tools\\activate-offline-candidate.mjs" "%~dp0."\r\nexit /b %errorlevel%\r\n');
  const linkManifest={format:1,targetPlatform:'win32',targetArch:'x64',runtime_verified:false,links};
  fs.writeFileSync(path.join(stage,'candidate-links.json'),JSON.stringify(linkManifest,null,2));
  layout=normalizeWindowsLayout(stage,undefined,'runtime/node/node.exe');
  planLinks(stage,linkManifest); // one static path/target validation; no junction creation
  const runtimeFiles={};
  function scanRuntime(dir){for(const entry of fs.readdirSync(dir,{withFileTypes:true})){const full=path.join(dir,entry.name);if(entry.isSymbolicLink())throw Error('Unexpected link in staged runtime');if(entry.isDirectory())scanRuntime(full);else runtimeFiles[path.relative(stage,full).split(path.sep).join('/')]=sha(full);}}
  scanRuntime(path.join(stage,'runtime'));
  const linksManifestSHA256=sha(path.join(stage,'candidate-links.json'));
  result={status:'portable-candidate-links-not-restored',runtime_verified:false,targetPlatform:'win32',targetArch:'x64',exeSHA256:c.exeSHA256,previewHelperSHA256:c.previewHelper?c.previewHelperSHA256:null,terminalSHA256:c.terminalSHA256,linksManifestSHA256,runtimeFiles,sourcePreparationSHA256:sha(path.join(source,'offline-preparation.json')),sourceBuilds:m.sourceBuilds,sourceInputs:m.inputs,targetAssets:m.assets,links:links.length,layout};
  fs.writeFileSync(path.join(stage,'candidate-status.json'),JSON.stringify(result,null,2));
  fs.writeFileSync(path.join(stage,'PREPARE-LINKS.cmd'),'@echo off\r\n"%~dp0runtime\\node\\node.exe" "%~dp0candidate-tools\\restore-offline-links.mjs" "%~dp0."\r\nif errorlevel 1 exit /b 1\r\necho Links restored. Windows native runtime remains UNVERIFIED.\r\n');
  fs.writeFileSync(path.join(stage,'README-CANDIDATE.txt'),'UNVERIFIED WINDOWS X64 PORTABLE CANDIDATE\r\nThis folder contains ordinary files only; ZIP extraction does not need symbolic-link support.\r\nOn Windows, run PREPARE-LINKS.cmd with ordinary user permissions to restore only manifest-listed directory junctions and file hardlinks inside this folder. Do not run as administrator or change ExecutionPolicy. If the filesystem does not support junctions/hardlinks, use a local NTFS folder; do not request elevation.\r\nThis step never starts WhaleIsle, Host, mobile, a model or account. It does not mark runtime_verified true. Real Windows native-load and startup verification is still required. Source Linux manifests are retained as provenance only; no production .runtime-staged marker exists.\r\nMove or ZIP this folder BEFORE restoring links. After relocation, re-extract a clean copy rather than accepting stale junctions.\r\n');
  fs.renameSync(stage,root);
 }catch(err){
  let cleanupErr;
  try{
   removeDir(stage,{recursive:true,force:true});
  }catch(e){
   cleanupErr=e;
  }
  if(cleanupErr){
   throw new Error(
    `${err instanceof Error?err.message:String(err)}; failed to remove staging directory ${stage}: ${cleanupErr instanceof Error?cleanupErr.message:String(cleanupErr)}`,
    {cause:err},
   );
  }
  throw err;
 }
 return {destination:root,status:result.status,runtime_verified:false,links:links.length,layout};}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){try{console.log(JSON.stringify(packageCandidate(process.argv[2]),null,2));}catch(e){console.error(e.stack);process.exitCode=1;}}
