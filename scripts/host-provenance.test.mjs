import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {
  defaultSourceCommit,
  dshProjectArtifacts,
  dshProjectForVersion,
  dshProjectPins,
  provenance,
  resolveProvenanceSource,
  sessionRuntimePins,
  sourceBuildForCommit,
  sourceBuildGuard,
  supportedSourceCommits,
  validateProvenance,
  verifyDshProject,
} from './host-provenance.mjs';
import {
  artifacts as currentHostArtifacts,
  assertPinnedSourceBuild,
  commit as currentCommit,
  finalize as finalizeCurrentHost,
  supportedCommits as currentSupportedCommits,
  verify as verifyCurrentHost,
  verifyRuntime as verifyCurrentHostRuntime,
} from './current-host.mjs';
import {verifyStagedSessionRuntime} from './session-runtime.mjs';
import {
  baseSHA256 as sourceBaseSHA256,
  guardID as sourceGuardID,
  indexPath as sourceIndexPath,
  marker as sourceMarker,
  patchSHA256 as sourceBuildPatchSHA256,
  toolsPath as sourceToolsPath,
  verifyOfficialHostArtifacts,
} from './current-host-readiness.mjs';
import {assertMacOSHost, hostReadinessGuard, hostSourceCommit, inspectMacOSRuntime} from './macos-native-artifacts.mjs';
import {assertWindowsCatalogHost, buildCatalog} from './native-release-catalog.mjs';
import {guardID, patchSHA256, readinessProfile} from './session-runtime-readiness.mjs';
import {assertDestinationSpace, packageCandidate} from './package-offline-candidate.mjs';
import {prepare as prepareOfflineWindows} from './offline-windows-runtime.mjs';
import {verifyCandidateHostBeforeProbe} from './activate-offline-candidate.mjs';
import {verifyCandidateIntegrity} from './restore-offline-links.mjs';

test('host-provenance.mjs stays in exact sync with host-provenance.json and Readiness patch SHA', () => {
  assert.equal(currentCommit, defaultSourceCommit);
  assert.deepEqual(currentSupportedCommits, supportedSourceCommits);
  assert.equal(hostSourceCommit, defaultSourceCommit);
  assert.equal(hostReadinessGuard, sourceBuildGuard);
  assert.equal(guardID, provenance.readinessGuards.sessionRuntime);

  for (const src of provenance.sourceBuilds) {
    assert.equal(src.readinessPatchSHA256, sourceBuildPatchSHA256, `${src.id} readinessPatchSHA256 drifted`);
    const pin = sourceBuildForCommit(src.commit);
    assert.ok(pin, `${src.commit} missing from sourceBuildForCommit`);
    assert.equal(pin.readinessGuard, src.readinessGuard);
    assert.equal(pin.readinessPatchSHA256, src.readinessPatchSHA256);
    assert.equal(pin.readinessSourceSHA256, src.readinessSourceSHA256);
    assert.deepEqual(pin.platforms, src.platforms);
    assert.deepEqual(
      assertPinnedSourceBuild(src.commit, {
        id: src.readinessGuard,
        patchSHA256: src.readinessPatchSHA256,
        sourceSHA256: src.readinessSourceSHA256,
      }),
      pin,
    );
  }
  assert.throws(
    () =>
      assertPinnedSourceBuild(defaultSourceCommit, {
        id: sourceBuildGuard,
        patchSHA256: '0'.repeat(64),
        sourceSHA256: provenance.sourceBuilds[0].readinessSourceSHA256,
      }),
    /visual readiness safety patch/,
  );
  assert.throws(
    () =>
      assertPinnedSourceBuild(defaultSourceCommit, {
        id: sourceBuildGuard,
        patchSHA256: provenance.sourceBuilds[0].readinessPatchSHA256,
        sourceSHA256: '0'.repeat(64),
      }),
    /visual readiness safety patch/,
  );
  assert.throws(
    () =>
      assertPinnedSourceBuild('0'.repeat(40), {
        id: sourceBuildGuard,
        patchSHA256: provenance.sourceBuilds[0].readinessPatchSHA256,
        sourceSHA256: provenance.sourceBuilds[0].readinessSourceSHA256,
      }),
    /Unsupported current Host build provenance/,
  );

  assert.equal(sessionRuntimePins.length, provenance.sessionRuntimes.length);
  for (const rt of provenance.sessionRuntimes) {
    assert.equal(rt.safety.patchSHA256, patchSHA256, `${rt.version} patchSHA256 drifted`);
    const profile = readinessProfile(rt.version);
    assert.deepEqual(profile, rt.safety, `${rt.version} readinessProfile drifted`);
  }
});

