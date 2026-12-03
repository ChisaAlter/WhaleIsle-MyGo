import fs from 'node:fs';

const siblingURL = new URL('./host-provenance.json', import.meta.url);
const repoURL = new URL('../internal/hostprovenance/host-provenance.json', import.meta.url);

function loadProvenanceJSON() {
  const source = fs.existsSync(siblingURL) ? siblingURL : repoURL;
  return JSON.parse(fs.readFileSync(source, 'utf8'));
}

export const provenance = Object.freeze(loadProvenanceJSON());

const defaultSource = provenance.sourceBuilds.find(entry => entry.default) || provenance.sourceBuilds[0];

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

const sessionByVersion = new Map(provenance.sessionRuntimes.map(entry => [entry.version, entry]));
const sessionByCommit = new Map(provenance.sessionRuntimes.map(entry => [entry.commit, entry]));

export function sessionRuntimeForCommit(commit) {
  const entry = sessionByCommit.get(commit);
  return entry ? {buildProfile: entry.buildProfile, readinessGuard: entry.readinessGuard} : undefined;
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
