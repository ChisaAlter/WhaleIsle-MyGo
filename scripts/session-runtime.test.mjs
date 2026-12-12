// Pinned-fixture tests for session-runtime stager/cloner. Requires explicit
// WHALEISLE_SESSION_RUNTIME_STAGED_FIXTURE and WHALEISLE_SESSION_RUNTIME_VISUAL_FIXTURE
// supplied by the release materials bundle. Offline unit tests live in
// scripts/session-runtime-offline.test.mjs.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import crypto from 'node:crypto';
import {inspectSessionRuntime, stageSessionRuntime, cloneStagedSessionRuntime, verifyStagedSessionRuntime} from './session-runtime.mjs';
import {baseSHA256, outputSHA256, replacement, bundlePath} from './session-runtime-readiness.mjs';
import {inventoryGraph} from './session-runtime-graph.mjs';
import {pin, write, fixture, linkDirectory} from './session-runtime-test-helpers.mjs';

async function addVisualBytes(f) {
  const source = process.env.WHALEISLE_SESSION_RUNTIME_VISUAL_FIXTURE;
  assert.ok(source, 'Set WHALEISLE_SESSION_RUNTIME_VISUAL_FIXTURE to the explicitly selected original or guarded rc.2 visual bundle');
  let original = await fs.readFile(source, 'utf8');
  const sha256 = value => crypto.createHash('sha256').update(value).digest('hex');
  if (sha256(original) === outputSHA256) {
    // A packaged consumer already has the gate. Reconstruct the exact pinned
    // original in this fixture so the stager still exercises the real patch.
    const originalFunction = `function requireEnabled(config) {
\tif (!config.enabled.get()) throw new Error("Visual replies are disabled. Enable Visual replies in Settings to create a preview or publish a page.");
}`;
    const guardedCall = '\t\t\tawait requireEnabled(config, exec.signal);';
    assert.equal(original.split(replacement).length, 2);
    assert.equal(original.split(guardedCall).length, 8);
    original = original.replace(replacement, originalFunction).replaceAll(guardedCall, '\t\t\trequireEnabled(config);');
  }
  assert.equal(sha256(original), baseSHA256, 'visual fixture must supply the exact pinned rc.2 original bytes');
  const target = path.join(f.vendor, bundlePath);
  await fs.mkdir(path.dirname(target), {recursive: true});
  await fs.writeFile(target, original);
}

// The explicit guarded fixture supplies only pinned visual bundle/record bytes;
// all validator, Node and lifecycle bytes remain the tiny synthetic fixture.
async function cloneFixture(t) {
  const f = await fixture(t);
  const stage = process.env.WHALEISLE_SESSION_RUNTIME_STAGED_FIXTURE;
  assert.ok(stage, 'Set WHALEISLE_SESSION_RUNTIME_STAGED_FIXTURE to the verified rc.2 stage');
  const real = JSON.parse(await fs.readFile(path.join(stage, 'vendor/host-session-runtime.json'), 'utf8'));
  await fs.mkdir(path.dirname(path.join(f.vendor, bundlePath)), {recursive: true});
  await fs.copyFile(path.join(stage, 'vendor', bundlePath), path.join(f.vendor, bundlePath));
  await fs.copyFile(path.join(stage, 'vendor/session-runtime-readiness.json'), path.join(f.vendor, 'session-runtime-readiness.json'));
  const node = await fs.readFile(path.join(f.resources, 'runtime/primary-runtime/dependencies/node/bin/node.exe'));
  await write(path.join(f.resources, 'node/node.exe'), node.toString());
  const inspected = await inspectSessionRuntime(f.harness);
  await write(path.join(f.vendor, 'host-session-runtime.json'), {
    ...inspected,
    safetyPatch: real.safetyPatch,
    dshProject: f.dshProject,
    node: {path: 'node/node.exe', sha256: crypto.createHash('sha256').update(node).digest('hex')},
    relocatedLinks: 0,
  });
  return f;
}

