// Describe already built/signed artifacts. This command does not build, publish,
// upload, install, activate a candidate or run a target executable.
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import {catalogTrustFingerprint,compareCompiledCatalogTrust,expectedCatalogTrust,expectedWindowsCatalogTrust,verifyMacOSAcceptance,verifyWindowsAcceptance,verifyCatalogSignature} from './native-artifact-acceptance.mjs';
import {fileURLToPath} from 'node:url';
import {compareUnsignedBuilds} from './release-reproducibility.mjs';
import {verifyRuntime as verifyHost} from './current-host.mjs';
import {sessionRuntimeForCommit, sourceBuildForCommit} from './host-provenance.mjs';

const application = 'whaleisle-mygo';
const tagPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const maxInstallerBytes = 8 * 2**30;
const blockBytes = 4 * 2**20;
async function hash(file) {
  const digest = crypto.createHash('sha256');
  for await (const chunk of fs.createReadStream(file)) digest.update(chunk);
  return digest.digest('hex');
}
function regular(file) {
  const st = fs.lstatSync(file);
  if (!st.isFile() || st.isSymbolicLink()) throw Error('Expected regular artifact: ' + file);
  return st;
}
function peMachine(file) {
  regular(file);
  const fd = fs.openSync(file, 'r');
  try {
    const dos = Buffer.alloc(64);
    if (fs.readSync(fd, dos, 0, 64, 0) !== 64 || dos.toString('ascii', 0, 2) !== 'MZ') throw Error('Missing Windows executable header');
    const pe = Buffer.alloc(6);
    if (fs.readSync(fd, pe, 0, 6, dos.readUInt32LE(60)) !== 6 || pe.readUInt32LE(0) !== 0x4550) throw Error('Invalid PE header');
    return pe.readUInt16LE(4);
  } finally { fs.closeSync(fd); }
}
function fullID(release) {
  return [release.tag, release.platform, release.arch, 'full', release.runtimeIncluded ? 'runtime' : 'desktop'].join('/');
}
function packageID(release) {
  if (release.packageKind === 'delta') return fullID(release).replace('/full/', '/delta/') + '/' + release.delta.baseVersion + '/' + release.delta.baseSHA256.toLowerCase();
  return fullID(release);
}
function assetURL(raw, name, tag) {
  const base = new URL(raw);
  if (base.protocol !== 'https:' || base.username || base.password || base.search || base.hash || !base.pathname.endsWith('/')) throw Error('HTTPS release-directory baseURL is required');
  if (base.hostname === 'github.com' && base.pathname !== '/ChisaAlter/WhaleIsle-MyGo/releases/download/'+tag+'/') throw Error('GitHub URL must name the exact native repository/tag');
  return new URL(encodeURIComponent(name), base).href;
}
function downloadURLs(config, installer, tag) {
  const route = config.route || 'github';
  if (!['github', 'cnb'].includes(route)) throw Error('Release route must be github or cnb');
  const urls = {[route]: assetURL(config.baseURL, path.basename(installer), tag)};
  for (const [mirror, base] of Object.entries(config.mirrorBaseURLs || {})) {
    if (!['github', 'cnb'].includes(mirror)) throw Error('Mirror route must be github or cnb');
    urls[mirror] = assetURL(base, path.basename(installer), tag);
  }
  return {url: urls[route], downloadURLs: urls};
}
export function assertWindowsCatalogHost(host, arch) {
  const sourcePin = sourceBuildForCommit(host.sourceCommit);
  const sessionPin = sessionRuntimeForCommit(host.sourceCommit);
  const guarded =
    sourcePin !== undefined &&
      sourcePin.platforms.includes('windows') &&
      host.safetyPatch?.id === sourcePin.readinessGuard &&
      host.safetyPatch?.patchSHA256 === sourcePin.readinessPatchSHA256 &&
      host.safetyPatch?.sourceSHA256 === sourcePin.readinessSourceSHA256 ||
    sessionPin !== undefined &&
      sessionPin.platforms.includes('windows') &&
      host.buildProfile === sessionPin.buildProfile &&
      host.safetyPatch?.id === sessionPin.readinessGuard &&
      host.safetyPatch?.baseSHA256 === sessionPin.safety.baseSHA256 &&
      host.safetyPatch?.patchSHA256 === sessionPin.safety.patchSHA256 &&
      host.safetyPatch?.outputSHA256 === sessionPin.safety.outputSHA256;
  if (!guarded || host.platform !== 'win32' || host.arch !== (arch === 'amd64' ? 'x64' : 'arm64')) {
    throw Error('Host is not the native MyGo-compatible runtime');
  }
}
async function inspectWindows(stage, installer, arch) {
  const expectedMachine = arch === 'amd64' ? 0x8664 : 0xaa64;
  if (peMachine(path.join(stage, 'whaleisle.exe')) !== expectedMachine) throw Error('MyGo executable target mismatch');
  // NSIS may use a 32-bit loader for a 64-bit payload.
  peMachine(installer);
  const runtimeIncluded = fs.existsSync(path.join(stage, '.runtime-staged'));
  if (!runtimeIncluded) return {runtimeIncluded};
  if (fs.readFileSync(path.join(stage, '.runtime-staged'), 'utf8').trim() !== '1') throw Error('Invalid runtime staging marker');
  const vendor = path.join(stage, 'runtime/vendor');
  const host = await verifyHost(vendor);
  assertWindowsCatalogHost(host, arch);
  if (peMachine(path.join(stage, 'runtime/node/node.exe')) !== expectedMachine) throw Error('Bundled Node target mismatch');
  return {runtimeIncluded, hostSourceCommit: host.sourceCommit, hostReadinessGuard: host.safetyPatch.id};
}