test('package-offline-candidate stages candidate-tools and host-provenance.json cleanly', async () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-pkg-'));
  try {
    const source = path.join(work, 'source');
    const destination = path.join(work, 'candidate');
    const terminalDir = path.join(work, 'terminal');
    fs.mkdirSync(path.join(source, 'host'), {recursive: true});
    fs.mkdirSync(path.join(source, 'node'), {recursive: true});
    fs.mkdirSync(terminalDir, {recursive: true});
    const sha256 = data => crypto.createHash('sha256').update(data).digest('hex');
    fs.writeFileSync(path.join(source, 'host', 'index.js'), '// host stub\n');
    fs.writeFileSync(path.join(source, 'node', 'node.exe'), 'node stub');
    fs.writeFileSync(
      path.join(source, 'offline-preparation.json'),
      JSON.stringify({
        status: 'prepared',
        runtime_verified: false,
        files: {'host/index.js': sha256('// host stub\n'), 'node/node.exe': sha256('node stub')},
        links: {},
        sourceBuilds: {},
        inputs: {},
        assets: {},
      }),
    );

    const exePath = path.join(work, 'whaleisle.exe');
    const exeBytes = Buffer.from('exe stub');
    fs.writeFileSync(exePath, exeBytes);
    const dllBytes = Buffer.from('dll stub');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll'), dllBytes);
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll.LICENSE'), 'MIT');
    fs.writeFileSync(path.join(terminalDir, 'terminal-runtime.json'), '{}');

    const configPath = path.join(work, 'candidate-config.json');
    fs.writeFileSync(
      configPath,
      JSON.stringify({
        source,
        destination,
        exe: exePath,
        exeSHA256: sha256(exeBytes),
        terminalDir,
        terminalSHA256: sha256(dllBytes),
      }),
    );

    const packaged = packageCandidate(configPath);
    assert.equal(packaged.destination, destination);
    assert.match(
      fs.readFileSync(path.join(destination, 'PREPARE-LINKS.cmd'), 'utf8'),
      /candidate-tools\\restore-offline-links\.mjs/,
    );
    const candidateStatus = JSON.parse(fs.readFileSync(path.join(destination, 'candidate-status.json'), 'utf8'));
    assert.match(candidateStatus.linksManifestSHA256, /^[0-9a-f]{64}$/);
    assert.equal(candidateStatus.runtimeFiles['runtime/vendor/index.js'], sha256('// host stub\n'));
    assert.equal(candidateStatus.runtimeFiles['runtime/node/node.exe'], sha256('node stub'));
    const toolsDir = path.join(destination, 'candidate-tools');

    const provMod = await import(pathToFileURL(path.join(toolsDir, 'host-provenance.mjs')).href);
    assert.equal(provMod.defaultSourceCommit, defaultSourceCommit);
    assert.deepEqual(provMod.supportedSourceCommits, supportedSourceCommits);
    assert.equal(provMod.installedProfileForCommit(provenance.sessionRuntimes[0].commit), provenance.sessionRuntimes[0].buildProfile);

    const currentHostMod = await import(pathToFileURL(path.join(toolsDir, 'current-host.mjs')).href);
    assert.equal(typeof currentHostMod.verify, 'function');
    const activateMod = await import(pathToFileURL(path.join(toolsDir, 'activate-offline-candidate.mjs')).href);
    assert.equal(typeof activateMod.activate, 'function');
  } finally {
    fs.rmSync(work, {recursive: true, force: true});
  }
});

test('scripts retain no orphaned hand-synced host pin literals outside host-provenance', () => {
  const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  const nativeCatalog = fs.readFileSync(path.join(repoRoot, 'scripts', 'native-release-catalog.mjs'), 'utf8');
  assert.doesNotMatch(nativeCatalog, /687f282e8625c6b8d11ff58211a90524be2e4317|9c2670d3bce5275e0d1610272958121af87787bb/);
  const offlineWin = fs.readFileSync(path.join(repoRoot, 'scripts', 'offline-windows-runtime.mjs'), 'utf8');
  assert.doesNotMatch(offlineWin, /90465b67ec16765631d54c195af19d9ff3c3a770|e9f584be6d3b491ce777bb6823f30bc2bbc6f195/);
  const macArtifacts = fs.readFileSync(path.join(repoRoot, 'scripts', 'macos-native-artifacts.mjs'), 'utf8');
  assert.doesNotMatch(macArtifacts, /90465b67ec16765631d54c195af19d9ff3c3a770/);
  for (const psFile of ['build-current-host.ps1', 'build-harness.ps1']) {
    const content = fs.readFileSync(path.join(repoRoot, 'scripts', psFile), 'utf8');
    assert.doesNotMatch(content, /90465b67ec16765631d54c195af19d9ff3c3a770|e9f584be6d3b491ce777bb6823f30bc2bbc6f195/);
  }
  const buildCurrentHostPS1 = fs.readFileSync(path.join(repoRoot, 'scripts', 'build-current-host.ps1'), 'utf8');
  const finalizePos = buildCurrentHostPS1.indexOf('& node $Helper finalize $WorkRoot');
  const verifyPos = buildCurrentHostPS1.indexOf('& node $Helper verify $WorkRoot');
  const buildOnlyPos = buildCurrentHostPS1.indexOf('if (-not $BuildOnly)');
  assert.ok(finalizePos >= 0 && verifyPos > finalizePos && buildOnlyPos > verifyPos);
});