test('clone keeps guarded bytes and relocates links independently of the old stage', async t => {
  const f = await cloneFixture(t);
  await linkDirectory(path.join(f.harness, 'packages/core/session'), path.join(f.vendor, 'session-alias'));
  const sourceManifest = await fs.readFile(path.join(f.vendor, 'host-session-runtime.json'), 'utf8');
  const result = await cloneStagedSessionRuntime(f.resources, f.destination, f.dshProjectOpts);
  assert.equal(result.harnessRoot, path.join(f.destination, 'vendor/deepseek-harness'));
  assert.equal(result.relocatedLinks, 1);
  assert.equal(await fs.realpath(path.join(f.destination, 'vendor/session-alias')), path.join(f.destination, 'vendor/deepseek-harness/packages/core/session'));
  assert.equal(await fs.readFile(path.join(f.vendor, 'host-session-runtime.json'), 'utf8'), sourceManifest);
  assert.deepEqual(await fs.readFile(path.join(f.destination, 'vendor', bundlePath)), await fs.readFile(path.join(f.vendor, bundlePath)));
  await fs.rename(f.resources, path.join(f.root, 'old-stage-unavailable'));
  assert.equal((await verifyStagedSessionRuntime(path.join(f.destination, 'vendor'), f.dshProjectOpts)).cliVersion, pin.npm);
});

test('clone refuses existing, overlapping and external-link destinations without changing source', async t => {
  const f = await cloneFixture(t);
  await fs.mkdir(f.destination);
  await write(path.join(f.destination, 'keep.txt'), 'keep');
  await assert.rejects(cloneStagedSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /must be fresh/);
  assert.equal(await fs.readFile(path.join(f.destination, 'keep.txt'), 'utf8'), 'keep');
  await assert.rejects(cloneStagedSessionRuntime(f.resources, path.join(f.resources, 'nested'), f.dshProjectOpts), /overlaps source stage/);
  const external = path.join(f.root, 'outside');
  await fs.mkdir(external);
  await linkDirectory(external, path.join(f.vendor, 'external-link'));
  const fresh = path.join(f.root, 'never-created');
  await assert.rejects(cloneStagedSessionRuntime(f.resources, fresh, f.dshProjectOpts), /External or ancestor runtime link/);
  await assert.rejects(fs.lstat(fresh), {code: 'ENOENT'});
});

test('clone refreshes a verified release closure after relocating its Host manifest', async t => {
  const f = await cloneFixture(t);
  await linkDirectory(path.join(f.harness, 'packages/core/session'), path.join(f.vendor, 'session-alias'));
  const original = inventoryGraph(f.vendor);
  const closure = {schemaVersion: 1, files: original.files, links: original.links};
  closure.files['dshd-remote/mobile.txt'] = '0'.repeat(64);
  closure.links['dshd-remote/node_modules'] = {target: 'dshd-remote/vendor/chisacode-remote/node_modules', kind: 'directory'};
  await write(path.join(f.vendor, 'runtime-graph.json'), closure);
  await cloneStagedSessionRuntime(f.resources, f.destination, f.dshProjectOpts);
  const vendor = path.join(f.destination, 'vendor');
  const copied = JSON.parse(await fs.readFile(path.join(vendor, 'runtime-graph.json'), 'utf8'));
  assert.notEqual(copied.files['host-session-runtime.json'], closure.files['host-session-runtime.json']);
  assert.equal(copied.files['dshd-remote/mobile.txt'], undefined);
  assert.equal(copied.links['dshd-remote/node_modules'], undefined);
  assert.deepEqual(copied.links, Object.fromEntries(Object.entries(closure.links).filter(([relative]) => relative !== 'dshd-remote/node_modules')));
  assert.deepEqual(JSON.parse(await fs.readFile(path.join(f.vendor, 'runtime-graph.json'), 'utf8')), closure);
  await fs.rename(f.resources, path.join(f.root, 'old-release-unavailable'));
  assert.equal((await verifyStagedSessionRuntime(vendor, f.dshProjectOpts)).harnessRoot, path.join(vendor, 'deepseek-harness'));
  await fs.appendFile(path.join(vendor, 'deepseek-harness/packages/core/session/lib/index.js'), '\n// changed');
  await assert.rejects(verifyStagedSessionRuntime(vendor, f.dshProjectOpts), /Runtime graph file changed or missing/);
});

