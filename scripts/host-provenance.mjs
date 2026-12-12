import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

const siblingURL = new URL('./host-provenance.json', import.meta.url);
const repoURL = new URL('../internal/hostprovenance/host-provenance.json', import.meta.url);

const hexSHA1 = /^[0-9a-f]{40}$/;
const hexSHA256 = /^[0-9a-f]{64}$/;

export const hostBuildArtifacts = Object.freeze([
  'deepseek-harness/apps/cli/lib/bin.js',
  'deepseek-harness/apps/web/dist/index.html',
  ...[
    'experimental/agent-team',
    'experimental/agent-team-profile',
    'experimental/tool-agent-team',
    'experimental/client-ui-agent-team',
    'client/ui-visual-replies',
    'api/session-controller',
  ].map(p => `deepseek-harness/packages/${p}/lib/index.js`),
  'deepseek-harness/packages/client/ui-visual-replies/lib/client.js',
  'dsh-project/lib/index.js',
  'dsh-project/lib/transport.js',
  'dsh-project/client/client.js',
]);

export const dshProjectArtifacts = Object.freeze([
  'package.json',
  'lib/index.js',
  'lib/service.js',
  'lib/presets.js',
  'lib/requirements.js',
  'lib/transport.js',
  'client/client.js',
]);

function assertNonEmptyString(value, label) {
  if (typeof value !== 'string' || !value.trim()) {
    throw new Error(`Invalid host provenance registry: missing ${label}`);
  }
}

function assertHexPattern(value, pattern, label) {
  if (typeof value !== 'string' || !pattern.test(value)) {
    throw new Error(`Invalid host provenance registry: invalid ${label}`);
  }
}

function assertNonEmptyStringArray(value, label) {
  if (!Array.isArray(value) || value.length === 0) {
    throw new Error(`Invalid host provenance registry: missing ${label}`);
  }
  for (const [idx, item] of value.entries()) {
    assertNonEmptyString(item, `${label}[${idx}]`);
  }
}

export function resolveProvenanceSource(existsSync = fs.existsSync) {
  const hasRepo = Boolean(existsSync(repoURL));
  const hasSibling = Boolean(existsSync(siblingURL));
  if (hasRepo && hasSibling) {
    throw new Error('Ambiguous host provenance registry: both repository manifest and sibling host-provenance.json exist');
  }
  if (hasRepo) {
    return repoURL;
  }
  if (hasSibling) {
    return siblingURL;
  }
  throw new Error('Missing host provenance registry: neither repository manifest nor sibling host-provenance.json exists');
}