test('catalog and macOS runtime producers reject source patch SHA drift against host-provenance.json', async () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-drift-'));
  const origPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
  const origArch = Object.getOwnPropertyDescriptor(process, 'arch');
  const digest = data => crypto.createHash('sha256').update(data).digest('hex');
  try {
    const stage = path.join(work, 'stage');
    const runtime = path.join(stage, 'runtime');
    const vendor = path.join(runtime, 'vendor');
    const write = (rel, data) => {
      const file = path.join(vendor, rel);
      fs.mkdirSync(path.dirname(file), {recursive: true});
      fs.writeFileSync(file, data);
    };
    const hashes = {};
    for (const rel of currentHostArtifacts) {
      const data = rel === sourceIndexPath ? `${sourceMarker} /desktop/html-preview/status` : 'inert';
      write(rel, data);
      hashes[rel] = digest(data);
    }
    const driftedTools = 'drifted tools source';
    write(sourceToolsPath, driftedTools);
    const safetyPatch = {
      id: sourceGuardID,
      baseSHA256: sourceBaseSHA256,
      patchSHA256: sourceBuildPatchSHA256,
      sourceSHA256: digest(driftedTools),
    };
    write('visual-readiness-patch.json', JSON.stringify(safetyPatch));
    const manifest = {
      schemaVersion: 1,
      sourceCommit: defaultSourceCommit,
      buildProfile: 'official',
      platform: 'win32',
      arch: 'x64',
      safetyPatch,
      artifacts: hashes,
    };
    const pe = Buffer.alloc(128);
    pe.write('MZ');
    pe.writeUInt32LE(64, 60);
    pe.writeUInt32LE(0x4550, 64);
    pe.writeUInt16LE(0x8664, 68);
    fs.mkdirSync(stage, {recursive: true});
    fs.writeFileSync(path.join(stage, 'whaleisle.exe'), pe);
    fs.writeFileSync(path.join(stage, '.runtime-staged'), '1');
    const installer = path.join(work, 'setup.exe');
    fs.writeFileSync(installer, pe);
    const config = {
      version: '1.2.3',
      stage,
      installer,
      baseURL: 'https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/download/v1.2.3/',
      // Fixed test-only public bytes; buildCatalog verifies runtime provenance after keyring parsing.
      catalogPublicKeys: Buffer.alloc(32, 7).toString('base64'),
    };

    Object.defineProperty(process, 'platform', {value: 'win32', configurable: true});
    Object.defineProperty(process, 'arch', {value: 'x64', configurable: true});
    write('deepseek-harness/pnpm-lock.yaml', 'fixture-lock');
    write(
      'source-selection.json',
      JSON.stringify({
        sourceCommit: defaultSourceCommit,
        sourcePath: 'fixture',
        packageManager: 'pnpm@11.8.0',
        lockSHA256: digest('fixture-lock'),
      }),
    );
    assert.throws(() => finalizeCurrentHost(vendor), /visual readiness safety patch/);
    assert.equal(fs.existsSync(path.join(vendor, 'current-host-build.json')), false);

    // Linux source-build staging must enforce the same registry SHA tuple while remaining callable on Linux.
    Object.defineProperty(process, 'platform', {value: 'linux', configurable: true});
    assert.throws(() => finalizeCurrentHost(vendor), /visual readiness safety patch/);
    assert.equal(fs.existsSync(path.join(vendor, 'current-host-build.json')), false);

    Object.defineProperty(process, 'platform', {value: 'win32', configurable: true});
    write('current-host-build.json', JSON.stringify(manifest));
    await assert.rejects(() => buildCatalog(config), /visual readiness safety patch|not the native MyGo-compatible runtime/);

    Object.defineProperty(process, 'platform', {value: 'darwin', configurable: true});
    Object.defineProperty(process, 'arch', {value: 'x64', configurable: true});
    manifest.platform = 'darwin';
    write('current-host-build.json', JSON.stringify(manifest));
    await assert.rejects(() => inspectMacOSRuntime(runtime, 'amd64'), /visual readiness safety patch|native macOS package target/);
  } finally {
    Object.defineProperty(process, 'platform', origPlatform);
    Object.defineProperty(process, 'arch', origArch);
    fs.rmSync(work, {recursive: true, force: true});
  }
});

test('package-offline-candidate cleans sibling staging on copy failure and allows identical retry', () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-retry-'));
  try {
    const source = path.join(work, 'source');
    const destination = path.join(work, 'candidate');
    const terminalDir = path.join(work, 'terminal');
    fs.mkdirSync(path.join(source, 'host'), {recursive: true});
    fs.mkdirSync(path.join(source, 'node'), {recursive: true});
    fs.mkdirSync(terminalDir, {recursive: true});
    const sha256 = data => crypto.createHash('sha256').update(data).digest('hex');
    fs.writeFileSync(path.join(source, 'node', 'node.exe'), 'node stub');
    fs.writeFileSync(
      path.join(source, 'offline-preparation.json'),
      JSON.stringify({
        status: 'prepared',
        runtime_verified: false,
        files: {'host/missing.js': sha256('// host recovered\n'), 'node/node.exe': sha256('node stub')},
        links: {},
        sourceBuilds: {},
        inputs: {},
        assets: {},
      }),
    );

    const exePath = path.join(work, 'whaleisle.exe');
    const exeBytes = Buffer.from('exe stub');
    fs.writeFileSync(exePath, exeBytes);
    const dllBytes = Buffer.from('dll stub');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll'), dllBytes);
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll.LICENSE'), 'MIT');
    fs.writeFileSync(path.join(terminalDir, 'terminal-runtime.json'), '{}');

    const configPath = path.join(work, 'candidate-config.json');
    fs.writeFileSync(
      configPath,
      JSON.stringify({
        source,
        destination,
        exe: exePath,
        exeSHA256: sha256(exeBytes),
        terminalDir,
        terminalSHA256: sha256(dllBytes),
      }),
    );

    assert.throws(() => packageCandidate(configPath), /ENOENT|no such file/i);
    assert.equal(fs.existsSync(destination), false);
    const leftovers = fs.readdirSync(work).filter(name => name.startsWith('.candidate.staging-'));
    assert.deepEqual(leftovers, []);

    assert.throws(
      () =>
        packageCandidate(configPath, {
          rmSync() {
            throw new Error('EBUSY locked');
          },
        }),
      err =>
        /ENOENT|no such file/i.test(err.message) &&
        err.message.includes('.candidate.staging-') &&
        err.message.includes('EBUSY locked'),
    );
    const retainedOnCleanupErr = fs.readdirSync(work).filter(name => name.startsWith('.candidate.staging-'));
    assert.equal(retainedOnCleanupErr.length, 1);
    fs.rmSync(path.join(work, retainedOnCleanupErr[0]), {recursive: true, force: true});

    fs.writeFileSync(path.join(source, 'host', 'missing.js'), '// host recovered\n');
    assert.throws(
      () =>
        packageCandidate(configPath, {
          crossVolume: true,
          statfsSync: () => ({bsize: 4096, bavail: 10}),
        }),
      /Insufficient destination free space/,
    );
    assert.deepEqual(
      fs.readdirSync(work).filter(name => name.startsWith('.candidate.staging-')),
      [],
    );

    assert.throws(
      () =>
        assertDestinationSpace(source, 'C:\\work\\candidate', {files: {'host/missing.js': sha256('// host recovered\n')}, links: {}}, JSON.parse(fs.readFileSync(configPath, 'utf8')), {
          platform: 'win32',
          estimatedBytes: 2 * 1024 ** 3,
          statfsSync: () => ({bsize: 1024 ** 3, bavail: 40}),
        }),
      /requires .* plus .* reserve/,
    );
    assert.throws(
      () =>
        assertDestinationSpace(source, '\\\\?\\C:\\work\\candidate', {files: {'host/missing.js': sha256('// host recovered\n')}, links: {}}, JSON.parse(fs.readFileSync(configPath, 'utf8')), {
          platform: 'win32',
          estimatedBytes: 2 * 1024 ** 3,
          statfsSync: () => ({bsize: 1024 ** 3, bavail: 40}),
        }),
      /requires .* plus .* reserve/,
    );
    assert.throws(
      () =>
        assertDestinationSpace(source, 'D:\\junction\\candidate', {files: {'host/missing.js': sha256('// host recovered\n')}, links: {}}, JSON.parse(fs.readFileSync(configPath, 'utf8')), {
          platform: 'win32',
          estimatedBytes: 2 * 1024 ** 3,
          realpathSync: p => String(p).replace(/^D:\\junction/i, 'C:\\actual'),
          statfsSync: () => ({bsize: 1024 ** 3, bavail: 40}),
        }),
      /requires .* plus .* reserve/,
    );
    assertDestinationSpace(source, 'C:\\work\\candidate', {files: {'host/missing.js': sha256('// host recovered\n')}, links: {}}, JSON.parse(fs.readFileSync(configPath, 'utf8')), {
      platform: 'win32',
      estimatedBytes: 2 * 1024 ** 3,
      statfsSync: () => ({bsize: 1024 ** 3, bavail: 60}),
    });

    const packaged = packageCandidate(configPath);
    assert.equal(packaged.destination, destination);
    assert.equal(fs.existsSync(path.join(destination, 'candidate-status.json')), true);
  } finally {
    fs.rmSync(work, {recursive: true, force: true});
  }
});