test('stage copies a complete tiny graph, relocates internal links and verifies the guarded result', async t => {
  const f = await fixture(t);
  await addVisualBytes(f);
  const originalBundle = await fs.readFile(path.join(f.vendor, bundlePath));
  const sourceCore = path.join(f.harness, 'packages/core/session');
  const coreLink = path.join(f.harness, 'node_modules/@deepseek-ai/dsh-session');
  await linkDirectory(sourceCore, coreLink);
  await write(path.join(f.harness, '.dsh-runtime-links.json'), {version: 1, links: [{path: 'node_modules/@deepseek-ai/dsh-session', target: 'packages/core/session'}]});
  await write(path.join(f.vendor, 'dsh-fixture/package.json'), {name: 'same-batch-desktop-plugin'});
  await write(path.join(f.vendor, 'dshd-remote/mobile.txt'), 'removed phone payload');
  const result = await stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts);
  assert.equal(result.relocatedLinks, 1);
  assert.equal(result.safetyPatch.outputSHA256, outputSHA256);
  assert.deepEqual(result.harnessPin, pin);
  assert.equal(result.artifacts[bundlePath], outputSHA256);
  const stagedVendor = path.join(f.destination, 'vendor');
  const relocated = path.join(stagedVendor, 'deepseek-harness/node_modules/@deepseek-ai/dsh-session');
  assert.equal(await fs.realpath(relocated), await fs.realpath(path.join(stagedVendor, 'deepseek-harness/packages/core/session')));
  assert.deepEqual(await fs.readFile(path.join(f.vendor, bundlePath)), originalBundle, 'source visual bundle changed');
  assert.equal((await fs.readFile(path.join(stagedVendor, 'dsh-fixture/package.json'), 'utf8')).includes('same-batch'), true);
  await assert.rejects(fs.lstat(path.join(stagedVendor, 'dshd-remote')), {code: 'ENOENT'});
  assert.deepEqual(await verifyStagedSessionRuntime(stagedVendor, f.dshProjectOpts), result);
  // Mutating the copy proves the bytes were copied, not hard-linked to source.
  await fs.writeFile(path.join(stagedVendor, 'dsh-fixture/package.json'), 'changed target');
  assert.equal((await fs.readFile(path.join(f.vendor, 'dsh-fixture/package.json'), 'utf8')).includes('same-batch'), true);
  await fs.appendFile(path.join(stagedVendor, 'deepseek-harness/packages/core/session/lib/index.js'), '\n// tampered');
  await assert.rejects(verifyStagedSessionRuntime(stagedVendor, f.dshProjectOpts), /artifact hash mismatch/);
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /destination must be fresh/);
});

test('staging refuses a Host dependency link into the stripped phone runtime', async t => {
  const f = await fixture(t);
  await addVisualBytes(f);
  await write(path.join(f.vendor, 'dshd-remote/mobile.txt'), 'removed phone payload');
  await linkDirectory(path.join(f.vendor, 'dshd-remote'), path.join(f.harness, 'node_modules/phone-runtime-link'));
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /stripped phone runtime/);
  await assert.rejects(fs.lstat(f.destination), {code: 'ENOENT'});
});

test('verification refuses a changed readiness record even when event admission still passes', async t => {
  const f = await fixture(t);
  await addVisualBytes(f);
  await stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts);
  const vendor = path.join(f.destination, 'vendor');
  const filename = path.join(vendor, 'host-session-runtime.json');
  const manifest = JSON.parse(await fs.readFile(filename, 'utf8'));
  manifest.safetyPatch.baseSHA256 = '0'.repeat(64);
  await write(filename, manifest);
  await assert.rejects(verifyStagedSessionRuntime(vendor, f.dshProjectOpts), /readiness record mismatch/);
});

test('stage resolves workspace dependency ranges in apps/cli/package.json without mutating source', async t => {
  const f = await fixture(t);
  await addVisualBytes(f);
  await write(path.join(f.harness, 'apps/cli/package.json'), {
    name: '@deepseek-ai/dsh',
    type: 'module',
    version: pin.npm,
    dependencies: {
      '@deepseek-ai/dsh-session': 'workspace:*',
      commander: '^15.0.0',
    },
  });
  await linkDirectory(path.join(f.harness, 'packages/core/session'), path.join(f.harness, 'node_modules/@deepseek-ai/dsh-session'));
  await write(path.join(f.harness, '.dsh-runtime-links.json'), {version: 1, links: [{path: 'node_modules/@deepseek-ai/dsh-session', target: 'packages/core/session'}]});
  await stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts);
  const sourceCli = JSON.parse(await fs.readFile(path.join(f.harness, 'apps/cli/package.json'), 'utf8'));
  const stagedCli = JSON.parse(await fs.readFile(path.join(f.destination, 'vendor/deepseek-harness/apps/cli/package.json'), 'utf8'));
  assert.equal(sourceCli.dependencies['@deepseek-ai/dsh-session'], 'workspace:*');
  assert.equal(stagedCli.dependencies['@deepseek-ai/dsh-session'], pin.npm);
  assert.equal(stagedCli.dependencies.commander, '^15.0.0');
});