export function validateProvenance(data) {
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    throw new Error('Invalid host provenance registry: root must be an object');
  }
  if (data.schemaVersion !== 1) {
    throw new Error(`Unsupported host provenance schemaVersion: ${data.schemaVersion}`);
  }
  assertNonEmptyString(data.upstreamRepo, 'upstreamRepo');
  if (!data.readinessGuards || typeof data.readinessGuards !== 'object') {
    throw new Error('Invalid host provenance registry: missing readinessGuards');
  }
  assertNonEmptyString(data.readinessGuards.sourceBuild, 'readinessGuards.sourceBuild');
  assertNonEmptyString(data.readinessGuards.sessionRuntime, 'readinessGuards.sessionRuntime');
  if (!Array.isArray(data.sourceBuilds) || data.sourceBuilds.length === 0) {
    throw new Error('Invalid host provenance registry: missing sourceBuilds');
  }
  const sourceIds = new Set();
  const sourceCommits = new Set();
  let defaultCount = 0;
  for (const [i, entry] of data.sourceBuilds.entries()) {
    if (!entry || typeof entry !== 'object') {
      throw new Error(`Invalid host provenance sourceBuilds[${i}]`);
    }
    assertNonEmptyString(entry.id, `sourceBuilds[${i}].id`);
    if (sourceIds.has(entry.id)) {
      throw new Error(`Duplicate sourceBuilds id in host provenance registry: ${entry.id}`);
    }
    sourceIds.add(entry.id);
    assertHexPattern(entry.commit, hexSHA1, `sourceBuilds[${i}].commit`);
    if (sourceCommits.has(entry.commit)) {
      throw new Error(`Duplicate sourceBuilds commit in host provenance registry: ${entry.commit}`);
    }
    sourceCommits.add(entry.commit);
    assertNonEmptyString(entry.readinessGuard, `sourceBuilds[${i}].readinessGuard`);
    assertHexPattern(entry.readinessPatchSHA256, hexSHA256, `sourceBuilds[${i}].readinessPatchSHA256`);
    assertHexPattern(entry.readinessSourceSHA256, hexSHA256, `sourceBuilds[${i}].readinessSourceSHA256`);
    assertNonEmptyStringArray(entry.platforms, `sourceBuilds[${i}].platforms`);
    if (entry.default !== undefined && typeof entry.default !== 'boolean') {
      throw new Error(`Invalid host provenance sourceBuilds[${i}].default`);
    }
    if (entry.default === true) {
      defaultCount++;
    }
  }
  if (defaultCount !== 1) {
    throw new Error(`Host provenance registry must mark exactly one default source build, found ${defaultCount}`);
  }
  if (!Array.isArray(data.sessionRuntimes) || data.sessionRuntimes.length === 0) {
    throw new Error('Invalid host provenance registry: missing sessionRuntimes');
  }
  const rtVersions = new Set();
  const rtCommits = new Set();
  const rtProfiles = new Set();
  const rtRefs = new Set();
  for (const [i, entry] of data.sessionRuntimes.entries()) {
    if (!entry || typeof entry !== 'object') {
      throw new Error(`Invalid host provenance sessionRuntimes[${i}]`);
    }
    assertNonEmptyString(entry.version, `sessionRuntimes[${i}].version`);
    assertNonEmptyString(entry.ref, `sessionRuntimes[${i}].ref`);
    assertHexPattern(entry.commit, hexSHA1, `sessionRuntimes[${i}].commit`);
    if (rtVersions.has(entry.version)) {
      throw new Error(`Duplicate sessionRuntimes version in host provenance registry: ${entry.version}`);
    }
    if (rtCommits.has(entry.commit)) {
      throw new Error(`Duplicate sessionRuntimes commit in host provenance registry: ${entry.commit}`);
    }
    if (sourceCommits.has(entry.commit)) {
      throw new Error(`Commit overlaps sourceBuilds and sessionRuntimes in host provenance registry: ${entry.commit}`);
    }
    assertNonEmptyString(entry.buildProfile, `sessionRuntimes[${i}].buildProfile`);
    if (rtProfiles.has(entry.buildProfile)) {
      throw new Error(`Duplicate sessionRuntimes buildProfile in host provenance registry: ${entry.buildProfile}`);
    }
    if (rtRefs.has(entry.ref)) {
      throw new Error(`Duplicate sessionRuntimes ref in host provenance registry: ${entry.ref}`);
    }
    rtVersions.add(entry.version);
    rtCommits.add(entry.commit);
    rtProfiles.add(entry.buildProfile);
    rtRefs.add(entry.ref);
    assertNonEmptyString(entry.readinessGuard, `sessionRuntimes[${i}].readinessGuard`);
    assertNonEmptyStringArray(entry.platforms, `sessionRuntimes[${i}].platforms`);
    if (!entry.safety || typeof entry.safety !== 'object') {
      throw new Error(`Invalid host provenance sessionRuntimes[${i}].safety`);
    }
    if (entry.safety.id !== entry.readinessGuard) {
      throw new Error(`Mismatched sessionRuntimes[${i}].safety.id: ${entry.safety.id}`);
    }
    assertHexPattern(entry.safety.baseSHA256, hexSHA256, `sessionRuntimes[${i}].safety.baseSHA256`);
    assertHexPattern(entry.safety.patchSHA256, hexSHA256, `sessionRuntimes[${i}].safety.patchSHA256`);
    assertHexPattern(entry.safety.outputSHA256, hexSHA256, `sessionRuntimes[${i}].safety.outputSHA256`);
  }
  if (!Array.isArray(data.dshProjects) || data.dshProjects.length === 0) {
    throw new Error('Invalid host provenance registry: missing dshProjects');
  }
  const projectVersions = new Set();
  for (const [i, entry] of data.dshProjects.entries()) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
      throw new Error(`Invalid host provenance dshProjects[${i}]`);
    }
    assertNonEmptyString(entry.version, `dshProjects[${i}].version`);
    if (projectVersions.has(entry.version)) {
      throw new Error(`Duplicate dshProjects version in host provenance registry: ${entry.version}`);
    }
    projectVersions.add(entry.version);
    assertNonEmptyStringArray(entry.platforms, `dshProjects[${i}].platforms`);
    if (!entry.artifacts || typeof entry.artifacts !== 'object' || Array.isArray(entry.artifacts)) {
      throw new Error(`Invalid host provenance dshProjects[${i}].artifacts`);
    }
    const keys = Object.keys(entry.artifacts);
    if (keys.length !== dshProjectArtifacts.length) {
      throw new Error(`Invalid host provenance dshProjects[${i}].artifacts: unexpected artifact count`);
    }
    for (const rel of dshProjectArtifacts) {
      assertHexPattern(entry.artifacts[rel], hexSHA256, `dshProjects[${i}].artifacts[${rel}]`);
    }
  }
  return data;
}

