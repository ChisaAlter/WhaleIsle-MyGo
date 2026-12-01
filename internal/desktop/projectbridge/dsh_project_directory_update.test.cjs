'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const {
  DIRECTORY_UPDATE_MODULE,
  installProjectDirectoryUpdate,
  patchProjectServiceDirectoryUpdate,
} = require('./source/main/dsh-project-directory-patch');

const modulePromise = import(pathToFileURL(path.join(__dirname, 'source/main/dsh-project-directory-update.js')).href);

function fixtureServiceSource() {
  return [
    "import { checkedRoot } from './files.js';",
    "import { ProjectQueue, queuePlugin } from './queue.js';",
    '',
    'export class ProjectService {',
    '  async command(endpoint, input = {}) {',
    "    if (endpoint === 'directory/check') return this.desktop('check-directory', { workingDirectory: required(input.workingDirectory, 'working directory', 32768) });",
    '    const project = this.project(input.projectId);',
    "    if (endpoint === 'rename') { const title = required(input.title, 'project title', 240); await this.serial(() => this.write(state => { const row = state.projects.find(item => item.id === project.id); row.title = title; row.updatedAt = Date.now(); })); const root = await this.coordinator(this.project(project.id)); root.session.append('session/presentation', { owner: 'project', title, workingDirectory: project.canonicalWorkingDirectory }); await this.ctx.sessions.flush(root.session); await this.notes(project.id); return { project: copy(this.project(project.id)) }; }",
    "    fail('unknown_command', 'This Project command is unavailable.');",
    '  }',
    '}',
    '',
  ].join('\n');
}

function makeService(options = {}) {
  const project = {
    id: 'project-fixture',
    title: 'Fixture',
    canonicalWorkingDirectory: '/old/project',
    directoryIdentity: '/old/project',
    coordinatorSessionId: 'lead-fixture',
    storageRoot: '/host/storage/project-fixture',
    lifecycle: 'ready',
    updatedAt: 10,
    ...(options.project || {}),
  };
  const otherProjects = options.otherProjects || [];
  const state = {
    revision: 1,
    projects: [project, ...otherProjects],
    workers: options.workers || [],
  };
  const calls = { desktop: [], writes: 0, appended: [], flushed: 0, notes: [] };
  const service = {
    archiving: options.archiving || new Set(),
    ctx: { sessions: { flush: async session => { calls.flushed++; assert.equal(session, rootSession); } } },
    state: () => state,
    project(id) {
      const row = state.projects.find(item => item.id === id);
      if (!row) { const error = new Error('Project does not exist.'); error.code = 'missing'; throw error; }
      return row;
    },
    async write(change) {
      calls.writes++;
      const next = structuredClone(state);
      change(next);
      next.revision++;
      state.projects = next.projects;
      state.workers = next.workers;
      state.revision = next.revision;
    },
    serial: work => work(),
    async desktop(action, payload) {
      calls.desktop.push([action, payload]);
      if (action === 'check-directory') return options.check || { ok: true, allowed: true };
      if (action === 'canonicalize') {
        if (options.canonicalizeError) throw options.canonicalizeError;
        return options.directory || { ok: true, canonicalPath: '/new/project', identity: '/new/project' };
      }
      throw new Error(`unexpected desktop action ${action}`);
    },
    async coordinator(row) {
      assert.equal(row.id, project.id);
      return { session: rootSession };
    },
    async notes(id) { calls.notes.push(id); },
  };
  const rootSession = {
    append(type, value) { calls.appended.push([type, value]); },
  };
  return { service, state, project, calls };
}

test('directory update writes Host project identity, presentation, flush and notes', async () => {
  const { updateProjectDirectory } = await modulePromise;
  const worker = { projectId: 'project-fixture', cwd: '/old/project/worker', phase: 'idle', directoryHeld: false };
  const fixture = makeService({ workers: [worker] });
  const result = await updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' });
  const row = fixture.state.projects[0];
  assert.equal(row.canonicalWorkingDirectory, '/new/project');
  assert.equal(row.directoryIdentity, '/new/project');
  assert.equal(row.storageRoot, '/host/storage/project-fixture');
  assert.ok(row.updatedAt > 10);
  assert.equal(worker.cwd, '/old/project/worker');
  assert.equal(fixture.calls.writes, 1);
  assert.deepEqual(fixture.calls.desktop, [
    ['check-directory', { workingDirectory: '/new/project' }],
    ['canonicalize', { workingDirectory: '/new/project' }],
  ]);
  assert.deepEqual(fixture.calls.appended, [['session/presentation', { owner: 'project', title: 'Fixture', workingDirectory: '/new/project' }]]);
  assert.equal(fixture.calls.flushed, 1);
  assert.deepEqual(fixture.calls.notes, ['project-fixture']);
  assert.equal(result.project.directoryIdentity, '/new/project');
  assert.notEqual(result.project, row);
});

