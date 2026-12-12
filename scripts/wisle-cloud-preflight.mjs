// Offline P01 release evidence. Deliberately not imported by MyGo or its Host.
import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { lstatSync, readdirSync, readFileSync, realpathSync } from 'node:fs';
import { registerHooks, syncBuiltinESMExports } from 'node:module';
import { isAbsolute, join, relative, sep } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import net from 'node:net';
import tls from 'node:tls';
import http from 'node:http';
import https from 'node:https';
import http2 from 'node:http2';
import dgram from 'node:dgram';

const json = file => JSON.parse(readFileSync(file, 'utf8'));
const hash = file => createHash('sha256').update(readFileSync(file)).digest('hex');
const inside = (root, file) => {
  const rel = relative(root, file);
  return rel !== '..' && !rel.startsWith('..' + sep) && !isAbsolute(rel);
};
function onlyFile(root, file) {
  const item = join(root, file);
  if (!lstatSync(item).isFile() || !inside(root, realpathSync(item))) {
    throw new Error('Unexpected offline input file: ' + file);
  }
  return item;
}
function expectedFile(root, rel, sha256) {
  if (hash(onlyFile(root, rel)) !== sha256) throw new Error('Unrecognized input: ' + rel);
}

function inputs(cloud, reference, runtime, pins) {
  expectedFile(cloud, 'package.json', pins.candidate.package);
  expectedFile(cloud, 'package-lock.json', pins.candidate.lock);
  expectedFile(cloud, 'node_modules/better-sqlite3/prebuilds/win32-x64.node', pins.candidate.sqlite);
  expectedFile(reference, 'WISLE-REFERENCE-MANIFEST.json', pins.reference.manifest);
  assert.equal(json(onlyFile(reference, 'WISLE-REFERENCE-MANIFEST.json')).commit, pins.reference.commit);
  for (const [path, digest] of Object.entries(pins.reference.host)) {
    expectedFile(reference, 'vendor/' + path, digest);
  }
  const lock = json(onlyFile(cloud, 'package-lock.json'));
  const dependencies = ['@typescript/typescript-win32-x64', 'typescript', 'better-sqlite3', 'drizzle-orm', 'hono', 'zod', 'jose', 'pg'];
  for (const dependency of dependencies) {
    const path = 'node_modules/' + dependency;
    const entry = lock.packages[path];
    assert.ok(entry?.integrity?.startsWith('sha512-'), 'Lock integrity absent: ' + dependency);
    assert.equal(json(onlyFile(cloud, path + '/package.json')).version, entry.version, 'Installed version does not match lock: ' + dependency);
  }
  const manifest = onlyFile(runtime, 'vendor/host-session-runtime.json');
  const graphPath = onlyFile(runtime, 'vendor/runtime-graph.json');
  const host = json(manifest);
  const graph = json(graphPath);
  assert.equal(host.cliVersion, pins.runtime.cliVersion);
  assert.equal(graph.schemaVersion, 1);
  // These are reference extension footprints, not permission to mount the
  // original plugin (its tool and credential hooks require separate review).
  const extension = Object.entries(pins.reference.host).map(([path, expected]) => {
    let digest = null;
    try { digest = hash(onlyFile(runtime, 'vendor/' + path)); }
    catch (err) { if (err.code !== 'ENOENT') throw err; }
    return {
      path, inFileGraph: Object.hasOwn(graph.files, path),
      recordedHostArtifact: Object.hasOwn(host.artifacts, path),
      presentOnDisk: digest !== null,
      matchesGraph: digest !== null && graph.files[path] === digest,
      matchesPinnedReference: digest === expected,
    };
  });
  const graphLinksToCloud = Object.entries(graph.links).filter(([path, link]) =>
    path.split('/').includes('dsh-cloud') || link?.target?.split('/').includes('dsh-cloud')).length;
  return {cloudVersion: lock.version, hostVersion: host.cliVersion, graphSha256: hash(graphPath),
    candidateSourceSha256: pins.candidate.source, referenceCommit: pins.reference.commit, extension, graphLinksToCloud};
}

