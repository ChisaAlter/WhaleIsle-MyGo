import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {
  defaultSourceCommit,
  provenance,
  sessionRuntimePins,
  sourceBuildGuard,
  supportedSourceCommits,
} from './host-provenance.mjs';
import {commit as currentCommit, supportedCommits as currentSupportedCommits} from './current-host.mjs';
import {hostReadinessGuard, hostSourceCommit} from './macos-native-artifacts.mjs';
import {guardID, patchSHA256, readinessProfile} from './session-runtime-readiness.mjs';

test('host-provenance.mjs stays in exact sync with host-provenance.json and Readiness patch SHA', () => {
  assert.equal(currentCommit, defaultSourceCommit);
  assert.deepEqual(currentSupportedCommits, supportedSourceCommits);
  assert.equal(hostSourceCommit, defaultSourceCommit);
  assert.equal(hostReadinessGuard, sourceBuildGuard);
  assert.equal(guardID, provenance.readinessGuards.sessionRuntime);

  assert.equal(sessionRuntimePins.length, provenance.sessionRuntimes.length);
  for (const rt of provenance.sessionRuntimes) {
    assert.equal(rt.safety.patchSHA256, patchSHA256, `${rt.version} patchSHA256 drifted`);
    const profile = readinessProfile(rt.version);
    assert.deepEqual(profile, rt.safety, `${rt.version} readinessProfile drifted`);
  }
});

test('host-provenance.mjs and candidate-tools layout load current-host and activate-offline-candidate without missing imports', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-host-prov-flat-'));
  try {
    const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
    const pkgSource = fs.readFileSync(path.join(repoRoot, 'scripts', 'package-offline-candidate.mjs'), 'utf8');
    const listMatch = pkgSource.match(/for\(const name of \[([^\]]+)\]/);
    assert.ok(listMatch, 'package-offline-candidate candidate-tools copy list missing');
    const toolFiles = [...listMatch[1].matchAll(/'([^']+)'/g)].map(m => m[1]);
    for (const file of toolFiles) {
      fs.copyFileSync(path.join(repoRoot, 'scripts', file), path.join(dir, file));
    }
    fs.copyFileSync(path.join(repoRoot, 'internal', 'hostprovenance', 'host-provenance.json'), path.join(dir, 'host-provenance.json'));

    const provMod = await import(pathToFileURL(path.join(dir, 'host-provenance.mjs')).href);
    assert.equal(provMod.defaultSourceCommit, defaultSourceCommit);
    assert.deepEqual(provMod.supportedSourceCommits, supportedSourceCommits);
    assert.equal(provMod.installedProfileForCommit(provenance.sessionRuntimes[0].commit), provenance.sessionRuntimes[0].buildProfile);

    const currentHostMod = await import(pathToFileURL(path.join(dir, 'current-host.mjs')).href);
    assert.equal(typeof currentHostMod.verify, 'function');
    const activateMod = await import(pathToFileURL(path.join(dir, 'activate-offline-candidate.mjs')).href);
    assert.equal(typeof activateMod.activate, 'function');
  } finally {
    fs.rmSync(dir, {recursive: true, force: true});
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
});