function loadProvenanceJSON() {
  const source = resolveProvenanceSource();
  return validateProvenance(JSON.parse(fs.readFileSync(source, 'utf8')));
}

export const provenance = Object.freeze(loadProvenanceJSON());

const defaultSource = provenance.sourceBuilds.find(entry => entry.default === true);
if (!defaultSource) {
  throw new Error('Host provenance registry has no default source build');
}

export const upstreamRepo = provenance.upstreamRepo;
export const sourceBuildGuard = provenance.readinessGuards.sourceBuild;
export const sessionRuntimeGuard = provenance.readinessGuards.sessionRuntime;
export const defaultSourceCommit = defaultSource.commit;
export const supportedSourceCommits = Object.freeze(provenance.sourceBuilds.map(entry => entry.commit));
export const sessionRuntimePins = Object.freeze(
  provenance.sessionRuntimes.map(entry =>
    Object.freeze({
      repo: provenance.upstreamRepo,
      ref: entry.ref,
      sha: entry.commit,
      npm: entry.version,
    }),
  ),
);

export const dshProjectPins = Object.freeze(
  provenance.dshProjects.map(entry =>
    Object.freeze({
      version: entry.version,
      platforms: Object.freeze([...entry.platforms]),
      artifacts: Object.freeze({...entry.artifacts}),
    }),
  ),
);

const sourceByCommit = new Map(provenance.sourceBuilds.map(entry => [entry.commit, entry]));
const sessionByVersion = new Map(provenance.sessionRuntimes.map(entry => [entry.version, entry]));
const sessionByCommit = new Map(provenance.sessionRuntimes.map(entry => [entry.commit, entry]));
const dshProjectByVersion = new Map(provenance.dshProjects.map(entry => [entry.version, entry]));

export function sourceBuildForCommit(commit) {
  const entry = sourceByCommit.get(commit);
  return entry
    ? {
        id: entry.id,
        commit: entry.commit,
        readinessGuard: entry.readinessGuard,
        readinessPatchSHA256: entry.readinessPatchSHA256,
        readinessSourceSHA256: entry.readinessSourceSHA256,
        platforms: [...entry.platforms],
      }
    : undefined;
}

export function sessionRuntimeForCommit(commit) {
  const entry = sessionByCommit.get(commit);
  return entry
    ? {
        buildProfile: entry.buildProfile,
        readinessGuard: entry.readinessGuard,
        platforms: [...entry.platforms],
        safety: {...entry.safety},
      }
    : undefined;
}

export function installedProfileForCommit(commit) {
  return sessionByCommit.get(commit)?.buildProfile;
}

export function buildProfileForVersion(version) {
  return sessionByVersion.get(version)?.buildProfile;
}

export function extraAdmissionTypesFor(version) {
  return [...(sessionByVersion.get(version)?.extraEventTypes ?? [])];
}

export function safetyHashesForVersion(version) {
  const entry = sessionByVersion.get(version);
  return entry ? {...entry.safety} : undefined;
}

