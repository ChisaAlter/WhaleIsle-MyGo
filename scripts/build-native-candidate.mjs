// Manual CI producer for the clean source being accepted. Never publish, sign,
// install the candidate, or select an untrusted/forked artifact run here.
import fs from 'node:fs';
import path from 'node:path';
import {spawnSync} from 'node:child_process';
import {digest, expectedCatalogTrust, expectedWindowsCatalogTrust, probeCompiledCatalogTrust} from './native-artifact-acceptance.mjs';
import {extract as extractTar, pack as packTar} from './materials-tar.mjs';

const e=process.env, [target]=process.argv.slice(2);
const platforms={'windows-amd64':['win32','x64','amd64'],'darwin-amd64':['darwin','x64','amd64'],'darwin-arm64':['darwin','arm64','arm64']};
const selected=platforms[target];
if(e.GITHUB_ACTIONS!=='true'||e.RUNNER_ENVIRONMENT!=='github-hosted'||!e.RUNNER_TEMP||
    !selected||selected[0]!==process.platform||selected[1]!==process.arch) throw Error('A matching disposable GitHub-hosted candidate builder is required');

const [os,,arch]=selected, version=e.RELEASE_VERSION;
const buildID=e.GITHUB_RUN_ID+'.'+e.GITHUB_RUN_ATTEMPT;
if(!/^[1-9]\d*\.[1-9]\d*$/.test(buildID)) throw Error('An exact candidate run and attempt are required');
const trust=os==='win32' ? expectedWindowsCatalogTrust(version,e.GITHUB_SHA,e.WHALEISLE_CATALOG_PUBLIC_KEYS) :
  expectedCatalogTrust(version,e.GITHUB_SHA,buildID,e.WHALEISLE_CATALOG_PUBLIC_KEYS);
if(/^0\.0\.0(?:-|$)/.test(version)) throw Error('Release candidates require a non-development version');
const runnerTemp=fs.realpathSync(e.RUNNER_TEMP);
const materialRoot=path.join(runnerTemp,'mygo-release-materials');
const work=fs.mkdtempSync(path.join(runnerTemp,'mygo-candidate-'));
const materials=path.join(work,'materials'), out=path.join(runnerTemp,'mygo-candidate-output');
const read=file=>JSON.parse(fs.readFileSync(file,'utf8').replace(/^\uFEFF/,''));
const write=(file,value)=>fs.writeFileSync(file,JSON.stringify(value,null,2)+'\n',{flag:'wx'});
function run(program,args,options={}) {
  const r=spawnSync(program,args,{windowsHide:true,stdio:'inherit',...options});
  if(r.error||r.status!==0) throw Error(program+' failed (status '+r.status+')',{cause:r.error});
  return r.stdout;
}
function text(program,args){return run(program,args,{encoding:'utf8',stdio:['ignore','pipe','inherit']}).trim();}
function checkSource() {
  if(text('git',['rev-parse','HEAD'])!==e.GITHUB_SHA||text('git',['status','--porcelain','--untracked-files=normal'])) {
    throw Error('Build must use the clean checkout of the selected source revision');
  }
}