test('package-offline-candidate rejects reserved Windows filenames and case collisions before staging', () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-winnames-'));
  const sha256 = data => crypto.createHash('sha256').update(data).digest('hex');
  try {
    const source = path.join(work, 'source');
    const destination = path.join(work, 'candidate');
    const terminalDir = path.join(work, 'terminal');
    fs.mkdirSync(path.join(source, 'host'), {recursive: true});
    fs.mkdirSync(path.join(source, 'node'), {recursive: true});
    fs.mkdirSync(terminalDir, {recursive: true});
    fs.writeFileSync(path.join(source, 'node', 'node.exe'), 'node stub');
    const exePath = path.join(work, 'whaleisle.exe');
    fs.writeFileSync(exePath, 'exe stub');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll'), 'dll stub');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll.LICENSE'), 'MIT');
    fs.writeFileSync(path.join(terminalDir, 'terminal-runtime.json'), '{}');

    const configPath = path.join(work, 'candidate-config.json');
    fs.writeFileSync(
      configPath,
      JSON.stringify({
        source,
        destination,
        exe: exePath,
        exeSHA256: sha256('exe stub'),
        terminalDir,
        terminalSHA256: sha256('dll stub'),
      }),
    );
    const writePrep = files =>
      fs.writeFileSync(
        path.join(source, 'offline-preparation.json'),
        JSON.stringify({status: 'prepared', runtime_verified: false, files, links: {}}),
      );

    for (const badPath of ['host/NUL.txt', 'host/trailing.', 'host/trailing ', 'host/con/index.js']) {
      writePrep({[badPath]: sha256('x'), 'node/node.exe': sha256('node stub')});
      assert.throws(() => packageCandidate(configPath), /Unsafe source manifest path/, badPath);
      assert.deepEqual(fs.readdirSync(work).filter(name => name.startsWith('.candidate.staging-')), []);
    }

    writePrep({
      'host/CaseFile.js': sha256('a'),
      'host/casefile.js': sha256('b'),
      'node/node.exe': sha256('node stub'),
    });
    assert.throws(() => packageCandidate(configPath), /Conflicting normalized candidate path/);
    assert.deepEqual(fs.readdirSync(work).filter(name => name.startsWith('.candidate.staging-')), []);
  } finally {
    fs.rmSync(work, {recursive: true, force: true});
  }
});