test('directory update same identity is idempotent and does not write', async () => {
  const { updateProjectDirectory } = await modulePromise;
  const fixture = makeService({ project: { canonicalWorkingDirectory: '/new/project', directoryIdentity: '/new/project' } });
  const result = await updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' });
  assert.equal(result.project.directoryIdentity, '/new/project');
  assert.equal(fixture.calls.writes, 0);
  assert.equal(fixture.calls.appended.length, 0);
  assert.equal(fixture.calls.flushed, 0);
  assert.equal(fixture.calls.notes.length, 0);
});

test('directory update validates input and project existence', async () => {
  const { updateProjectDirectory } = await modulePromise;
  const fixture = makeService();
  await assert.rejects(updateProjectDirectory(fixture.service, { projectId: '', workingDirectory: '/new/project' }), /Invalid project identity/);
  await assert.rejects(updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: ' ' }), /Invalid working directory/);
  await assert.rejects(updateProjectDirectory(fixture.service, { projectId: 'missing-project', workingDirectory: '/new/project' }), /Project does not exist/);
  assert.equal(fixture.calls.desktop.length, 0);
});

test('directory update refuses inactive Project states without writing', async () => {
  const { updateProjectDirectory } = await modulePromise;
  for (const [name, mutate, code] of [
    ['archived lifecycle', fixture => { fixture.state.projects[0].lifecycle = 'archived'; }, 'archived'],
    ['archiving in progress', fixture => { fixture.service.archiving.add('project-fixture'); }, 'archived'],
    ['creation not ready', fixture => { fixture.state.projects[0].lifecycle = 'creating'; }, 'unavailable'],
  ]) {
    const fixture = makeService();
    mutate(fixture);
    await assert.rejects(
      updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' }),
      error => error.code === code,
      name,
    );
    assert.equal(fixture.calls.writes, 0, name);
    assert.equal(fixture.state.projects[0].canonicalWorkingDirectory, '/old/project', name);
  }
});

test('directory update maps refused directories and never canonicalizes them', async () => {
  const { updateProjectDirectory } = await modulePromise;
  for (const [reason, code] of [
    ['missing', 'directory_missing'],
    ['not-directory', 'directory_not_directory'],
    ['root', 'directory_root'],
    ['home', 'directory_home'],
    ['system-data', 'directory_system_data'],
    ['app-data', 'directory_app_data'],
    ['invented', 'directory_refused'],
  ]) {
    const fixture = makeService({ check: { ok: true, allowed: false, reason } });
    await assert.rejects(
      updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' }),
      error => error.code === code && error.message.length > 0,
      reason,
    );
    assert.deepEqual(fixture.calls.desktop, [['check-directory', { workingDirectory: '/new/project' }]], reason);
    assert.equal(fixture.calls.writes, 0, reason);
  }
});

test('directory update lets canonicalize failures surface without a write', async () => {
  const { updateProjectDirectory } = await modulePromise;
  const failure = new Error('workspace authority unavailable');
  const fixture = makeService({ canonicalizeError: failure });
  await assert.rejects(
    updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' }),
    error => error === failure,
  );
  assert.equal(fixture.calls.writes, 0);
  assert.equal(fixture.state.projects[0].canonicalWorkingDirectory, '/old/project');
});

test('directory update refuses an identity owned by another Project', async () => {
  const { updateProjectDirectory } = await modulePromise;
  const other = { id: 'project-other', directoryIdentity: '/new/project', lifecycle: 'ready' };
  const fixture = makeService({ otherProjects: [other] });
  await assert.rejects(
    updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' }),
    error => error.code === 'directory_in_use' && /Another Project already uses this directory/.test(error.message),
  );
  assert.equal(fixture.calls.writes, 0);
});