try {
  checkSource();
  fs.mkdirSync(materials);
  fs.mkdirSync(out);
  const materialStamp=read(path.join(materialRoot,'source-run.json'));
  const materialManifest=read(path.join(materialRoot,'materials.json'));
  const tar=path.join(materialRoot,'materials.tar');
  if(materialStamp.sourceCommit!==e.GITHUB_SHA||materialManifest.sourceCommit!==e.GITHUB_SHA||materialManifest.target!==target||
      !/^[a-f0-9]{64}$/.test(materialManifest.sha256 ?? '')||await digest(tar)!==materialManifest.sha256) {
    throw Error('Trusted candidate materials do not match the current source, platform and archive');
  }
  // The archive is from the explicitly allowlisted materials workflow and is
  // unpacked only in this fresh candidate workspace. Zip artifacts must not
  // be used to flatten the original vendor tree and its relative links.
  await extractTar(tar, materials);
  const runtime=path.join(materials,'runtime');
  // Mac carries the signing handoff identity in the executable. Do not salt
  // independently reproducible Windows installer bytes with a CI run ID.
  const buildEnv={...e,CGO_ENABLED:'0',GOARCH:arch,GOOS:os==='win32'?'windows':'darwin',
    WHALEISLE_CANDIDATE_BUILD_ID:os==='darwin'?buildID:''};
  if(os==='win32') {
    const previous=path.join(materials,'previous.exe'), previousVersion=e.PREVIOUS_VERSION, previousSHA256=e.PREVIOUS_SHA256;
    const priorParts=/^(\d{1,5})\.(\d{1,5})\.(\d{1,5})$/.exec(previousVersion??'');
    const nextParts=/^(\d{1,5})\.(\d{1,5})\.(\d{1,5})(?:[-+]|$)/.exec(version);
    const difference=priorParts&&nextParts&&priorParts.slice(1).map((v,i)=>Number(v)-Number(nextParts[i+1])).find(n=>n!==0);
    if(!(difference<0)||!/^[a-f0-9]{64}$/.test(previousSHA256??'')||await digest(previous)!==previousSHA256) {
      throw Error('Configure and provide the independently verified, strictly older MyGo Windows release');
    }
    const stageOutput=path.join(work,'assembly'), installer=path.join(stageOutput,'WhaleIsle-MyGo-Setup-'+version+'.exe');
    const ps=['-NoProfile','-NonInteractive','-File'];
    const officeSource=path.join(runtime,'primary-runtime'), officeDigest=e.WHALEISLE_OFFICE_RUNTIME_TREE_SHA256;
    let hasOffice;
    try { fs.lstatSync(officeSource); hasOffice=true; } catch (err) { if(err.code!=='ENOENT')throw err; }
    if (Boolean(hasOffice)!==Boolean(officeDigest)) throw Error('Windows Office materials require both the payload and an independently configured digest');
    if (officeDigest&&!/^[a-f0-9]{64}$/.test(officeDigest)) throw Error('Invalid independently configured Office carrier digest');
    const office=hasOffice ? ['-OfficeRuntimeRoot',officeSource,'-OfficeRuntimeTreeSHA256',officeDigest] : [];
    run('pwsh',[...ps,'scripts/package.ps1','-OutputRoot',stageOutput,'-RuntimeRoot',runtime,...office],{
      env:{...buildEnv,WHALEISLE_VERSION:version,WHALEISLE_TERMINAL_LIBRARY:path.join(materials,'ghostty-vt.dll'),
        WHALEISLE_PACKAGE_SKIP_RUNTIME:'',WHALEISLE_VENDOR:'',WHALEISLE_NODE_DIR:path.join(runtime,'node'),
        WHALEISLE_SIGNING_SCRIPT:'',WHALEISLE_UPDATE_PUBLISHER:'',WHALEISLE_UPDATE_REQUIRE_SIGNATURE:''}
    });
    const stage=path.join(stageOutput,'whaleisle');
    probeCompiledCatalogTrust(path.join(stage,'whaleisle.exe'),trust);
    run(process.execPath,['scripts/native-artifact-acceptance.mjs','prepare-windows-identity',stage,installer,arch,version,path.join(out,'stage-identity.json')]);
    const manifest=read(installer+'.build-manifest.json'), sha256=await digest(installer);
    if(manifest.sourceCommit!==trust.sourceCommit||manifest.installerSHA256!==sha256||manifest.version!==version||manifest.arch!==arch||
        manifest.nsis!=='v3.13'||manifest.catalogPublicKeys!==e.WHALEISLE_CATALOG_PUBLIC_KEYS) throw Error('Windows candidate manifest does not match this build');

    // Preserve the existing pinned runtime compatibility gate, once on the
    // exact materials used to make the installer, instead of on an install job.
    const legacy=path.join(materials,'session-rc2');
    const backgroundVendor=path.join(materials,'background-vendor');
    const visual=path.join(legacy,'vendor','deepseek-harness','packages','client','ui-visual-replies','lib','index.js');
    if(!fs.statSync(legacy).isDirectory()||!fs.statSync(backgroundVendor).isDirectory()||!fs.statSync(visual).isFile()) throw Error('Pinned Windows runtime compatibility fixtures are missing');
    run(process.execPath,['--experimental-vm-modules','--test','scripts/windows-background-runtime.test.mjs','scripts/session-runtime.test.mjs'],{
      env:{...e,WHALEISLE_BACKGROUND_VENDOR_FIXTURE:backgroundVendor,WHALEISLE_SESSION_RUNTIME_STAGED_FIXTURE:legacy,
        WHALEISLE_SESSION_RUNTIME_VISUAL_FIXTURE:visual}
    });
    fs.copyFileSync(installer,path.join(out,'candidate.exe'),fs.constants.COPYFILE_EXCL);
    fs.copyFileSync(previous,path.join(out,'previous.exe'),fs.constants.COPYFILE_EXCL);
    fs.copyFileSync(installer+'.build-manifest.json',path.join(out,'build-manifest.json'),fs.constants.COPYFILE_EXCL);
    write(path.join(out,'inputs.json'),{version,sha256,previousVersion,previousSHA256,sourceCommit:trust.sourceCommit,candidateBuildID:buildID});
    // Keep the exact verified stage for catalog preparation without making
    // either install job download or reconstruct the entire dependency tree.
    const stageArchive=path.join(out,'stage.tar');
    await packTar(stageOutput, stageArchive, {entries: ['whaleisle']});
    write(path.join(out,'stage-archive.json'),{sourceCommit:trust.sourceCommit,candidateBuildID:buildID,sha256:await digest(stageArchive)});
  } else {
    const exe=path.join(work,'whaleisle'), stage=path.join(work,'assembly'), config=path.join(work,'mac-config.json');
    run('pwsh',['-NoProfile','-NonInteractive','-File','scripts/build-release.ps1','-Package','cmd/whaleisle','-Output',exe,'-Version',version],{env:buildEnv});
    const beforeSigning=probeCompiledCatalogTrust(exe,trust);
    write(config,{version,arch,shell:exe,output:stage,runtimeIncluded:true,terminalLibrary:path.join(materials,'libghostty-vt.dylib'),
      vendor:path.join(runtime,'vendor'),nodeDir:path.join(runtime,'node'),previewHelperBundle:path.join(materials,'preview-helper.app')});
    run(process.execPath,['scripts/package-macos.mjs','stage',config]);
    const app=path.join(stage,'Whale Isle MyGo.app');
    const stagedTrust=probeCompiledCatalogTrust(path.join(app,'Contents','MacOS','whaleisle'),beforeSigning);
    run('/usr/bin/ditto',['-c','-k','--sequesterRsrc','--keepParent',app,path.join(out,'app.zip')]);
    write(path.join(out,'pre-sign.json'),stagedTrust);
  }
  checkSource();
  console.log('Candidate artifacts prepared for controlled acceptance; nothing was installed, signed or published.');
} finally {
  if (!fs.lstatSync(work).isDirectory() || path.dirname(fs.realpathSync(work))!==runnerTemp || !path.basename(work).startsWith('mygo-candidate-')) {
    throw Error('Refusing to clean a workspace outside this candidate build');
  }
  fs.rmSync(work,{recursive:true,force:true});
}