function rebuildComparison(cloud, compiled) {
  let files = 0, identical = 0;
  const different = [];
  for (const entry of readdirSync(compiled, {recursive:true, withFileTypes:true})) {
    if (!entry.isFile() || !entry.name.endsWith('.js')) continue;
    const file = join(entry.parentPath, entry.name);
    const rel = relative(compiled, file);
    files++;
    try {
      if (hash(file) === hash(onlyFile(cloud, join('dist', rel)))) identical++;
      else different.push(rel.split(sep).join('/'));
    } catch (err) {
      if (err.code !== 'ENOENT') throw err;
      different.push(rel.split(sep).join('/'));
    }
  }
  assert.ok(files > 0, 'No compiler output');
  return {files, identical, different: different.sort()};
}

function fenceNetwork() {
  const deny = () => { throw new Error('P01 offline fixture cannot use the network or load environment files'); };
  net.Socket.prototype.connect = net.Server.prototype.listen = tls.connect = http.get = http.request = https.get = https.request = http2.connect = dgram.createSocket = deny;
  globalThis.fetch = process.loadEnvFile = deny;
  syncBuiltinESMExports();
}

async function runCandidate(cloud, compiled) {
  fenceNetwork();
  const dependencies = realpathSync(join(cloud, 'node_modules'));
  const dependencyAnchor = pathToFileURL(join(cloud, 'package.json')).href;
  // Resolve bare packages through the pinned installation, but never through
  // the existing dist. Relative modules must come from this fresh compilation.
  const hooks = registerHooks({resolve(specifier, context, next) {
    const fromCompiled = context.parentURL?.startsWith('file:') && inside(compiled, fileURLToPath(context.parentURL));
    const bare = !specifier.startsWith('.') && !specifier.includes(':') && !isAbsolute(specifier);
    const result = next(specifier, fromCompiled && bare ? {...context, parentURL: dependencyAnchor} : context);
    if (!result.url.startsWith('file:')) return result;
    const file = realpathSync(fileURLToPath(result.url));
    if (inside(compiled, file)) {
      const path = relative(compiled, file).split(sep).join('/');
      if (['app.js','server.js','config.js'].includes(path)) throw new Error('Server or runtime config is not part of this fixture');
    } else if (!inside(dependencies, file)) {
      throw new Error('Fixture dependency is not inside the compiled output or pinned local dependencies');
    }
    return result;
  }});
  try {
    const moduleAt = path => import(pathToFileURL(onlyFile(compiled,path)).href);
    const {createSqliteDatabase} = await moduleAt('db/index.js');
    const {IdentityService} = await moduleAt('modules/identity/service.js');
    const {AuthService} = await moduleAt('modules/auth/service.js');
    const {createRequireAuthMiddleware} = await moduleAt('modules/auth/middleware.js');
    const {createDeviceRoutes} = await moduleAt('modules/devices/routes.js');
    const {DevicesService} = await moduleAt('modules/devices/service.js');
    const {errorJson} = await moduleAt('shared/http.js');
    const {Hono} = await import(pathToFileURL(onlyFile(dependencies, 'hono/dist/index.js')).href);
    const db = createSqliteDatabase(':memory:');
    try {
      const identity = new IdentityService(db.db);
      const config = Object.freeze({
        serverId: 'preflight-synthetic', serverMode: 'self-hosted', displayName: 'Offline fixture',
        protocolVersion: '1.0', minClientVersion: '0.4.0', authMethods: ['password', 'pkce'], defaultModels: [],
        oauthAuthorizePath: '/auth/authorize', jwtSecret: randomBytes(32).toString('base64url'),
        jwtIssuer: 'wisle-cloud-preflight-fixture', accessTokenTtlSec: 60, refreshTokenTtlSec: 90,
        adminEmails: [],
      });
      const auth = new AuthService(config, db.db, identity);
      const discovery = auth.getServerInfo();
      assert.deepEqual([discovery.serverId,discovery.protocolVersion,discovery.minClientVersion,discovery.capabilities.deviceTunnel], ['preflight-synthetic','1.0','0.4.0',true]);
      assert.deepEqual(discovery.oauth.codeChallengeMethodsSupported, ['S256']);
      const fixturePassword = randomBytes(20).toString('base64url');
      const owner = await auth.registerWithPassword({username:'fixture-owner',email:'owner@fixture.invalid',password:fixturePassword});
      const outside = await auth.registerWithPassword({username:'fixture-outsider',email:'outside@fixture.invalid',password:fixturePassword});
      const devices = new DevicesService(config, db.db, identity);
      const router = new Hono();
      router.onError((err, c) => errorJson(c, err));
      router.route('/api/v1/devices', createDeviceRoutes(devices, createRequireAuthMiddleware(auth)));
      const request = (token, spaceId, input) => {
        const path = '/api/v1/devices' + (input ? '/register' : '?spaceId=' + encodeURIComponent(spaceId));
        const req = new Request('https://offline-fixture.invalid'+path, {
          method: input ? 'POST' : 'GET',
          headers: token ? { authorization: 'Bearer ' + token, 'content-type':'application/json' } : {},
          ...(input ? {body:JSON.stringify(input)} : {}),
        });
        return router.fetch(req);
      };
      const reg = (version, protocol = '1.0') => ({
        spaceId: owner.defaultSpace.id, name: 'Fixture desktop', platform:'win32', arch:'x64',
        clientVersion: version, protocolVersion:protocol, capabilities:[],
      });
      const old = await request(owner.accessToken, owner.defaultSpace.id, reg('0.2.9'));
      assert.equal(old.status, 426);
      assert.equal((await old.json()).error.code, 'DEVICE_VERSION_TOO_OLD');
      const incompatible = await request(owner.accessToken, owner.defaultSpace.id, reg('0.4.0', '2.0'));
      assert.equal(incompatible.status, 426);
      const created = await request(owner.accessToken, owner.defaultSpace.id, reg('0.4.0'));
      assert.equal(created.status, 201);
      const {deviceId}=(await created.json()).data;
      assert.ok(deviceId);
      const accepted = await request(owner.accessToken, owner.defaultSpace.id);
      assert.equal(accepted.status, 200);
      const {items} = (await accepted.json()).data;
      assert.equal(items.length, 1);
      assert.equal(items[0].deviceId, deviceId);
      assert.equal(items[0].spaceId, owner.defaultSpace.id);
      assert.equal(items[0].status, 'paired_offline');
      assert.equal(items[0].serverId, 'preflight-synthetic');
      assert.equal(Object.hasOwn(items[0], 'deviceSecret'), false);
      const denied = await request(outside.accessToken, owner.defaultSpace.id);
      assert.equal(denied.status, 403);
      assert.equal((await denied.json()).error.code, 'RBAC_SPACE_ACCESS_DENIED');
      const unauth = await request(null, owner.defaultSpace.id);
      assert.equal(unauth.status, 401);
      return {protocol: discovery.protocolVersion, minimumClient: discovery.minClientVersion,
        registered: created.status, deviceList: accepted.status, foreignSpace: denied.status,
        noIdentity: unauth.status, outdatedClient: old.status, mismatchedProtocol: incompatible.status};
    } finally {
      await db.close();
    }

  } finally {
    hooks.deregister();
  }
}