test('host-provenance registry resolution and validation enforce full Go parity and PS uniqueness', () => {
  const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  const buildCurrentHostPS1 = fs.readFileSync(path.join(repoRoot, 'scripts', 'build-current-host.ps1'), 'utf8');
  assert.match(buildCurrentHostPS1, /\$DefaultBuilds\.Count -ne 1/);

  const repoOnly = resolveProvenanceSource(url => String(url).includes('internal/hostprovenance'));
  assert.match(String(repoOnly), /internal\/hostprovenance\/host-provenance\.json$/);
  const siblingOnly = resolveProvenanceSource(url => !String(url).includes('internal/hostprovenance'));
  assert.match(String(siblingOnly), /\/host-provenance\.json$/);
  assert.throws(() => resolveProvenanceSource(() => true), /Ambiguous host provenance registry/);
  assert.throws(() => resolveProvenanceSource(() => false), /Missing host provenance registry/);

  const base = JSON.parse(JSON.stringify(provenance));
  assert.deepEqual(validateProvenance(base), base);

  const zeroDefaults = JSON.parse(JSON.stringify(provenance));
  for (const s of zeroDefaults.sourceBuilds) {
    delete s.default;
  }
  assert.throws(() => validateProvenance(zeroDefaults), /exactly one default source build, found 0/);

  const twoDefaults = JSON.parse(JSON.stringify(provenance));
  for (const s of twoDefaults.sourceBuilds) {
    s.default = true;
  }
  assert.throws(() => validateProvenance(twoDefaults), /exactly one default source build, found 2/);

  const dupCommit = JSON.parse(JSON.stringify(provenance));
  dupCommit.sourceBuilds[1].commit = dupCommit.sourceBuilds[0].commit;
  assert.throws(() => validateProvenance(dupCommit), /Duplicate sourceBuilds commit/);

  const dupProfile = JSON.parse(JSON.stringify(provenance));
  dupProfile.sessionRuntimes[1].buildProfile = dupProfile.sessionRuntimes[0].buildProfile;
  assert.throws(() => validateProvenance(dupProfile), /Duplicate sessionRuntimes buildProfile/);

  const dupRef = JSON.parse(JSON.stringify(provenance));
  dupRef.sessionRuntimes[1].ref = dupRef.sessionRuntimes[0].ref;
  assert.throws(() => validateProvenance(dupRef), /Duplicate sessionRuntimes ref/);

  const overlapCommit = JSON.parse(JSON.stringify(provenance));
  overlapCommit.sessionRuntimes[0].commit = overlapCommit.sourceBuilds[0].commit;
  assert.throws(() => validateProvenance(overlapCommit), /Commit overlaps sourceBuilds and sessionRuntimes/);

  const badHash = JSON.parse(JSON.stringify(provenance));
  badHash.sourceBuilds[0].readinessPatchSHA256 = 'not-sha256';
  assert.throws(() => validateProvenance(badHash), /readinessPatchSHA256/);

  const mismatchSafetyId = JSON.parse(JSON.stringify(provenance));
  mismatchSafetyId.sessionRuntimes[0].safety.id = 'wrong-guard';
  assert.throws(() => validateProvenance(mismatchSafetyId), /safety\.id/);

  assert.deepEqual(dshProjectArtifacts, [
    'package.json',
    'lib/index.js',
    'lib/service.js',
    'lib/presets.js',
    'lib/requirements.js',
    'lib/transport.js',
    'client/client.js',
  ]);
  assert.equal(dshProjectPins.length, provenance.dshProjects.length);
  for (const dp of provenance.dshProjects) {
    const resolved = dshProjectForVersion(dp.version);
    assert.deepEqual(resolved, {
      version: dp.version,
      platforms: dp.platforms,
      artifacts: dp.artifacts,
    });
    resolved.platforms.push('mutated');
    resolved.artifacts['package.json'] = 'mutated';
    assert.notEqual(dshProjectForVersion(dp.version).artifacts['package.json'], 'mutated');
  }
  assert.equal(dshProjectForVersion('0.0.0-unknown'), undefined);

  const missingProjects = JSON.parse(JSON.stringify(provenance));
  delete missingProjects.dshProjects;
  assert.throws(() => validateProvenance(missingProjects), /missing dshProjects/);

  const dupProjectVersion = JSON.parse(JSON.stringify(provenance));
  dupProjectVersion.dshProjects.push(JSON.parse(JSON.stringify(dupProjectVersion.dshProjects[0])));
  assert.throws(() => validateProvenance(dupProjectVersion), /Duplicate dshProjects version/);

  const missingProjectArtifact = JSON.parse(JSON.stringify(provenance));
  delete missingProjectArtifact.dshProjects[0].artifacts['lib/presets.js'];
  assert.throws(() => validateProvenance(missingProjectArtifact), /unexpected artifact count/);

  const badProjectDigest = JSON.parse(JSON.stringify(provenance));
  badProjectDigest.dshProjects[0].artifacts['lib/service.js'] = 'not-sha256';
  assert.throws(() => validateProvenance(badProjectDigest), /dshProjects\[0\]\.artifacts\[lib\/service\.js\]/);

  const emptyProjectPlatforms = JSON.parse(JSON.stringify(provenance));
  emptyProjectPlatforms.dshProjects[0].platforms = [];
  assert.throws(() => validateProvenance(emptyProjectPlatforms), /dshProjects\[0\]\.platforms/);
});