// Native deltas reuse exact byte ranges of a cached, signed base installer. The
// changed bytes live in the same final installer asset and are requested with
// HTTP Range; no fictitious binary patch is published or executed.
async function rangeDelta(installer, baseInstaller, release, base) {
  const oldStat = regular(baseInstaller);
  if (oldStat.size !== base.size || await hash(baseInstaller) !== base.sha256.toLowerCase()) throw Error('Delta base does not match its previous catalog SHA-256/size');
  const next = fs.openSync(installer, 'r'), old = fs.openSync(baseInstaller, 'r');
  const blocks = [];
  let downloadSize = 0, reused = 0;
  try {
    for (let offset = 0; offset < release.size; offset += blockBytes) {
      const size = Math.min(blockBytes, release.size - offset);
      const bytes = Buffer.alloc(size);
      if (fs.readSync(next, bytes, 0, size, offset) !== size) throw Error('Installer changed while generating native block map');
      const sha256 = crypto.createHash('sha256').update(bytes).digest('hex');
      blocks.push({offset, size, sha256});
      const previous = Buffer.alloc(size);
      if (offset + size <= oldStat.size && fs.readSync(old, previous, 0, size, offset) === size && crypto.createHash('sha256').update(previous).digest('hex') === sha256) reused += size;
      else downloadSize += size;
    }
  } finally { fs.closeSync(next); fs.closeSync(old); }
  if (!reused || downloadSize >= release.size) return null;
  const delta = {algorithm: 'sha256-range-v1', basePackageID: fullID(base), baseVersion: base.version,
    baseSHA256: base.sha256.toLowerCase(), baseSize: base.size, fullPackageID: release.packageID,
    downloadSize, blockMap: {fileSize: release.size, blocks}};
  const entry = {...release, packageKind: 'delta', delta};
  entry.packageID = packageID(entry);
  return entry;
}

