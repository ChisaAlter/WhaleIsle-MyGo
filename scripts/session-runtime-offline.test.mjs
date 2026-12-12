// Self-contained offline contract tests for session-runtime admission and
// staging guards. Runs directly in CI without external pinned runtime fixtures.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import {inspectSessionRuntime, stageSessionRuntime, sessionAdmissionTypes} from './session-runtime.mjs';
import {pin, write, fixture, linkDirectory} from './session-runtime-test-helpers.mjs';

test('old runtime rejects the required seq20 event through its actual validator export', async t => {
  const f = await fixture(t, {version: '0.2.1-alpha.1', coreTypes: []});
  await assert.rejects(inspectSessionRuntime(f.harness), /rejects required event job\/registered:.*seq 20/);
});

test('new runtime admits all five required types and retains strict unknown rejection', async t => {
  const f = await fixture(t);
  const metadata = await inspectSessionRuntime(f.harness);
  assert.deepEqual(metadata.requiredEventTypes, sessionAdmissionTypes);
  assert.equal(metadata.unknownRequiredRejected, true);
  assert.equal(metadata.cliVersion, pin.npm);
  assert.match(metadata.artifacts['deepseek-harness/packages/core/session/lib/index.js'], /^[a-f0-9]{64}$/);
});

test('a reader that accepts unknown required events is refused', async t => {
  const f = await fixture(t, {allowUnknown: true});
  await assert.rejects(inspectSessionRuntime(f.harness), /does not strictly reject unknown required events/);
});

test('rc2 labels and a new core vocabulary cannot conceal an old persistence reader', async t => {
  const f = await fixture(t, {readerTypes: []});
  await assert.rejects(inspectSessionRuntime(f.harness), /rejects required event job\/registered/);
});

test('missing package version metadata is refused before runtime admission', async t => {
  const f = await fixture(t);
  await write(path.join(f.harness, 'apps/cli/package.json'), {type: 'module'});
  await assert.rejects(inspectSessionRuntime(f.harness), /package version metadata is missing/);
});

test('fresh destination and source overlap are checked without creating links', async t => {
  const f = await fixture(t);
  await fs.mkdir(f.destination);
  await write(path.join(f.destination, 'preserve.txt'), 'existing destination');
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /destination must be fresh/);
  assert.equal(await fs.readFile(path.join(f.destination, 'preserve.txt'), 'utf8'), 'existing destination');
  await assert.rejects(stageSessionRuntime(f.resources, path.join(f.resources, 'nested-copy'), f.dshProjectOpts), /overlaps source resources/);
  await assert.rejects(fs.lstat(path.join(f.resources, 'nested-copy')), {code: 'ENOENT'});
});

test('external links and manifest disagreement stop staging before a destination exists', async t => {
  const f = await fixture(t);
  const outside = path.join(f.root, 'outside');
  await fs.mkdir(outside);
  const link = path.join(f.harness, 'node_modules/external');
  await linkDirectory(outside, link);
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /External or ancestor runtime link/);
  await assert.rejects(fs.lstat(f.destination), {code: 'ENOENT'});
  await fs.unlink(link);
  await linkDirectory(path.join(f.harness, 'packages/core/session'), link);
  await write(path.join(f.harness, '.dsh-runtime-links.json'), {version: 1, links: [{path: 'node_modules/external', target: 'packages/session/session-persistence'}]});
  await assert.rejects(stageSessionRuntime(f.resources, f.destination, f.dshProjectOpts), /manifest disagrees/);
  await assert.rejects(fs.lstat(f.destination), {code: 'ENOENT'});
});