try {
  assert.ok(process.permission, 'Use the PowerShell wrapper to run under the Node permission model');
  assert.equal(process.platform, 'win32');
  assert.equal(process.arch, 'x64');
  assert.equal(process.version, 'v24.20.0');
  const paths = process.argv.slice(2);
  assert.equal(paths.length, 4);
  const [cloud, reference, runtime, compiled] = paths.map(path => realpathSync(path));
  const pins = json(fileURLToPath(new URL('./wisle-cloud-preflight-pins.json', import.meta.url)));
  const provenance = inputs(cloud, reference, runtime, pins);
  const comparisons = rebuildComparison(cloud, compiled);
  const readOnly = await runCandidate(cloud, compiled);
  console.log(JSON.stringify({
    offlineCandidatePassed: true, productReady: false, probeUsed: 'freshly-compiled-supplied-source',
    ...provenance, distComparison: comparisons, readOnly,
    blockers: [
      ...(provenance.extension.some(e => !e.matchesGraph || !e.recordedHostArtifact) ?
        ['cloud-extension-not-verified-in-sealed-runtime'] : []),
      ...(comparisons.different.length ? ['neighbor-dist-does-not-match-fresh-source'] : []),
      'no-approved-release-identity-or-instance', 'no-native-cloud-adapter-authorized',
    ],
  }, null, 2));
} catch (error) {
  console.error('P01 offline preflight: ' + error.message);
  process.exitCode = 1;
}
