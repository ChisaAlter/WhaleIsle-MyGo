// Portless, read-only Project candidate. This is not a Host boot module.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { lstatSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { registerHooks, syncBuiltinESMExports } from 'node:module';
import { dirname, isAbsolute, join, relative, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import net from 'node:net';
import tls from 'node:tls';
import http from 'node:http';
import https from 'node:https';
import http2 from 'node:http2';
import dgram from 'node:dgram';

const referenceCommit = 'e06b372c7ecfbb69d0d2b15990ebff73658fb271';
const referenceManifest = '6993ff459f2bbb1409ed1f757619dc4c1afd94867109ed7b088c974e25c6a389';
const runtimeGraph = 'f804de6fb6fea9ed6f08bc4e29fa6e10587a4b1ee46db50282d2457f06ba70f8';
const capsulePaths = Object.freeze([
  'src/shared/secret.js',
  'vendor/dsh-project/package.json',
  'vendor/dsh-project/lib/files.js',
  'vendor/dsh-project/lib/http.js',
  'vendor/dsh-project/lib/memory-format.js',
  'vendor/dsh-project/lib/memory.js',
  'vendor/dsh-project/lib/schema.js',
  'vendor/dsh-project/lib/store.js',
  'vendor/dsh-shared/lib/managed-task-runtime.mjs',
  'vendor/dsh-shared/lib/path-guard.mjs',
  'vendor/dsh-shared/lib/secret.mjs',
]);
const projectUri = '/projects-api/projects';
const fixtureProject = 'p-offline-fixture';
const fixtureLead = 'session-offline-lead';
const json = data => JSON.parse(data.toString('utf8'));
const sha256 = data => createHash('sha256').update(data).digest('hex');

function inside(root, file) {
  const rel = relative(root, file);
  return rel !== '..' && !rel.startsWith('..' + sep) && !isAbsolute(rel);
}

function fileAt(root, name) {
  const file = join(root, name);
  if (!lstatSync(file).isFile() || !inside(root, realpathSync(file))) throw new Error('Unexpected fixture input: ' + name);
  return readFileSync(file);
}

function referenceFiles(reference) {
  const raw = fileAt(reference, 'WISLE-REFERENCE-MANIFEST.json');
  assert.equal(sha256(raw), referenceManifest, 'Reference manifest changed');
  const info = json(raw);
  assert.equal(info.commit, referenceCommit);
  const rows = new Map(info.files.map(row => [row.path, row.sha256]));
  return Object.fromEntries(capsulePaths.map(path => {
    const digest = rows.get(path);
    assert.match(digest, /^[a-f0-9]{64}$/, 'No pinned reference row: ' + path);
    return [path, digest];
  }));
}

function prepare(reference, temp) {
  const capsule = join(temp, 'capsule');
  const home = join(temp, 'profile');
  const workspace = join(temp, 'workspace');
  const dir = join(home, 'projects', fixtureProject);
  for (const [path, digest] of Object.entries(referenceFiles(reference))) {
    const data = fileAt(reference, path);
    assert.equal(sha256(data), digest, 'Reference file changed: ' + path);
    const output = join(capsule, path);
    mkdirSync(dirname(output), {recursive:true});
    writeFileSync(output, data, {flag:'wx'});
  }
  mkdirSync(dir, {recursive:true});
  mkdirSync(workspace);
  writeFileSync(join(dir, 'project.json'), JSON.stringify({
    version: 2, id: fixtureProject, name: 'Offline fixture', workspace,
    coordinatorSessionId: fixtureLead, paused: true, autonomy: 'manual',
    createdAt: 1, updatedAt: 1, tasks: [{id: 't-fixture', title: 'Queued', status: 'queued', approved: false}],
  }), {flag:'wx'});
}

function networkFence() {
  const deny = () => { throw new Error('Project fixture never opens a socket or loads environment configuration'); };
  net.Socket.prototype.connect = net.Server.prototype.listen = tls.connect = http.get = http.request = https.get = https.request = http2.connect = dgram.createSocket = deny;
  globalThis.fetch = process.loadEnvFile = deny;
  syncBuiltinESMExports();
}

function captureResponse() {
  return {
    statusCode: 0, headers: {}, body: '',
    writeHead(status, headers = {}) {
      this.statusCode = status; Object.assign(this.headers, headers);
    },
    setHeader(name, value) { this.headers[name.toLowerCase()] = value; },
    end(body = '') { this.body = String(body); },
  };
}

async function probe(reference, runtime, temp) {
  // This phase can neither modify its capsule/fixture nor start another
  // process. It uses the Connection module only, never Host/Project startup.
  assert.equal(process.permission.has('fs.write', temp), false, 'The Project probe must not have write access');
  assert.equal(process.permission.has('child'), false, 'The Project probe must not spawn children');
  const capsule = realpathSync(join(temp, 'capsule'));
  const home = realpathSync(join(temp, 'profile'));
  const workspace = realpathSync(join(temp, 'workspace'));
  const vendor = realpathSync(join(runtime, 'vendor'));
  const raw = fileAt(vendor, 'runtime-graph.json');
  assert.equal(sha256(raw), runtimeGraph, 'Runtime graph changed');
  const graph = json(raw);
  const hashes = referenceFiles(reference);
  for (const [file, digest] of Object.entries(hashes)) {
    assert.equal(sha256(fileAt(capsule, file)), digest, 'Changed capsule file: ' + file);
  }
  const old = 'dsh-project/package.json';
  const oldManifest = fileAt(vendor, old);
  assert.equal(sha256(oldManifest), graph.files[old]);
  assert.equal(json(oldManifest).version, '0.1.0');
  assert.equal(json(fileAt(capsule, 'vendor/dsh-project/package.json')).version, '0.2.0');

  networkFence();
  const loadedRuntime = new Set();
  const hooks = registerHooks({resolve(specifier, context, next) {
    const resolution = next(specifier, context);
    if (!resolution.url.startsWith('file:')) return resolution;
    const file = realpathSync(fileURLToPath(resolution.url));
    if (inside(capsule, file)) {
      const path = relative(capsule, file).split(sep).join('/');
      assert.ok(Object.hasOwn(hashes, path), 'Unlisted capsule import: ' + path);
    } else if (inside(vendor, file)) {
      const path = relative(vendor, file).split(sep).join('/');
      if (!loadedRuntime.has(path)) {
        assert.ok(Object.hasOwn(graph.files, path), 'Runtime import not in graph: ' + path);
        assert.equal(sha256(fileAt(vendor, path)), graph.files[path], 'Changed runtime import: ' + path);
        loadedRuntime.add(path);
      }
    } else {
      throw new Error('Import outside the candidate or verified runtime');
    }
    return resolution;
  }});
  try {
    const at = (root, path) => import(pathToFileURL(join(root, path)).href);
    const {Context} = await at(vendor, 'deepseek-harness/vendor/cordis/lib/index.js');
    const {apply: installConnection} = await at(vendor, 'deepseek-harness/packages/client/connection/lib/index.js');
    const {createProjectsHttpHandler} = await at(capsule, 'vendor/dsh-project/lib/http.js');
    const {createProjectStore} = await at(capsule, 'vendor/dsh-project/lib/store.js');
    const ctx = new Context();
    // The staged Connection owns the actual token exchange and cookie check.
    // Its single fixture signing record stays in RAM and never leaves the probe.
    let record;
    ctx.provide('credentials', {
      async modifyRecord(_key, update) {
        record = await update(record) ?? record;
        return record;
      },
    });
    const authority = '127.0.0.1:41452';
    await installConnection(ctx, {trustedHosts:[authority]});
    const connection = ctx.get('connection');
    const launch = new URL(connection.authenticatedUrl('http://' + authority + '/'));
    const exchange = captureResponse();
    connection.authorizeIndex({method:'GET', url:launch.pathname + launch.search, headers:{host:authority}}, exchange);
    assert.equal(exchange.statusCode, 303, 'Synthetic owner cookie exchange failed');
    const cookie = exchange.headers['set-cookie']?.split(';')[0];
    assert.ok(cookie);

    const frozen = 'projects/' + fixtureProject + '/project.json';
    const original = sha256(fileAt(home, frozen));
    const store = createProjectStore({home});
    // No startup recovery, ProjectService, tools, worker, memory index, detail
    // route or full Host startup. Expose exactly the stock list implementation.
    const stock = createProjectsHttpHandler(ctx, {listProjects: store.listProjects}, {requireConnection:true});
    async function ask(method, path, headers) {
      if (method !== 'GET') return {statusCode:405};
      if (path !== projectUri) return {statusCode:404};
      const response = captureResponse();
      await stock({method, url:path, headers}, response);
      return response;
    }
    const accepted = await ask('GET', projectUri, {host:authority,cookie});
    assert.equal(accepted.statusCode, 200);
    assert.equal(accepted.headers['cache-control'], 'no-store');
    const body = JSON.parse(accepted.body);
    assert.equal(body.projects.length, 1);
    const [project] = body.projects;
    assert.deepEqual(
      [project.id, project.name, project.workspace, project.coordinatorSessionId, project.paused, project.counts.queued],
      [fixtureProject, 'Offline fixture', workspace, fixtureLead, true, 1],
    );
    // The response is NOT the current MyGo pluginrpc list envelope.
    assert.equal(Object.hasOwn(body, 'type'), false);
    assert.equal(Object.hasOwn(body, 'available'), false);
    assert.equal(Object.hasOwn(project, 'canonicalWorkingDirectory'), false);
    const anonymous = await ask('GET', projectUri, {host:authority});
    assert.equal(anonymous.statusCode, 401);
    const mismatch = await ask('GET', projectUri, {host:authority, origin:'https://fixture-mismatch.invalid',cookie});
    assert.equal(mismatch.statusCode, 403);
    const write = await ask('POST', projectUri, {host:authority,cookie});
    assert.equal(write.statusCode, 405);
    const detail = await ask('GET', projectUri + '/' + fixtureProject, {host:authority,cookie});
    assert.equal(detail.statusCode, 404);
    assert.equal(sha256(fileAt(home, frozen)), original);
    stock.closeAllStreams();
    await ctx.fiber.dispose();
    return {offlineCandidatePassed:true, productReady:false, referenceCommit,
      capsuleFiles:capsulePaths.length, capsuleSha256:sha256(JSON.stringify(hashes)),
      stagedHost:'0.2.2-rc.5', stagedProject:'0.1.0', candidateProject:'0.2.0',
      verifiedRuntimeImports:loadedRuntime.size,
      admittedOwner:accepted.statusCode, noIdentity:anonymous.statusCode, originMismatch:mismatch.statusCode,
      writeUnavailable:write.statusCode, detailUnavailable:detail.statusCode, fixtureUnchanged:true,
      wire:'GET /projects-api/projects, list only; not the MyGo installed pluginrpc envelope'};
  } finally {
    hooks.deregister();
  }
}

try {
  assert.ok(process.permission, 'Run this fixture through its Windows PowerShell wrapper');
  assert.equal(process.version, 'v24.20.0');
  const [operation, reference, runtime, temp] = process.argv.slice(2);
  assert.equal(process.argv.length, 6);
  if (operation === 'assemble') prepare(realpathSync(reference), realpathSync(temp));
  else if (operation === 'probe') console.log(JSON.stringify(await probe(realpathSync(reference), realpathSync(runtime), realpathSync(temp)), null, 2));
  else throw new Error('Unrecognized offline fixture phase');
} catch (error) {
  console.error('Project offline candidate: ' + error.message);
  process.exitCode = 1;
}