test('offline preparation, packaging, link restoration, and activation verify full runtime file integrity', () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-offline-gate-'));
  const digest = data => crypto.createHash('sha256').update(data).digest('hex');
  try {
    const sourceRoot = path.join(work, 'source');
    const hostDir = path.join(sourceRoot, 'host');
    const mobileDir = path.join(sourceRoot, 'mobile');
    const nodeDir = path.join(sourceRoot, 'node');
    const terminalDir = path.join(work, 'terminal');
    fs.mkdirSync(hostDir, {recursive: true});
    fs.mkdirSync(mobileDir, {recursive: true});
    fs.mkdirSync(nodeDir, {recursive: true});
    fs.mkdirSync(terminalDir, {recursive: true});
    fs.writeFileSync(path.join(mobileDir, 'node-build.json'), JSON.stringify({node: 'not-a-runtime', abi: '0'}));

    const pin = sourceBuildForCommit(defaultSourceCommit);
    const pinnedGuard = {
      id: sourceGuardID,
      baseSHA256: sourceBaseSHA256,
      patchSHA256: sourceBuildPatchSHA256,
      sourceSHA256: pin.readinessSourceSHA256,
    };
    const artifactHashes = {};
    const prepFiles = {};
    const writeHost = (rel, data) => {
      const target = path.join(hostDir, rel);
      fs.mkdirSync(path.dirname(target), {recursive: true});
      fs.writeFileSync(target, data);
      prepFiles[`host/${rel}`] = digest(data);
    };
    for (const rel of currentHostArtifacts) {
      const content = rel === sourceIndexPath ? `${sourceMarker} /desktop/html-preview/status` : 'inert';
      writeHost(rel, content);
      artifactHashes[rel] = digest(content);
    }
    const patchBytes = JSON.stringify(pinnedGuard);
    writeHost('visual-readiness-patch.json', patchBytes);
    writeHost(sourceToolsPath, 'drifted tools source');

    const configPath = path.join(work, 'prepare-config.json');
    fs.writeFileSync(
      configPath,
      JSON.stringify({
        targetPlatform: 'win32',
        targetArch: 'x64',
        inputs: {host: hostDir, mobile: mobileDir},
        destination: path.join(work, 'prepared'),
      }),
    );
    const writeHostManifest = override =>
      fs.writeFileSync(
        path.join(hostDir, 'current-host-build.json'),
        JSON.stringify({
          schemaVersion: 1,
          buildProfile: 'official',
          sourceCommit: pin.commit,
          safetyPatch: pinnedGuard,
          artifacts: artifactHashes,
          ...override,
        }),
      );

    writeHostManifest({
      safetyPatch: {
        id: pin.readinessGuard,
        patchSHA256: '0'.repeat(64),
        sourceSHA256: pin.readinessSourceSHA256,
      },
    });
    assert.throws(() => prepareOfflineWindows(configPath), /visual readiness safety patch/);

    writeHostManifest({buildProfile: 'custom'});
    assert.throws(() => prepareOfflineWindows(configPath), /Unsupported current Host build provenance/);

    // Empty or partial artifacts manifest must fail even if declared entries match.
    writeHostManifest({artifacts: {}});
    assert.throws(() => prepareOfflineWindows(configPath, {inspectReadinessGuard: () => pinnedGuard}), /Current Host artifact missing or changed/);

    // Traversal artifact key and malformed digest must both be rejected explicitly.
    writeHostManifest({artifacts: {...artifactHashes, '../outside.txt': digest('outside')}});
    assert.throws(() => prepareOfflineWindows(configPath, {inspectReadinessGuard: () => pinnedGuard}), /Unsafe Host artifact path/);

    writeHostManifest({artifacts: {...artifactHashes, 'extra.js': 'not-sha256'}});
    assert.throws(() => prepareOfflineWindows(configPath, {inspectReadinessGuard: () => pinnedGuard}), /Current Host artifact missing or changed/);

    // Key-reordered safetyPatch with identical 4 fields must still pass the readiness gate.
    const reorderedGuard = {
      sourceSHA256: pinnedGuard.sourceSHA256,
      patchSHA256: pinnedGuard.patchSHA256,
      baseSHA256: pinnedGuard.baseSHA256,
      id: pinnedGuard.id,
    };
    writeHostManifest({safetyPatch: reorderedGuard});
    assert.throws(() => prepareOfflineWindows(configPath, {inspectReadinessGuard: () => pinnedGuard}), /requires the verified Node 24\.19\.0/);

    // Positive readiness gate requires all 12 Host artifacts + matching readiness guard.
    const positiveHost = {
      schemaVersion: 1,
      buildProfile: 'official',
      sourceCommit: pin.commit,
      safetyPatch: pinnedGuard,
      artifacts: artifactHashes,
    };
    writeHostManifest(positiveHost);
    assert.throws(() => prepareOfflineWindows(configPath, {inspectReadinessGuard: () => pinnedGuard}), /requires the verified Node 24\.19\.0/);

    // Package a prepared candidate including mobile .node & .js files, then test tamper/injection rejection before probe.
    fs.writeFileSync(path.join(nodeDir, 'node.exe'), 'node-exe');
    prepFiles['node/node.exe'] = digest('node-exe');
    const mobileNativePath = path.join(mobileDir, 'vendor', 'chisacode-remote', 'build', 'better_sqlite3.node');
    fs.mkdirSync(path.dirname(mobileNativePath), {recursive: true});
    fs.writeFileSync(mobileNativePath, 'mobile-addon-bytes');
    prepFiles['mobile/vendor/chisacode-remote/build/better_sqlite3.node'] = digest('mobile-addon-bytes');

    const exePath = path.join(work, 'whaleisle.exe');
    fs.writeFileSync(exePath, 'exe-bytes');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll'), 'dll-bytes');
    fs.writeFileSync(path.join(terminalDir, 'ghostty-vt.dll.LICENSE'), 'MIT');
    fs.writeFileSync(path.join(terminalDir, 'terminal-runtime.json'), '{}');

    fs.writeFileSync(
      path.join(sourceRoot, 'offline-preparation.json'),
      JSON.stringify({
        status: 'prepared',
        runtime_verified: false,
        files: prepFiles,
        links: {},
        sourceBuilds: {host: positiveHost},
        inputs: {},
        assets: {},
      }),
    );

    const pkgConfig = path.join(work, 'pkg.json');
    const candidate = path.join(work, 'candidate');
    fs.writeFileSync(
      pkgConfig,
      JSON.stringify({
        source: sourceRoot,
        destination: candidate,
        exe: exePath,
        exeSHA256: digest('exe-bytes'),
        terminalDir,
        terminalSHA256: digest('dll-bytes'),
      }),
    );

    // Mutate source mobile addon before packageCandidate -> rejected instead of blindly packaging.
    fs.writeFileSync(mobileNativePath, 'tampered-before-package');
    assert.throws(() => packageCandidate(pkgConfig), /Source prepared file changed or invalid digest/);
    fs.writeFileSync(mobileNativePath, 'mobile-addon-bytes');

    packageCandidate(pkgConfig);
    verifyCandidateIntegrity(candidate, undefined, {inspectReadinessGuard: () => pinnedGuard});

    // Mutating mobile .node in staged candidate fails verifyCandidateIntegrity before restore or probe.
    const stagedAddon = path.join(candidate, 'runtime/vendor/dshd-remote/vendor/chisacode-remote/build/better_sqlite3.node');
    fs.writeFileSync(stagedAddon, 'tampered-after-package');
    assert.throws(
      () => verifyCandidateIntegrity(candidate, undefined, {inspectReadinessGuard: () => pinnedGuard}),
      /Candidate runtime file missing or changed/,
    );
    fs.writeFileSync(stagedAddon, 'mobile-addon-bytes');

    // Injecting an extra .node binary under runtime/ fails verifyCandidateIntegrity.
    const extraAddon = path.join(candidate, 'runtime/vendor/dshd-remote/evil.node');
    fs.writeFileSync(extraAddon, 'evil');
    assert.throws(
      () => verifyCandidateIntegrity(candidate, undefined, {inspectReadinessGuard: () => pinnedGuard}),
      /Unexpected extra runtime file in candidate/,
    );
    fs.unlinkSync(extraAddon);

    // Unmocked inspectReadinessGuard detects drifted sourceToolsPath inside runtime/vendor.
    assert.throws(() => verifyCandidateHostBeforeProbe(path.join(candidate, 'runtime/vendor'), {sourceBuilds: {host: positiveHost}}), /provenance mismatch/);
  } finally {
    fs.rmSync(work, {recursive: true, force: true});
  }
});