export async function buildCatalog(config) {
  const catalogTrustSHA256 = catalogTrustFingerprint(config.catalogPublicKeys);
  const version = String(config.version || '');
  const tag = String(config.tag || 'v' + version);
  if (!version.trim() || version.trim() !== version || !tagPattern.test(tag) || ![version, 'v'+version, 'mygo-v'+version].includes(tag)) throw Error('Exact version and matching release tag are required');
  let previous = [];
  if (config.previous) {
    const oldBytes = fs.readFileSync(config.previous);
    if(!config.previousPublicKeys) throw Error('Migrating or retaining a previous catalog requires the configured signing public keys');
    verifyCatalogSignature(oldBytes, fs.readFileSync(config.previous+'.sig','ascii'), config.previousPublicKeys);
    const old = JSON.parse(oldBytes.toString('utf8'));
    if (![1, 2].includes(old.schemaVersion) || old.application !== application || !Array.isArray(old.releases)) throw Error('Previous file is not a native catalog');
    previous = old.releases.map(r => ({...r, packageKind: r.packageKind || 'full', packageID: packageID(r)}));
  }
  const emitted = [];
  // packages permits desktop-only and runtime installers at the same tag.
  for (const item of config.packages || [config]) {
    const spec = {...config, ...item};
    const platform = spec.platform || 'windows', arch = spec.arch || 'amd64';
    if (!['amd64', 'arm64'].includes(arch) || !['windows', 'darwin'].includes(platform)) throw Error('Unsupported native target');
    const stage = path.resolve(spec.stage), installer = path.resolve(spec.installer);
    const stat = regular(installer);
    const format = platform === 'darwin' ? 'dmg' : 'nsis';
    if (!installer.toLowerCase().endsWith(format === 'dmg' ? '.dmg' : '.exe') || stat.size < 1 || stat.size > maxInstallerBytes) throw Error('Invalid native installer size/type');
    let runtime, acceptedDigest;
    if (platform === 'darwin') {
      const {inspectMacOSApp, inspectDMG} = await import('./macos-native-artifacts.mjs');
      inspectDMG(installer);
      const app = await inspectMacOSApp(stage, arch);
      if (app.version !== version) throw Error('macOS application version does not match catalog');
      if (!spec.acceptance || !spec.preSignBuild || !/^[A-Z0-9]{10}$/.test(spec.expectedTeam || '')) throw Error('Final macOS DMG acceptance, pre-sign trust report and expected signing team are required');
      const e=JSON.parse(fs.readFileSync(spec.acceptance,'utf8'));
      acceptedDigest=await hash(installer);
      const mac=JSON.parse(fs.readFileSync(spec.preSignBuild,'utf8'));
      const trust=expectedCatalogTrust(version,mac.sourceCommit,mac.candidateBuildID,config.catalogPublicKeys);
      compareCompiledCatalogTrust(mac,trust);
      if (!app.runtimeIncluded) throw Error('A macOS release requires its verified Host runtime');
      verifyMacOSAcceptance(e,{schemaVersion:1,application,platform,arch,version,
        installerSHA256:acceptedDigest,desktopSHA256:await hash(path.join(stage,app.executable)),
        hostSourceCommit:app.hostSourceCommit,hostReadinessGuard:app.hostReadinessGuard,
        team:spec.expectedTeam,catalogTrustSHA256,sourceCommit:trust.sourceCommit,candidateBuildID:trust.candidateBuildID,
        previewSigned:true,windowShown:true});
      runtime = {runtimeIncluded: app.runtimeIncluded, ...(app.runtimeIncluded ? {hostSourceCommit: app.hostSourceCommit, hostReadinessGuard: app.hostReadinessGuard} : {})};
    } else {
      runtime = await inspectWindows(stage, installer, arch);
      if (!runtime.runtimeIncluded) throw Error('A Windows release requires its verified Host runtime');
      const b = JSON.parse(fs.readFileSync(spec.buildManifest || installer+'.build-manifest.json','utf8'));
      const trust=expectedWindowsCatalogTrust(version,b.sourceCommit,config.catalogPublicKeys);
      acceptedDigest = await verifyWindowsAcceptance(spec.acceptance, stage, installer, arch, version, trust);
      if(b.schemaVersion!==1||b.application!==application||b.platform!==platform||b.version!==version||b.arch!==arch||
         b.installerSHA256!==acceptedDigest||b.desktopSHA256!==await hash(path.join(stage,'whaleisle.exe'))||!/^go version go/.test(b.go)||
         b.nsis!=='v3.13'||!/^[a-f0-9]{40,64}$/.test(b.sourceCommit)||!/^[a-f0-9]{64}$/.test(b.goSumSHA256)) throw Error('Final installer differs from the production build manifest');
      if(catalogTrustFingerprint(b.catalogPublicKeys)!==catalogTrustSHA256) throw Error('Windows build trust does not match the release catalog keyring');
      if(!spec.reproBuildManifest)throw Error('An independent unsigned reproducibility manifest is required');
      compareUnsignedBuilds(b,JSON.parse(fs.readFileSync(spec.reproBuildManifest,'utf8')));
    }
    const publishedAt = spec.publishedAt ? String(spec.publishedAt) : new Date().toISOString();
    if (!/^\d{4}-\d{2}-\d{2}T/.test(publishedAt) || !Number.isFinite(Date.parse(publishedAt))) throw Error('publishedAt must be an ISO release timestamp');
    const release = {version, tag, ...downloadURLs(spec, installer, tag), sha256: acceptedDigest || await hash(installer), size: stat.size,
      publishedAt, notes: String(spec.notes || ''), notesZH: String(spec.notesZH || ''), notesEN: String(spec.notesEN || ''),
      platform, arch, format, prerelease: spec.prerelease === true, ...runtime, packageKind: 'full'};
    release.packageID = fullID(release);
    emitted.push(release);
    for (const input of spec.deltaBases || []) {
      if (platform !== 'windows') throw Error('Native range deltas currently support Windows NSIS only');
      const base = previous.find(r => r.packageID === input.packageID && r.packageKind === 'full');
      if (!base || base.platform !== platform || base.arch !== arch || base.runtimeIncluded !== release.runtimeIncluded || base.version === version) throw Error('Delta base must identify a previous full package with the same target/runtime variant');
      const delta = await rangeDelta(installer, path.resolve(input.installer), release, base);
      if (delta) emitted.push(delta);
    }
  }
  const ids = new Set();
  for (const release of emitted) {
    if (ids.has(release.packageID)) throw Error('Duplicate native package identity: ' + release.packageID);
    ids.add(release.packageID);
  }
  // Replacing one variant replaces its old range recipes, but keeps the other
  // runtime variant and architectures at this tag.
  const replaced = new Set(emitted.filter(r => r.packageKind === 'full').map(fullID));
  const releases = [...emitted, ...previous.filter(r => !replaced.has(fullID(r)))];
  if (releases.length > 500) throw Error('Catalog exceeds 500 releases');
  const catalog = {schemaVersion: 2, application, catalogTrustSHA256, releases};
  if (Buffer.byteLength(JSON.stringify(catalog, null, 2)+'\n') > 2**21) throw Error('Catalog exceeds client 2 MiB limit; retain fewer historical delta recipes');
  return catalog;
}
if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const config = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
    if (!config.output) throw Error('config.output is required');
    const catalog = await buildCatalog(config);
    const output = config.output+'.unsigned';
    fs.writeFileSync(output, JSON.stringify(catalog, null, 2)+'\n', {flag:'wx'});
    console.log('Unsigned candidate only; obtain a detached signature before preparing distribution: ' + output);
  } catch (error) { console.error(error.message); process.exitCode = 1; }
}
