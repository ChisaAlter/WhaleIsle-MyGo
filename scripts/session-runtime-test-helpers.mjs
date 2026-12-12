// Shared synthetic fixture helpers for session-runtime offline and pinned-stage tests.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {dshProjectArtifacts, dshProjectPins} from './host-provenance.mjs';
import {sessionAdmissionTypes} from './session-runtime.mjs';

export const pin = {
  repo: 'https://github.com/deepseek-ai/deepseek-harness.git',
  ref: 'dsh-v0.2.1-rc.2',
  sha: '687f282e8625c6b8d11ff58211a90524be2e4317',
  npm: '0.2.1-rc.2',
};

export async function write(filename, contents) {
  await fs.mkdir(path.dirname(filename), {recursive: true});
  await fs.writeFile(filename, typeof contents === 'string' ? contents : JSON.stringify(contents));
}

export async function fixture(t, {coreTypes = sessionAdmissionTypes, readerTypes, allowUnknown = false, version = pin.npm} = {}) {
  const temporaryRoot = await fs.realpath(os.tmpdir());
  const root = await fs.mkdtemp(path.join(temporaryRoot, 'session-runtime-fixture-'));
  t.after(async () => {
    const relative = path.relative(temporaryRoot, root);
    assert.ok(!path.isAbsolute(relative) && relative.startsWith('session-runtime-fixture-') && !relative.includes(path.sep));
    await fs.rm(root, {recursive: true, force: true});
  });
  const resources = path.join(root, 'resources');
  const vendor = path.join(resources, 'vendor');
  const harness = path.join(vendor, 'deepseek-harness');
  for (const relative of ['package.json', 'apps/cli/package.json', 'packages/core/session/package.json', 'packages/session/session-persistence/package.json']) {
    await write(path.join(harness, relative), {type: 'module', version, description: 'Synthetic compatibility tool fixture'});
  }
  await write(path.join(harness, 'apps/cli/lib/bin.js'), '// Synthetic fixture; never executed.');
  await write(path.join(harness, 'packages/core/session/lib/index.js'), `export const KNOWN_SESSION_EVENT_TYPES = new Set(${JSON.stringify(coreTypes)});`);
  await write(path.join(harness, 'packages/session/session-persistence/lib/index.js'), `
    import {KNOWN_SESSION_EVENT_TYPES} from '../../../core/session/lib/index.js';
    const known = ${readerTypes === undefined ? 'KNOWN_SESSION_EVENT_TYPES' : `new Set(${JSON.stringify(readerTypes)})`};
    export function validateStoredEvents(meta, events) {
      for (const event of events) if (!known.has(event.type) && event.ignorable !== true && ${!allowUnknown}) {
        const error = new Error('session "' + meta.id + '" contains event type "' + event.type + '" (seq ' + event.seq + ') unknown to this harness and not marked ignorable; refusing to interpret the log');
        error.name = 'SessionFormatUnsupportedError'; throw error;
      }
      return events;
    }`);
  await write(path.join(vendor, 'harness-upstream.json'), pin);
  const dshProjectVersion = dshProjectPins[0].version;
  const dshProjectHashes = {};
  for (const rel of dshProjectArtifacts) {
    const content = rel === 'package.json' ? JSON.stringify({name: 'dsh-project', version: dshProjectVersion}) : `// Synthetic dsh-project ${rel}\n`;
    await write(path.join(vendor, 'dsh-project', rel), content);
    dshProjectHashes[rel] = crypto.createHash('sha256').update(content).digest('hex');
  }
  const dshProjectOpts = {
    dshProjectForVersion: v => (v === dshProjectVersion ? {version: v, platforms: ['windows', 'darwin'], artifacts: {...dshProjectHashes}} : undefined),
  };
  await write(path.join(resources, 'runtime/primary-runtime/dependencies/node/bin/node.exe'), 'Synthetic Node bytes; never executed.');
  return {root, resources, vendor, harness, destination: path.join(root, 'staged'), dshProject: {version: dshProjectVersion, artifacts: dshProjectHashes}, dshProjectOpts};
}

export async function linkDirectory(target, link) {
  await fs.mkdir(path.dirname(link), {recursive: true});
  await fs.symlink(target, link, process.platform === 'win32' ? 'junction' : 'dir');
}