export function dshProjectForVersion(version) {
  const entry = dshProjectByVersion.get(version);
  return entry
    ? {
        version: entry.version,
        platforms: [...entry.platforms],
        artifacts: {...entry.artifacts},
      }
    : undefined;
}

function sha256File(filePath) {
  return crypto.createHash('sha256').update(fs.readFileSync(filePath)).digest('hex');
}

function regularFileInside(rootReal, ...segments) {
  const target = path.join(rootReal, ...segments);
  const st = fs.lstatSync(target, {throwIfNoEntry: false});
  if (!st?.isFile()) {
    return null;
  }
  const real = fs.realpathSync(target);
  const rel = path.relative(rootReal, real);
  if (!rel || rel === '..' || rel.startsWith('..' + path.sep) || path.isAbsolute(rel)) {
    return null;
  }
  return real;
}

export function verifyDshProject(vendorDir, expectedManifest, opts = {}) {
  const resolvePin = opts.dshProjectForVersion || dshProjectForVersion;
  const requireManifest = expectedManifest !== null;
  const vendorReal = fs.realpathSync(path.resolve(vendorDir));
  const pkgPath = regularFileInside(vendorReal, 'dsh-project', 'package.json');
  if (!pkgPath) {
    throw new Error('Staged dsh-project artifact missing: dsh-project/package.json');
  }
  let pkg;
  try {
    pkg = JSON.parse(fs.readFileSync(pkgPath, 'utf8'));
  } catch (error) {
    throw new Error(`Invalid dsh-project/package.json: ${error.message}`);
  }
  if (typeof pkg?.version !== 'string' || !pkg.version.trim()) {
    throw new Error('Staged dsh-project/package.json is missing version');
  }
  const version = pkg.version;
  const pin = resolvePin(version);
  if (!pin || typeof pin !== 'object' || !pin.artifacts || typeof pin.artifacts !== 'object') {
    throw new Error(`Unsupported dsh-project version: ${version}`);
  }
  if (requireManifest) {
    if (!expectedManifest || typeof expectedManifest !== 'object' || Array.isArray(expectedManifest)) {
      throw new Error('Staged manifest is missing dsh-project provenance record');
    }
    if (expectedManifest.version !== version) {
      throw new Error(`Staged dsh-project version mismatch: manifest=${expectedManifest.version}, package=${version}`);
    }
    if (
      !expectedManifest.artifacts ||
      typeof expectedManifest.artifacts !== 'object' ||
      Array.isArray(expectedManifest.artifacts) ||
      Object.keys(expectedManifest.artifacts).length !== dshProjectArtifacts.length
    ) {
      throw new Error('Staged manifest dsh-project artifact hashes are incomplete');
    }
  }
  const artifacts = {};
  for (const rel of dshProjectArtifacts) {
    const filePath = regularFileInside(vendorReal, 'dsh-project', ...rel.split('/'));
    if (!filePath) {
      throw new Error(`Staged dsh-project artifact missing: dsh-project/${rel}`);
    }
    const actual = sha256File(filePath);
    if (pin.artifacts[rel] !== actual) {
      throw new Error(`Staged dsh-project artifact hash mismatch: dsh-project/${rel}`);
    }
    if (requireManifest) {
      const recorded = expectedManifest.artifacts[rel];
      if (typeof recorded !== 'string' || !hexSHA256.test(recorded) || recorded !== actual) {
        throw new Error(`Staged dsh-project manifest hash mismatch: dsh-project/${rel}`);
      }
    }
    artifacts[rel] = actual;
  }
  return {version, artifacts};
}

export function assertPinnedSourceBuild(sourceCommit, safetyPatch) {
  const sourcePin = sourceBuildForCommit(sourceCommit);
  if (!sourcePin) {
    throw new Error('Unsupported current Host build provenance');
  }
  if (
    safetyPatch?.id !== sourcePin.readinessGuard ||
    safetyPatch?.patchSHA256 !== sourcePin.readinessPatchSHA256 ||
    safetyPatch?.sourceSHA256 !== sourcePin.readinessSourceSHA256
  ) {
    throw new Error('Current Host build is missing the matching visual readiness safety patch');
  }
  return sourcePin;
}