test('release producers accept every registered sourceBuild and sessionRuntime pin', () => {
  for (const src of provenance.sourceBuilds) {
    const manifest = {
      schemaVersion: 1,
      buildProfile: 'official',
      sourceCommit: src.commit,
      platform: 'win32',
      arch: 'x64',
      safetyPatch: {
        id: src.readinessGuard,
        patchSHA256: src.readinessPatchSHA256,
        sourceSHA256: src.readinessSourceSHA256,
      },
    };
    if (src.platforms.includes('windows')) {
      assert.doesNotThrow(() => assertWindowsCatalogHost(manifest, 'amd64'));
    }
    if (src.platforms.includes('darwin')) {
      assert.doesNotThrow(() => assertMacOSHost({...manifest, platform: 'darwin', arch: 'arm64'}, 'arm64'));
      assert.doesNotThrow(() => assertMacOSHost({...manifest, platform: 'darwin', arch: 'x64'}, 'x64'));
    }
  }
  for (const rt of provenance.sessionRuntimes) {
    assert.doesNotThrow(() =>
      assertWindowsCatalogHost(
        {
          sourceCommit: rt.commit,
          buildProfile: rt.buildProfile,
          platform: 'win32',
          arch: 'x64',
          safetyPatch: {...rt.safety},
        },
        'amd64',
      ),
    );
  }
});