test('directory update refuses live workers but permits idle failed and stopped workers', async () => {
  const { updateProjectDirectory } = await modulePromise;
  for (const worker of [
    { phase: 'active' },
    { phase: 'provisioning' },
    { phase: 'stopping' },
    { phase: 'idle', directoryHeld: true },
  ]) {
    const fixture = makeService({ workers: [{ projectId: 'project-fixture', cwd: '/old/project/worker', ...worker }] });
    await assert.rejects(
      updateProjectDirectory(fixture.service, { projectId: 'project-fixture', workingDirectory: '/new/project' }),
      error => error.code === 'directory_busy' && /Stop background work before changing this Project directory/.test(error.message),
    );
    assert.equal(fixture.calls.writes, 0, JSON.stringify(worker));
  }
  const allowed = makeService({ workers: [
    { projectId: 'project-fixture', phase: 'idle', directoryHeld: false },
    { projectId: 'project-fixture', phase: 'failed', directoryHeld: false },
    { projectId: 'project-fixture', phase: 'stopped', directoryHeld: false },
    { projectId: 'project-other', phase: 'active', directoryHeld: true },
  ] });
  await updateProjectDirectory(allowed.service, { projectId: 'project-fixture', workingDirectory: '/new/project' });
  assert.equal(allowed.state.projects[0].directoryIdentity, '/new/project');
});

test('service patcher inserts the desktop update import and command at real anchors', () => {
  const source = fixtureServiceSource();
  const patch = patchProjectServiceDirectoryUpdate(source);
  assert.equal(patch.installed, true, patch.reason);
  assert.notEqual(patch.source, source);
  const queueImport = patch.source.indexOf("import { ProjectQueue, queuePlugin } from './queue.js';");
  const updateImport = patch.source.indexOf("import { updateProjectDirectory } from './dsh-project-directory-update.js';");
  assert.ok(queueImport >= 0 && updateImport > queueImport);
  assert.ok(patch.source.indexOf("endpoint === 'directory/update'") > patch.source.indexOf("endpoint === 'directory/check'"));
  assert.ok(patch.source.indexOf("endpoint === 'directory/update'") < patch.source.indexOf('const project = this.project(input.projectId);'));

  const again = patchProjectServiceDirectoryUpdate(patch.source);
  assert.equal(again.installed, true);
  assert.equal(again.alreadyPatched, true);
  assert.equal(again.source, patch.source);
});

test('service patcher fails closed without unique anchors or on a partial patch', () => {
  const valid = fixtureServiceSource();
  for (const source of [
    'export class ProjectService {}\n',
    valid.replace("import { ProjectQueue, queuePlugin } from './queue.js';\n", ''),
    valid.replace("    if (endpoint === 'directory/check') return this.desktop('check-directory', { workingDirectory: required(input.workingDirectory, 'working directory', 32768) });\n", ''),
    valid + valid,
  ]) {
    const patch = patchProjectServiceDirectoryUpdate(source);
    assert.equal(patch.installed, false);
    assert.equal(patch.source, source);
  }
  const partial = patchProjectServiceDirectoryUpdate(valid.replace('export class ProjectService {', "import { updateProjectDirectory } from './dsh-project-directory-update.js';\n\nexport class ProjectService {"));
  assert.equal(partial.installed, false);
  assert.equal(partial.reason, 'partial-directory-update-patch');
  assert.notEqual(partial.source, valid);
});

test('install copies the desktop module atomically and leaves unanchored service bytes unchanged', t => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'mygo-project-directory-patch-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const runtime = path.join(root, 'runtime');
  fs.mkdirSync(path.join(runtime, 'lib'), { recursive: true });
  const serviceFile = path.join(runtime, 'lib', 'service.js');
  const original = fixtureServiceSource();
  fs.writeFileSync(serviceFile, original);
  const moduleSource = fs.readFileSync(path.join(__dirname, 'source/main/dsh-project-directory-update.js'), 'utf8');

  const installed = installProjectDirectoryUpdate(runtime, moduleSource);
  assert.deepEqual(installed, { installed: true, alreadyPatched: false });
  assert.equal(fs.readFileSync(path.join(runtime, 'lib', DIRECTORY_UPDATE_MODULE), 'utf8'), moduleSource);
  assert.match(fs.readFileSync(serviceFile, 'utf8'), /endpoint === 'directory\/update'/);

  const unanchored = 'export class ProjectService {}\n';
  fs.writeFileSync(serviceFile, unanchored);
  const refused = installProjectDirectoryUpdate(runtime, moduleSource);
  assert.equal(refused.installed, false);
  assert.equal(fs.readFileSync(serviceFile, 'utf8'), unanchored);
});