test('current-host finalize/verify-runtime and session-runtime verify enforce dsh-project version and SHA-256 pins', async () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-dsh-project-pin-'));
  const digest = data => crypto.createHash('sha256').update(data).digest('hex');
  try {
    const pinnedVersion = provenance.dshProjects[0].version;
    const writeFile = (root, rel, content) => {
      const target = path.join(root, rel);
      fs.mkdirSync(path.dirname(target), {recursive: true});
      fs.writeFileSync(target, content);
      return digest(content);
    };

    // 1. Source-build current-host finalize + verify + verifyRuntime
    const srcWork = path.join(work, 'current-host');
    const pin = sourceBuildForCommit(defaultSourceCommit);
    const pinnedGuard = {
      id: sourceGuardID,
      baseSHA256: sourceBaseSHA256,
      patchSHA256: sourceBuildPatchSHA256,
      sourceSHA256: pin.readinessSourceSHA256,
    };
    for (const rel of currentHostArtifacts) {
      const content = rel === sourceIndexPath ? `${sourceMarker} /desktop/html-preview/status` : `// ${rel}\n`;
      writeFile(srcWork, rel, content);
    }
    const projectHashes = {};
    for (const rel of dshProjectArtifacts) {
      const content = rel === 'package.json' ? JSON.stringify({name: 'dsh-project', version: pinnedVersion}) : `// ${rel}\n`;
      projectHashes[rel] = writeFile(srcWork, `dsh-project/${rel}`, content);
    }
    const lockContent = 'lock-fixture';
    writeFile(srcWork, 'deepseek-harness/pnpm-lock.yaml', lockContent);
    writeFile(srcWork, 'visual-readiness-patch.json', JSON.stringify(pinnedGuard));
    writeFile(
      srcWork,
      'source-selection.json',
      JSON.stringify({
        sourceCommit: defaultSourceCommit,
        sourcePath: 'fixture',
        packageManager: 'pnpm@11.8.0',
        lockSHA256: digest(lockContent),
      }),
    );
    const projectOpts = {
      inspectReadinessGuard: () => pinnedGuard,
      dshProjectForVersion: version =>
        version === pinnedVersion ? {version, platforms: ['windows', 'darwin'], artifacts: {...projectHashes}} : undefined,
    };

    // Exercise finalize recording dshProject into current-host-build.json, then verify & verifyRuntime.
    const finalized = finalizeCurrentHost(srcWork, projectOpts);
    assert.equal(finalized.dshProject.version, pinnedVersion);
    assert.deepEqual(finalized.dshProject.artifacts, projectHashes);
    const verifiedSource = await verifyCurrentHostRuntime(srcWork, projectOpts);
    assert.equal(verifiedSource.dshProject.version, pinnedVersion);
    assert.deepEqual(verifiedSource.dshProject.artifacts, projectHashes);

    // Tamper lib/presets.js -> finalize, verify & verifyRuntime fail immediately.
    const presetsPath = path.join(srcWork, 'dsh-project/lib/presets.js');
    const origPresets = fs.readFileSync(presetsPath, 'utf8');
    fs.writeFileSync(presetsPath, '// tampered presets\n');
    assert.throws(() => finalizeCurrentHost(srcWork, projectOpts), /dsh-project artifact hash mismatch: dsh-project\/lib\/presets\.js/);
    assert.throws(() => verifyCurrentHost(srcWork, projectOpts), /dsh-project artifact hash mismatch: dsh-project\/lib\/presets\.js/);
    await assert.rejects(() => verifyCurrentHostRuntime(srcWork, projectOpts), /dsh-project artifact hash mismatch/);
    fs.writeFileSync(presetsPath, origPresets);

    // Delete lib/requirements.js -> verifyRuntime fails immediately.
    const reqPath = path.join(srcWork, 'dsh-project/lib/requirements.js');
    const origReq = fs.readFileSync(reqPath, 'utf8');
    fs.unlinkSync(reqPath);
    await assert.rejects(() => verifyCurrentHostRuntime(srcWork, projectOpts), /dsh-project artifact missing: dsh-project\/lib\/requirements\.js/);
    fs.writeFileSync(reqPath, origReq);

    // Downgrade package.json -> rejected as unsupported version.
    const pkgPath = path.join(srcWork, 'dsh-project/package.json');
    const origPkg = fs.readFileSync(pkgPath, 'utf8');
    fs.writeFileSync(pkgPath, JSON.stringify({name: 'dsh-project', version: '0.3.12'}));
    await assert.rejects(() => verifyCurrentHostRuntime(srcWork, projectOpts), /Unsupported dsh-project version: 0\.3\.12/);
    fs.writeFileSync(pkgPath, origPkg);

    // 2. Installed session runtime verifyStagedSessionRuntime + verifyRuntime
    const stageRoot = path.join(work, 'installed');
    const vendor = path.join(stageRoot, 'vendor');
    const rt = provenance.sessionRuntimes[0];
    const harnessPin = {repo: provenance.upstreamRepo, ref: rt.ref, sha: rt.commit, npm: rt.version};
    const coreTypes = ['job/registered', 'job/settled', 'conversation/next-prompt-request', 'team/control', 'working-directory/change'];
    for (const rel of [
      'deepseek-harness/package.json',
      'deepseek-harness/apps/cli/package.json',
      'deepseek-harness/packages/core/session/package.json',
      'deepseek-harness/packages/session/session-persistence/package.json',
    ]) {
      writeFile(vendor, rel, JSON.stringify({type: 'module', version: rt.version}));
    }
    const cliHash = writeFile(vendor, 'deepseek-harness/apps/cli/lib/bin.js', '// bin\n');
    const sessionHash = writeFile(
      vendor,
      'deepseek-harness/packages/core/session/lib/index.js',
      `export const KNOWN_SESSION_EVENT_TYPES = new Set(${JSON.stringify(coreTypes)});`,
    );
    const persistHash = writeFile(
      vendor,
      'deepseek-harness/packages/session/session-persistence/lib/index.js',
      `import {KNOWN_SESSION_EVENT_TYPES} from '../../../core/session/lib/index.js';
export function validateStoredEvents(meta, events) {
  for (const event of events) if (!KNOWN_SESSION_EVENT_TYPES.has(event.type) && event.ignorable !== true) {
    const err = new Error('unknown ' + event.type);
    err.name = 'SessionFormatUnsupportedError';
    throw err;
  }
  return events;
}`,
    );
    const visualHash = writeFile(vendor, 'deepseek-harness/packages/client/ui-visual-replies/lib/index.js', '// gated visual bundle\n');
    const upstreamHash = writeFile(vendor, 'harness-upstream.json', JSON.stringify(harnessPin));
    const nodeHash = writeFile(stageRoot, 'node/node.exe', 'node-stub');
    const syntheticSafety = {...rt.safety, outputSHA256: visualHash};

    const installedProjectHashes = {};
    for (const rel of dshProjectArtifacts) {
      const content = rel === 'package.json' ? JSON.stringify({name: 'dsh-project', version: pinnedVersion}) : `// installed ${rel}\n`;
      installedProjectHashes[rel] = writeFile(vendor, `dsh-project/${rel}`, content);
    }
    const installedOpts = {
      readinessProfile: () => syntheticSafety,
      dshProjectForVersion: version =>
        version === pinnedVersion ? {version, platforms: ['windows', 'darwin'], artifacts: {...installedProjectHashes}} : undefined,
    };
    writeFile(vendor, 'session-runtime-readiness.json', JSON.stringify(syntheticSafety));
    const baseSessionManifest = {
      schemaVersion: 1,
      cliVersion: rt.version,
      harnessPin,
      requiredEventTypes: coreTypes,
      artifacts: {
        'deepseek-harness/apps/cli/lib/bin.js': cliHash,
        'deepseek-harness/packages/core/session/lib/index.js': sessionHash,
        'deepseek-harness/packages/session/session-persistence/lib/index.js': persistHash,
        'deepseek-harness/packages/client/ui-visual-replies/lib/index.js': visualHash,
        'harness-upstream.json': upstreamHash,
      },
      safetyPatch: syntheticSafety,
      dshProject: {version: pinnedVersion, artifacts: installedProjectHashes},
      node: {path: 'node/node.exe', sha256: nodeHash},
    };
    writeFile(vendor, 'host-session-runtime.json', JSON.stringify(baseSessionManifest));

    // Positive: verifyStagedSessionRuntime passes with valid pinned dsh-project.
    const verifiedSession = await verifyStagedSessionRuntime(vendor, installedOpts);
    assert.deepEqual(verifiedSession.dshProject, {version: pinnedVersion, artifacts: installedProjectHashes});

    // Negative: tampering a pinned dsh-project file fails verifyStagedSessionRuntime.
    const installedService = path.join(vendor, 'dsh-project/lib/service.js');
    const origInstalledService = fs.readFileSync(installedService, 'utf8');
    fs.writeFileSync(installedService, '// tampered installed service\n');
    await assert.rejects(() => verifyStagedSessionRuntime(vendor, installedOpts), /dsh-project artifact hash mismatch: dsh-project\/lib\/service\.js/);
    fs.writeFileSync(installedService, origInstalledService);

    // Negative: missing dsh-project file fails verifyStagedSessionRuntime.
    const installedTransport = path.join(vendor, 'dsh-project/lib/transport.js');
    const origInstalledTransport = fs.readFileSync(installedTransport, 'utf8');
    fs.unlinkSync(installedTransport);
    await assert.rejects(() => verifyStagedSessionRuntime(vendor, installedOpts), /dsh-project artifact missing: dsh-project\/lib\/transport\.js/);
    fs.writeFileSync(installedTransport, origInstalledTransport);

    // Negative: missing dshProject section in host-session-runtime.json fails verifyStagedSessionRuntime.
    const withoutDshProject = {...baseSessionManifest};
    delete withoutDshProject.dshProject;
    writeFile(vendor, 'host-session-runtime.json', JSON.stringify(withoutDshProject));
    await assert.rejects(() => verifyStagedSessionRuntime(vendor, installedOpts), /missing dsh-project provenance record/);
  } finally {
    fs.rmSync(work, {recursive: true, force: true});
  }
});
