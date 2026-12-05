// Build/staging utilities only. Never import the daemon or create a device identity.
import fs from 'node:fs';
import os from 'node:os';
import {prepare as prepareOfflineWindows} from './offline-windows-runtime.mjs';
import path from 'node:path';
import crypto from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import {spawn, spawnSync} from 'node:child_process';
import {Worker} from 'node:worker_threads';
import {inventoryGraph, verifyGraph, safeChild, inside} from './session-runtime-graph.mjs';

export const shellFiles = [
  'src/main/dshd-remote.js', 'src/main/dshd-daemon-runner.mjs',
  'src/main/dshd-daemon-hooks.mjs', 'src/main/mobile-web-server.js',
  'src/main/mobile-web.js', 'src/main/dshd-git-tunnel.js', 'src/main/dshd-git-dispatch.js',
  ...['official-deepseek-env', 'lan', 'offer', 'dshd-host-tunnel', 'dshd-mux-sse'].map(n => `src/shared/${n}.js`),
];
const server = 'vendor/chisacode-remote/node_modules/@chisacode/server/dist/server/server/';
export const sourceAssets = ['vendor/chisacode-remote/packages/server/src/server/speech/providers/local/sherpa/assets/silero_vad.onnx'];
export const required = [
  ...shellFiles, 'node/node.exe', 'mobile/web/index.html',
  'mobile/web/chisacode/daemon-client.bundle.js',
  ...['exports', 'pairing-offer', 'relay-device-credential-store', 'relay-pairing-link-store'].map(n => `${server}${n}.js`),
  'vendor/chisacode-remote/node_modules/@chisacode/protocol/dist/connection-offer.js',
  'vendor/chisacode-remote/node_modules/@chisacode/relay/dist/e2ee.js',
  'vendor/chisacode-remote/node_modules/better-sqlite3/build/Release/better_sqlite3.node',
  'vendor/chisacode-remote/LICENSE', 'vendor/chisacode-remote/NOTICE',
  'vendor/deepseek-harness/apps/cli/lib/bin.js',
  `${server}speech/providers/local/sherpa/assets/silero_vad.onnx`,
  ...['dsh-llm-deepseek','dsh-sandbox-local','dsh-sandbox-policy','dsh-subprocess-local','dsh-bash-sandbox','dsh-user-approval','dsh-fs-sandbox','dsh-fs-observation-policy','dsh-tool-fs','dsh-token-meter','dsh-compaction-basic','dsh-repeat-tool-reminder'].map(n => `vendor/deepseek-harness/node_modules/@deepseek-ai/${n}/lib/index.js`),
];
const assetPin = JSON.parse(fs.readFileSync(new URL('./mobile-runtime-assets.json', import.meta.url))).sileroVad;
const nodeRelative = platform => platform === 'win32' ? 'node.exe' : 'bin/node';
const installedHostVersions = {'installed-rc2': '0.2.1-rc.2', 'installed-rc4': '0.2.1-rc.4', 'installed-0.2.2-rc.2': '0.2.2-rc.2', 'installed-0.2.2-rc.5': '0.2.2-rc.5'};
const platformRequired = platform => required.map(f => f === 'node/node.exe' ? `node/${nodeRelative(platform)}` : f);
function supportedPlatform(platform) { if (!['win32','linux','darwin'].includes(platform)) throw new Error(`Unsupported mobile build platform: ${platform}`); }
const repoRootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const WORK_OWNERSHIP_MARKER = '.whaleisle-mobile-runtime-work.json';
const STAGE_TX_OWNER = 'whaleisle-mobile-stage';
const STAGE_CANDIDATE_MARKER = '.whaleisle-stage-candidate.json';
const STAGE_BACKUP_CLEANUP_MARKER = '.whaleisle-stage-cleanup.json';
function getUpstreamProtectedRoots() {
  const roots = [
    path.join(repoRootDir, 'reference', 'electron'),
    path.join(repoRootDir, 'runtime', 'vendor', 'deepseek-harness'),
    path.resolve(repoRootDir, '..', 'Deepseek-Harness-Desktop'),
  ];
  if (process.platform === 'win32') {
    roots.push('C:\\AI\\Deepseek-Harness-Desktop');
  }
  if (path.basename(path.dirname(repoRootDir)).toLowerCase() === 'wt') {
    roots.push(path.resolve(repoRootDir, '..', '..', 'Deepseek-Harness-Desktop'));
  }
  for (const envKey of ['WHALEISLE_ELECTRON_SOURCE', 'WHALEISLE_CURRENT_ELECTRON_SOURCE']) {
    const val = process.env[envKey];
    if (typeof val === 'string' && val.trim()) roots.push(val.trim());
  }
  return roots;
}
function getWorkProtectedRoots() {
  return [
    ...getUpstreamProtectedRoots(),
    path.join(repoRootDir, 'runtime', 'vendor', 'dshd-remote'),
    path.join(repoRootDir, 'runtime', 'vendor', 'dshd-remote.staging'),
  ];
}
function stripWinExtendedPrefix(p) {
  if (process.platform !== 'win32') return p;
  if (/^\\\\\?\\UNC\\[^\\]+\\[^\\]+/i.test(p)) return '\\\\' + p.slice(8);
  if (/^\\\\\?\\[A-Za-z]:\\/.test(p)) return p.slice(4);
  if (/^(?:\\\\\?\\|\\\\\.\\|\\\?\?\\)/i.test(p)) {
    throw new Error(`Refusing unresolved Windows namespace path: ${p}`);
  }
  return p;
}
function normalizeSafePath(rawPath, label) {
  if (typeof rawPath !== 'string' || !rawPath.trim()) {
    throw new Error(`${label} must be specified`);
  }
  if (rawPath.includes('\0')) {
    throw new Error(`Invalid null byte in ${label}`);
  }
  let candidate = rawPath;
  if (process.platform === 'win32') {
    const winForm = rawPath.replace(/\//g, '\\');
    if (/^(?:\\\?\?\\|\\\\\.\\)/i.test(winForm)) {
      throw new Error(`Refusing unsupported Windows device namespace for ${label}: ${rawPath}`);
    }
    if (winForm.startsWith('\\\\?\\')) {
      if (/^\\\\\?\\UNC\\[^\\]+\\[^\\]+/i.test(winForm)) {
        candidate = '\\\\' + winForm.slice(8);
      } else if (/^\\\\\?\\[A-Za-z]:\\/.test(winForm)) {
        candidate = winForm.slice(4);
      } else {
        throw new Error(`Refusing unsupported Windows extended namespace for ${label}: ${rawPath}`);
      }
    } else if (/^[A-Za-z]:(?:$|[^\\])/.test(winForm)) {
      throw new Error(`Refusing drive-relative Windows path for ${label}: ${rawPath}`);
    }
  }
  return stripWinExtendedPrefix(path.resolve(candidate));
}
function realpathNative(resolvedPath) {
  const realFn = typeof fs.realpathSync.native === 'function' ? fs.realpathSync.native : fs.realpathSync;
  return stripWinExtendedPrefix(realFn(resolvedPath));
}
export function resolveNonSymlinkCanonicalPath(targetPath) {
  const abs = stripWinExtendedPrefix(path.resolve(targetPath));
  if (process.platform !== 'win32') return abs;
  const fsRoot = stripWinExtendedPrefix(path.parse(abs).root);
  const rel = path.relative(fsRoot, abs);
  if (!rel) return fsRoot;
  const segs = rel.split(path.sep).filter((s) => s && s !== '.');
  let cur = fsRoot;
  let lastCleanPrefix = fsRoot;
  let cleanCount = 0;
  for (let i = 0; i < segs.length; i += 1) {
    const next = path.join(cur, segs[i]);
    let st;
    try {
      st = fs.lstatSync(next, { throwIfNoEntry: false });
    } catch {
      break;
    }
    if (!st || st.isSymbolicLink()) break;
    cur = next;
    lastCleanPrefix = next;
    cleanCount = i + 1;
  }
  if (cleanCount === 0) return abs;
  const realPrefix = realpathNative(lastCleanPrefix);
  const tail = segs.slice(cleanCount);
  return tail.length ? path.join(realPrefix, ...tail) : realPrefix;
}
function realOrAncestor(resolvedAbs) {
  const tail = [];
  let cur = resolvedAbs;
  while (!fs.existsSync(cur)) {
    const parent = path.dirname(cur);
    if (parent === cur) return resolvedAbs;
    tail.unshift(path.basename(cur));
    cur = parent;
  }
  const realCur = realpathNative(cur);
  return tail.length ? path.join(realCur, ...tail) : realCur;
}
function sameOrInsidePath(root, target) {
  const a = process.platform === 'win32' ? root.toLowerCase() : root;
  const b = process.platform === 'win32' ? target.toLowerCase() : target;
  const rel = path.relative(a, b);
  return rel === '' || (!path.isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + path.sep));
}
function assertDisjointWorkRoot(source, work, workLabel = 'Work directory') {
  const lowerLabel = workLabel.toLowerCase();
  const resolvedSource = normalizeSafePath(source, 'Source directory');
  const resolvedWork = normalizeSafePath(work, workLabel);
  const st = fs.lstatSync(resolvedWork, {throwIfNoEntry: false});
  if (st && st.isSymbolicLink()) throw new Error(`Refusing symbolic-link or junction ${lowerLabel}: ${work}`);
  const sourceReal = realOrAncestor(resolvedSource);
  const workReal = realOrAncestor(resolvedWork);
  if (workReal === stripWinExtendedPrefix(path.parse(workReal).root)) throw new Error(`Refusing filesystem root as ${lowerLabel}`);
  const realSt = fs.lstatSync(workReal, {throwIfNoEntry: false});
  if (realSt && realSt.isSymbolicLink()) throw new Error(`Refusing symbolic-link or junction ${lowerLabel}: ${work}`);
  const srcStat = fs.statSync(sourceReal, {throwIfNoEntry: false, bigint: true});
  const workStat = fs.statSync(workReal, {throwIfNoEntry: false, bigint: true});
  if (srcStat && workStat && srcStat.ino !== 0n && srcStat.dev === workStat.dev && srcStat.ino === workStat.ino) {
    throw new Error(`${workLabel} must be disjoint from source tree: ${work}`);
  }
  if (sameOrInsidePath(sourceReal, workReal) || sameOrInsidePath(workReal, sourceReal)) {
    throw new Error(`${workLabel} must be disjoint from source tree: ${work}`);
  }
  return workReal;
}
const sha = p => crypto.createHash('sha256').update(fs.readFileSync(p)).digest('hex');
function assertFiles(root, files) {
  const rootReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(root)));
  for (const f of files) {
    const target = safeChild(rootReal, f);
    if (!fs.statSync(target, {throwIfNoEntry: false})?.isFile()) {
      throw new Error(`Mobile runtime resource missing: ${f}`);
    }
    if (!sameOrInsidePath(rootReal, realOrAncestor(target))) {
      throw new Error(`Mobile runtime resource escapes source tree: ${f}`);
    }
  }
}
function assertNoSymlinkEscapeInAncestors(rootReal, targetPath) {
  const bound = resolveNonSymlinkCanonicalPath(rootReal);
  const target = resolveNonSymlinkCanonicalPath(targetPath);
  if (!sameOrInsidePath(bound, target)) {
    throw new Error(`Target escapes root boundary (${bound}): ${targetPath}`);
  }
  const boundSt = fs.lstatSync(bound, {throwIfNoEntry: false});
  if (boundSt && boundSt.isSymbolicLink()) {
    throw new Error(`Refusing symbolic-link or junction root: ${bound}`);
  }
  const rel = path.relative(bound, target);
  if (!rel) return;
  let cur = bound;
  for (const seg of rel.split(path.sep)) {
    if (!seg || seg === '.') continue;
    cur = path.join(cur, seg);
    const st = fs.lstatSync(cur, {throwIfNoEntry: false});
    if (!st) break;
    if (st.isSymbolicLink()) {
      throw new Error(`Refusing symbolic-link ancestor along target path: ${cur}`);
    }
  }
}
function isHexSHA256(value) {
  return typeof value === 'string' && /^[0-9a-f]{64}$/i.test(value);
}
function sameResolvedPath(a, b) {
  return process.platform === 'win32'
    ? path.resolve(a).toLowerCase() === path.resolve(b).toLowerCase()
    : path.resolve(a) === path.resolve(b);
}
const OS_HANDLE_LOCK_WORKER = `
const net = require('node:net');
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { workerData, parentPort } = require('node:worker_threads');

const ctrl = new Int32Array(workerData.sab);
const errBytes = new Uint8Array(workerData.errSab);

function notifyWithError(err) {
  const encoded = Buffer.from(String(err && err.message ? err.message : err), 'utf8');
  const len = Math.min(encoded.length, errBytes.length);
  errBytes.set(encoded.subarray(0, len), 0);
  Atomics.store(ctrl, 3, len);
  Atomics.store(ctrl, 0, 3);
  Atomics.notify(ctrl, 0);
}

try {
  const deadline = Date.now() + workerData.timeoutMs;
  if (process.platform === 'win32' || process.platform === 'linux') {
    const listenSpec = { path: workerData.ipcPath, exclusive: true };
    const tryListen = () => {
      const server = net.createServer();
      server.once('error', (err) => {
        if (err && (err.code === 'EADDRINUSE' || err.code === 'EACCES')) {
          if (Date.now() >= deadline) {
            Atomics.store(ctrl, 0, 2);
            Atomics.notify(ctrl, 0);
            process.exit(0);
          }
          setTimeout(tryListen, 15);
          return;
        }
        notifyWithError(err);
        process.exit(0);
      });
      server.listen(listenSpec, () => {
        Atomics.store(ctrl, 0, 1);
        Atomics.notify(ctrl, 0);
        parentPort.once('message', () => {
          server.close(() => {
            Atomics.store(ctrl, 2, 1);
            Atomics.notify(ctrl, 2);
            process.exit(0);
          });
        });
      });
    };
    tryListen();
  } else {
    fs.mkdirSync(path.dirname(workerData.lockPath), { recursive: true });
    const tryFlock = () => {
      const pyScript = 'import fcntl,os,sys; fd=os.open(sys.argv[1],os.O_CREAT|os.O_RDWR,0o644);\\ntry:\\n fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)\\nexcept BlockingIOError:\\n sys.exit(42)\\nsys.stdout.write("OK\\\\n"); sys.stdout.flush(); sys.stdin.read()';
      const perlScript = 'use Fcntl qw(:flock); open(my $fh, "+>>", $ARGV[0]) or die $!; flock($fh, LOCK_EX|LOCK_NB) or exit 42; $|=1; print "OK\\n"; local $/; <STDIN>;';
      const tryLang = (cmd, args, onMissing) => {
        const child = spawn(cmd, args, { stdio: ['pipe', 'pipe', 'pipe'] });
        let out = '';
        let errOut = '';
        let settled = false;
        child.once('error', (err) => {
          if (settled) return;
          settled = true;
          if (err && err.code === 'ENOENT' && onMissing) return onMissing();
          notifyWithError(err);
          process.exit(0);
        });
        child.stdout.on('data', (chunk) => {
          out += chunk.toString('utf8');
          if (!settled && out.includes('OK')) {
            settled = true;
            Atomics.store(ctrl, 0, 1);
            Atomics.notify(ctrl, 0);
            parentPort.once('message', () => {
              try { child.stdin.end(); } catch {}
              child.once('exit', () => {
                Atomics.store(ctrl, 2, 1);
                Atomics.notify(ctrl, 2);
                process.exit(0);
              });
            });
          }
        });
        child.stderr.on('data', (chunk) => { errOut += chunk.toString('utf8'); });
        child.once('exit', (code) => {
          if (settled) return;
          settled = true;
          if (code === 42) {
            if (Date.now() >= deadline) {
              Atomics.store(ctrl, 0, 2);
              Atomics.notify(ctrl, 0);
              process.exit(0);
            }
            setTimeout(tryFlock, 15);
            return;
          }
          notifyWithError(new Error(errOut.trim() || ('flock helper exited with code ' + code)));
          process.exit(0);
        });
      };
      tryLang('perl', ['-e', perlScript, workerData.lockPath], () => {
        tryLang('python3', ['-c', pyScript, workerData.lockPath], null);
      });
    };
    tryFlock();
  }
} catch (err) {
  notifyWithError(err);
  process.exit(0);
}
`;

export function withOSHandleLock(lockPath, label, timeoutMs, fn) {
  const resolved = realOrAncestor(normalizeSafePath(lockPath, label));
  const canonKey = process.platform === 'win32' ? resolved.toLowerCase() : resolved;
  const hash = crypto.createHash('sha256').update(canonKey).digest('hex').slice(0, 32);
  const ipcPath = process.platform === 'win32'
    ? `\\\\.\\pipe\\whaleisle-mlock-${hash}`
    : `\0whaleisle-mlock-${hash}`;
  const sab = new SharedArrayBuffer(16);
  const errSab = new SharedArrayBuffer(1024);
  const ctrl = new Int32Array(sab);
  const errBytes = new Uint8Array(errSab);
  const worker = new Worker(OS_HANDLE_LOCK_WORKER, {
    eval: true,
    execArgv: [],
    workerData: { sab, errSab, ipcPath, lockPath: resolved, timeoutMs: Math.max(0, Number(timeoutMs) || 0) },
  });
  let workerErr = '';
  worker.on('error', (e) => {
    workerErr = e?.message || String(e);
  });
  try {
    const waitResult = Atomics.wait(ctrl, 0, 0, Math.max((Number(timeoutMs) || 0) + 10000, 10000));
    const status = Atomics.load(ctrl, 0);
    if (status === 2) {
      throw new Error(`${label} lock already held: ${lockPath}`);
    }
    if (status !== 1) {
      const len = Atomics.load(ctrl, 3);
      const detail = len > 0
        ? Buffer.from(errBytes.subarray(0, len)).toString('utf8')
        : (workerErr || `wait=${waitResult}`);
      throw new Error(`${label} lock failed: ${detail}`);
    }
    return fn();
  } finally {
    if (Atomics.load(ctrl, 0) === 1) {
      worker.postMessage('release');
      Atomics.wait(ctrl, 2, 0, 5000);
    }
    worker.terminate();
  }
}
function normalizeWorkLockRoot(work) {
  const resolved = normalizeSafePath(work, 'Work directory');
  const st = fs.lstatSync(resolved, {throwIfNoEntry: false});
  if (st && st.isSymbolicLink()) {
    throw new Error(`Refusing symbolic-link or junction work directory: ${work}`);
  }
  const realWork = realOrAncestor(resolved);
  if (realWork === stripWinExtendedPrefix(path.parse(realWork).root)) {
    throw new Error('Refusing filesystem root as work directory');
  }
  const realSt = fs.lstatSync(realWork, {throwIfNoEntry: false});
  if (realSt && realSt.isSymbolicLink()) {
    throw new Error(`Refusing symbolic-link or junction work directory: ${work}`);
  }
  return realWork;
}
function isProcessAlive(pid) {
  if (typeof pid !== 'number' || !Number.isInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return Boolean(err && err.code === 'EPERM');
  }
}
function isProcessGroupAlive(pgid) {
  if (process.platform === 'win32') return false;
  if (typeof pgid !== 'number' || !Number.isInteger(pgid) || pgid <= 0) return false;
  try {
    process.kill(-pgid, 0);
    return true;
  } catch (err) {
    return Boolean(err && err.code === 'EPERM');
  }
}
function isLeaseHolderAlive(meta) {
  if (!meta || typeof meta !== 'object') return false;
  const ownerPid = meta.ownerPid ?? meta.pid;
  if (isProcessAlive(ownerPid)) return true;
  if (Array.isArray(meta.childPids) && meta.childPids.some((pid) => isProcessAlive(pid))) {
    return true;
  }
  if (typeof meta.pgid === 'number' && Number.isInteger(meta.pgid) && meta.pgid > 0 && isProcessGroupAlive(meta.pgid)) {
    return true;
  }
  return false;
}
function getLeaseUnreclaimableReason(meta) {
  if (!meta || typeof meta !== 'object') return '';
  if (meta.drainFailed) {
    return `previous process drain failed (${meta.drainReason || 'unknown'})`;
  }
  if (meta.cleaningFailed) {
    return `previous directory cleanup failed (${meta.cleaningReason || 'unknown'})`;
  }
  if (meta.cleaningRequired === true && meta.cleaned !== true) {
    return `previous cleanup did not complete (${meta.cleaningReason || 'cleanup unfinished'})`;
  }
  if ((meta.cleaning === true || meta.state === 'cleaning') && meta.cleaningRequired !== false && meta.cleaned !== true) {
    return `previous cleanup did not complete (${meta.cleaningReason || 'cleanup unfinished'})`;
  }
  if (Array.isArray(meta.inFlightExecs) && meta.inFlightExecs.length > 0) {
    return `unconfirmed in-flight work transactions remain (${meta.inFlightExecs.join(', ')})`;
  }
  if (isLeaseHolderAlive(meta)) {
    const ownerPid = meta.ownerPid ?? meta.pid;
    return `active lease holder still alive (pid ${ownerPid ?? 'unknown'})`;
  }
  return '';
}
function isLeaseRecordReclaimable(meta) {
  return !getLeaseUnreclaimableReason(meta);
}
function isLeaseClosedForCleanup(meta) {
  return Boolean(meta && typeof meta === 'object' && (
    meta.cleaning === true ||
    meta.state === 'cleaning' ||
    meta.drainFailed === true ||
    meta.cleaningFailed === true
  ));
}
function resolveOwnerPid(rawOwnerPid, fallbackPid) {
  const pid = rawOwnerPid === undefined || rawOwnerPid === null || rawOwnerPid === ''
    ? fallbackPid
    : Number(rawOwnerPid);
  if (!Number.isInteger(pid) || pid <= 0 || !isProcessAlive(pid)) {
    throw new Error(`Work lock owner PID is invalid or not alive: ${rawOwnerPid ?? fallbackPid}`);
  }
  return pid;
}
function getWorkLeaseRegistryDir() {
  const override = process.env.WHALEISLE_MOBILE_WORK_LEASE_DIR;
  const regDir = (typeof override === 'string' && override.trim())
    ? normalizeSafePath(override, 'Work lease registry directory')
    : stripWinExtendedPrefix(path.resolve(os.tmpdir(), 'whaleisle-mobile-work-leases'));
  const st = fs.lstatSync(regDir, {throwIfNoEntry: false});
  if (st && st.isSymbolicLink()) {
    throw new Error(`Refusing symbolic-link or junction Work lease registry directory: ${regDir}`);
  }
  for (const protectedRoot of getWorkProtectedRoots()) {
    if (protectedRoot && String(protectedRoot).trim()) {
      const protPath = realOrAncestor(normalizeSafePath(String(protectedRoot), 'Protected directory'));
      assertDisjointWorkRoot(protPath, regDir, 'Work lease registry directory');
    }
  }
  return regDir;
}
function withRegistryLock(fn) {
  const regDir = getWorkLeaseRegistryDir();
  fs.mkdirSync(regDir, {recursive: true});
  return withOSHandleLock(path.join(regDir, 'registry.lock'), 'Work lease registry', 5000, () => {
    recoverPendingWorkLeaseCommit(regDir);
    return fn(regDir);
  });
}
function isPlainJsonObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}
const VALID_WORK_LEASE_STATES = new Set(['active', 'cleaning']);
function validateWorkLeaseRecord(entry, sourceLabel, { requireOwner = false } = {}) {
  const fail = (detail) => {
    const label = sourceLabel ? `: ${sourceLabel}` : '';
    throw new Error(`Work lease registry contains malformed entry (${detail})${label}`);
  };
  if (!isPlainJsonObject(entry)) {
    fail('expected plain object');
  }
  if (requireOwner) {
    if (entry.owner !== 'whaleisle-mobile-work') fail('missing or invalid owner');
  } else if (entry.owner !== undefined && entry.owner !== 'whaleisle-mobile-work') {
    fail('invalid owner');
  }
  if (typeof entry.work !== 'string' || !entry.work.trim()) {
    fail('invalid work');
  }
  if (typeof entry.token !== 'string' || !entry.token.trim()) {
    fail('invalid token');
  }
  for (const pidField of ['ownerPid', 'pid', 'pgid']) {
    if (entry[pidField] !== undefined && (!Number.isInteger(entry[pidField]) || entry[pidField] <= 0)) {
      fail(`invalid ${pidField}`);
    }
  }
  if (entry.ownerPid === undefined && entry.pid === undefined) {
    fail('missing ownerPid/pid');
  }
  for (const boolField of ['drainFailed', 'cleaning', 'cleaningRequired', 'cleaningFailed', 'cleaned']) {
    if (entry[boolField] !== undefined && typeof entry[boolField] !== 'boolean') {
      fail(`invalid ${boolField}`);
    }
  }
  if (entry.inFlightExecs !== undefined) {
    if (!Array.isArray(entry.inFlightExecs) || entry.inFlightExecs.some((id) => typeof id !== 'string' || !id.trim())) {
      fail('invalid inFlightExecs');
    }
  }
  if (entry.childPids !== undefined) {
    if (!Array.isArray(entry.childPids) || entry.childPids.some((pid) => !Number.isInteger(pid) || pid <= 0)) {
      fail('invalid childPids');
    }
  }
  if (entry.state !== undefined && (typeof entry.state !== 'string' || !VALID_WORK_LEASE_STATES.has(entry.state))) {
    fail('invalid state');
  }
  for (const strField of ['drainReason', 'cleaningReason', 'acquiredAt']) {
    if (entry[strField] !== undefined && typeof entry[strField] !== 'string') {
      fail(`invalid ${strField}`);
    }
  }
  for (const tsField of ['createdAt', 'cleaningStartedAt', 'cleaningFailedAt', 'cleanedAt']) {
    if (entry[tsField] !== undefined) {
      const ok =
        (typeof entry[tsField] === 'number' && Number.isFinite(entry[tsField]) && entry[tsField] >= 0) ||
        (typeof entry[tsField] === 'string' && entry[tsField].trim().length > 0);
      if (!ok) fail(`invalid ${tsField}`);
    }
  }
}
function readWorkLeases(regDir) {
  const leasesFile = path.join(regDir, 'leases.json');
  const st = fs.lstatSync(leasesFile, {throwIfNoEntry: false});
  if (!st) return [];
  if (!st.isFile() || st.isSymbolicLink()) {
    throw new Error(`Refusing corrupted or non-regular work lease registry: ${leasesFile}`);
  }
  const raw = fs.readFileSync(leasesFile, 'utf8');
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (err) {
    throw new Error(`Work lease registry is unreadable or corrupted JSON (${leasesFile}): ${err?.message || err}`);
  }
  if (!Array.isArray(parsed)) {
    throw new Error(`Work lease registry must be a JSON array: ${leasesFile}`);
  }
  for (const entry of parsed) {
    validateWorkLeaseRecord(entry, leasesFile, { requireOwner: false });
  }
  return parsed;
}
const syncSleepBuf = new Int32Array(new SharedArrayBuffer(4));
function syncSleepMs(ms) {
  Atomics.wait(syncSleepBuf, 0, 0, Math.max(1, ms));
}
const TRANSIENT_WIN_RENAME_ERRORS = new Set(['EPERM', 'EACCES', 'EBUSY']);
function renameReplaceSync(fromPath, toPath) {
  const maxAttempts = process.platform === 'win32' ? 12 : 1;
  for (let attempt = 0; attempt < maxAttempts; attempt += 1) {
    try {
      fs.renameSync(fromPath, toPath);
      return;
    } catch (err) {
      if (process.platform === 'win32' && err && TRANSIENT_WIN_RENAME_ERRORS.has(err.code) && attempt + 1 < maxAttempts) {
        syncSleepMs(15 * (attempt + 1));
        continue;
      }
      throw err;
    }
  }
}
function writeFileAtomicReplace(targetPath, content) {
  const tmpFile = `${targetPath}.meta.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
  try {
    fs.writeFileSync(tmpFile, content);
    renameReplaceSync(tmpFile, targetPath);
  } finally {
    fs.rmSync(tmpFile, {force: true});
  }
}
function writeWorkLeases(regDir, entries) {
  const leasesFile = path.join(regDir, 'leases.json');
  const tmpFile = path.join(regDir, `leases.tmp.${process.pid}.${crypto.randomBytes(4).toString('hex')}`);
  try {
    fs.writeFileSync(tmpFile, JSON.stringify(entries, null, 2) + '\n');
    renameReplaceSync(tmpFile, leasesFile);
  } finally {
    fs.rmSync(tmpFile, {force: true});
  }
}
function getPendingCommitPath(regDir) {
  return path.join(regDir, 'pending-commit.json');
}
function sha256Buffer(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}
function fileMatchesExpectedState(filePath, expectExists, expectSha256) {
  const st = fs.lstatSync(filePath, {throwIfNoEntry: false});
  if (!expectExists) return !st;
  if (!st || !st.isFile() || st.isSymbolicLink()) return false;
  return sha256Buffer(fs.readFileSync(filePath)) === expectSha256;
}
function restoreExpectedFileState(filePath, { exists, base64, sha256 }) {
  if (fileMatchesExpectedState(filePath, exists, sha256)) return;
  if (!exists) {
    const curSt = fs.lstatSync(filePath, {throwIfNoEntry: false});
    if (curSt && (curSt.isDirectory() && !curSt.isSymbolicLink())) {
      throw new Error(`Refusing to remove directory at file path during lease recovery: ${filePath}`);
    }
    fs.rmSync(filePath, {force: true});
    return;
  }
  const curSt = fs.lstatSync(filePath, {throwIfNoEntry: false});
  if (curSt && (!curSt.isFile() || curSt.isSymbolicLink())) {
    throw new Error(`Refusing non-regular file during lease recovery: ${filePath}`);
  }
  fs.mkdirSync(path.dirname(filePath), {recursive: true});
  writeFileAtomicReplace(filePath, Buffer.from(base64, 'base64'));
}
function applyLockCreateExclusive(lockPath, content) {
  const tmpLockPath = `${lockPath}.tmp.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
  let lockFd;
  let published = false;
  try {
    lockFd = fs.openSync(tmpLockPath, 'wx');
    fs.writeFileSync(lockFd, content);
    fs.closeSync(lockFd);
    lockFd = undefined;
    try {
      fs.linkSync(tmpLockPath, lockPath);
    } catch (linkErr) {
      if (linkErr && linkErr.code === 'EEXIST') {
        throw new Error(`Work directory lock already held: ${lockPath}`);
      }
      if (linkErr && ['EPERM', 'EXDEV', 'ENOTSUP'].includes(linkErr.code)) {
        if (fs.lstatSync(lockPath, {throwIfNoEntry: false})) {
          throw new Error(`Work directory lock already held: ${lockPath}`);
        }
        fs.renameSync(tmpLockPath, lockPath);
      } else {
        throw linkErr;
      }
    }
    published = true;
  } catch (err) {
    if (lockFd !== undefined) {
      try {
        fs.closeSync(lockFd);
      } catch {}
    }
    if (published) {
      try {
        fs.rmSync(lockPath, {force: true});
      } catch {}
    }
    throw err;
  } finally {
    try {
      fs.rmSync(tmpLockPath, {force: true});
    } catch {}
  }
}
function recoverPendingWorkLeaseCommit(regDir) {
  const walPath = getPendingCommitPath(regDir);
  const walSt = fs.lstatSync(walPath, {throwIfNoEntry: false});
  if (!walSt) return;
  if (!walSt.isFile() || walSt.isSymbolicLink()) {
    throw new Error(`Refusing non-regular pending work lease commit journal: ${walPath}`);
  }
  let wal;
  try {
    wal = JSON.parse(fs.readFileSync(walPath, 'utf8'));
  } catch (err) {
    throw new Error(`Pending work lease commit journal is unreadable (${walPath}): ${err?.message || err}`);
  }
  if (
    !isPlainJsonObject(wal) ||
    wal.format !== 1 ||
    typeof wal.opId !== 'string' ||
    !wal.opId ||
    typeof wal.hasNextEntries !== 'boolean' ||
    !Array.isArray(wal.lockOps)
  ) {
    throw new Error(`Pending work lease commit journal has invalid schema: ${walPath}`);
  }
  const leasesFile = path.join(regDir, 'leases.json');
  const leasesSt = fs.lstatSync(leasesFile, {throwIfNoEntry: false});
  if (leasesSt && (!leasesSt.isFile() || leasesSt.isSymbolicLink())) {
    throw new Error(`Refusing non-regular work lease registry during WAL recovery: ${leasesFile}`);
  }
  const curEntriesSha = leasesSt ? sha256Buffer(fs.readFileSync(leasesFile)) : '';
  const commitReached = wal.hasNextEntries && Boolean(curEntriesSha) && curEntriesSha === wal.nextEntriesSha256;
  if (commitReached) {
    for (const op of wal.lockOps) {
      restoreExpectedFileState(op.lockPath, {
        exists: op.afterExists,
        base64: op.afterBase64,
        sha256: op.afterSha256,
      });
    }
  } else {
    for (let i = wal.lockOps.length - 1; i >= 0; i -= 1) {
      const op = wal.lockOps[i];
      restoreExpectedFileState(op.lockPath, {
        exists: op.beforeExists,
        base64: op.beforeBase64,
        sha256: op.beforeSha256,
      });
    }
    restoreExpectedFileState(leasesFile, {
      exists: wal.hadPrevEntries,
      base64: wal.prevEntriesBase64,
      sha256: wal.prevEntriesSha256,
    });
  }
  fs.rmSync(walPath, {force: true});
}
function commitWorkLeaseTransaction({ regDir, nextEntries = null, lockOps = [] }) {
  const walPath = getPendingCommitPath(regDir);
  const leasesFile = path.join(regDir, 'leases.json');
  const hasNextEntries = nextEntries !== null;
  const leasesSt = fs.lstatSync(leasesFile, {throwIfNoEntry: false});
  if (leasesSt && (!leasesSt.isFile() || leasesSt.isSymbolicLink())) {
    throw new Error(`Refusing non-regular work lease registry during atomic commit: ${leasesFile}`);
  }
  const prevEntriesBuf = leasesSt ? fs.readFileSync(leasesFile) : null;
  const prevEntriesSha256 = prevEntriesBuf ? sha256Buffer(prevEntriesBuf) : '';
  const nextEntriesContent = hasNextEntries ? JSON.stringify(nextEntries, null, 2) + '\n' : '';
  const nextEntriesSha256 = hasNextEntries ? sha256Buffer(Buffer.from(nextEntriesContent, 'utf8')) : '';

  const snapshotByPath = new Map();
  const orderedPaths = [];
  for (const op of lockOps) {
    if (!op || !op.lockPath) continue;
    const key = path.resolve(op.lockPath);
    if (!snapshotByPath.has(key)) {
      const prevSt = fs.lstatSync(op.lockPath, {throwIfNoEntry: false});
      if (prevSt && (!prevSt.isFile() || prevSt.isSymbolicLink())) {
        throw new Error(`Refusing non-regular work lock file during atomic commit: ${op.lockPath}`);
      }
      const prevBuf = prevSt ? fs.readFileSync(op.lockPath) : null;
      const beforeState = {
        lockPath: op.lockPath,
        beforeExists: Boolean(prevBuf),
        beforeBase64: prevBuf ? prevBuf.toString('base64') : null,
        beforeSha256: prevBuf ? sha256Buffer(prevBuf) : '',
        afterExists: Boolean(prevBuf),
        afterBase64: prevBuf ? prevBuf.toString('base64') : null,
        afterSha256: prevBuf ? sha256Buffer(prevBuf) : '',
      };
      snapshotByPath.set(key, beforeState);
      orderedPaths.push(key);
    }
    const snap = snapshotByPath.get(key);
    if (op.action === 'remove') {
      snap.afterExists = false;
      snap.afterBase64 = null;
      snap.afterSha256 = '';
    } else if (op.action === 'write' || op.action === 'create') {
      const afterBuf = Buffer.from(String(op.nextContent ?? ''), 'utf8');
      snap.afterExists = true;
      snap.afterBase64 = afterBuf.toString('base64');
      snap.afterSha256 = sha256Buffer(afterBuf);
    } else {
      throw new Error(`Unknown work lease commit action: ${op.action}`);
    }
  }

  const wal = {
    format: 1,
    opId: crypto.randomBytes(12).toString('hex'),
    createdAt: Date.now(),
    hasNextEntries,
    nextEntriesSha256,
    nextEntriesContent: hasNextEntries ? nextEntriesContent : null,
    hadPrevEntries: Boolean(prevEntriesBuf),
    prevEntriesBase64: prevEntriesBuf ? prevEntriesBuf.toString('base64') : null,
    prevEntriesSha256,
    lockOps: orderedPaths.map((key) => snapshotByPath.get(key)),
  };

  if (wal.lockOps.length > 0 || hasNextEntries) {
    writeFileAtomicReplace(walPath, JSON.stringify(wal, null, 2) + '\n');
  }

  let rollbackKeptWal = false;
  try {
    for (const op of lockOps) {
      if (!op || !op.lockPath) continue;
      if (op.action === 'remove') {
        fs.rmSync(op.lockPath, {force: true});
      } else if (op.action === 'write') {
        writeFileAtomicReplace(op.lockPath, String(op.nextContent ?? ''));
      } else if (op.action === 'create') {
        applyLockCreateExclusive(op.lockPath, String(op.nextContent ?? ''));
      }
    }
    if (hasNextEntries) {
      writeWorkLeases(regDir, nextEntries);
    }
    if (fs.lstatSync(walPath, {throwIfNoEntry: false})) {
      fs.rmSync(walPath, {force: true});
    }
  } catch (err) {
    const rollbackErrors = [];
    for (let i = orderedPaths.length - 1; i >= 0; i -= 1) {
      const snap = snapshotByPath.get(orderedPaths[i]);
      try {
        restoreExpectedFileState(snap.lockPath, {
          exists: snap.beforeExists,
          base64: snap.beforeBase64,
          sha256: snap.beforeSha256,
        });
      } catch (rbErr) {
        rollbackErrors.push(`lock rollback (${snap.lockPath}): ${rbErr?.message || rbErr}`);
      }
    }
    if (hasNextEntries) {
      try {
        restoreExpectedFileState(leasesFile, {
          exists: wal.hadPrevEntries,
          base64: wal.prevEntriesBase64,
          sha256: wal.prevEntriesSha256,
        });
      } catch (rbErr) {
        rollbackErrors.push(`leases rollback (${leasesFile}): ${rbErr?.message || rbErr}`);
      }
    }
    if (rollbackErrors.length > 0) {
      rollbackKeptWal = true;
      throw new Error(`${err?.message || err}; WAL rollback also failed (pending commit preserved at ${walPath}): ${rollbackErrors.join('; ')}`);
    }
    try {
      if (fs.lstatSync(walPath, {throwIfNoEntry: false})) {
        fs.rmSync(walPath, {force: true});
      }
    } catch (walCleanErr) {
      rollbackKeptWal = true;
      throw new Error(`${err?.message || err}; failed to clean pending WAL (${walPath}): ${walCleanErr?.message || walCleanErr}`);
    }
    throw err;
  } finally {
    if (!rollbackKeptWal && wal.lockOps.length === 0 && !hasNextEntries) {
      try {
        fs.rmSync(walPath, {force: true});
      } catch {}
    }
  }
}
function commitLeaseAndLockUpdate({ regDir, nextEntries = null, lockPath = '', nextLock = null, removeLock = false }) {
  const lockOps = [];
  if (lockPath && removeLock) {
    lockOps.push({ lockPath, action: 'remove' });
  } else if (lockPath && nextLock !== null) {
    lockOps.push({ lockPath, action: 'write', nextContent: JSON.stringify(nextLock) + '\n' });
  }
  commitWorkLeaseTransaction({ regDir, nextEntries, lockOps });
}
function workLockDataMatchesPath(lockPath, data) {
  if (!isPlainJsonObject(data) || data.owner !== 'whaleisle-mobile-work' || typeof data.work !== 'string' || !data.work.trim()) {
    return false;
  }
  const actualLockReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(lockPath)));
  const expectedWorkLockReal = `${realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work)))}.lock`;
  return sameResolvedPath(actualLockReal, expectedWorkLockReal);
}
function hasWorkLockOwnerPid(data) {
  return Boolean(
    data &&
    ((typeof data.ownerPid === 'number' && Number.isInteger(data.ownerPid) && data.ownerPid > 0) ||
     (typeof data.pid === 'number' && Number.isInteger(data.pid) && data.pid > 0))
  );
}
function isReclaimableWorkLockFile(lockPath, data) {
  return (
    workLockDataMatchesPath(lockPath, data) &&
    hasWorkLockOwnerPid(data) &&
    isLeaseRecordReclaimable(data)
  );
}
function readLockMetadata(lockPath) {
  const st = fs.lstatSync(lockPath, {throwIfNoEntry: false});
  if (!st) return {exists: false, data: null, malformed: false};
  if (!st.isFile() || st.isSymbolicLink()) return {exists: true, data: null, malformed: true};
  let parsed;
  try {
    parsed = JSON.parse(fs.readFileSync(lockPath, 'utf8'));
  } catch {
    return {exists: true, data: null, malformed: false};
  }
  if (isPlainJsonObject(parsed) && parsed.owner === 'whaleisle-mobile-work') {
    try {
      validateWorkLeaseRecord(parsed, lockPath, { requireOwner: true });
    } catch (err) {
      return {exists: true, data: null, malformed: true, error: err};
    }
  }
  return {exists: true, data: parsed, malformed: false};
}
function hasMatchingWorkLeaseUnsafe(workPath, token) {
  if (typeof token !== 'string' || !token.trim()) return false;
  const {data} = readLockMetadata(`${workPath}.lock`);
  if (
    !data ||
    data.owner !== 'whaleisle-mobile-work' ||
    data.token !== token ||
    typeof data.work !== 'string' ||
    !sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath) ||
    !isLeaseHolderAlive(data) ||
    isLeaseClosedForCleanup(data)
  ) {
    return false;
  }
  const regDir = getWorkLeaseRegistryDir();
  const entries = readWorkLeases(regDir);
  return entries.some((entry) =>
    entry &&
    entry.token === token &&
    typeof entry.work === 'string' &&
    sameResolvedPath(entry.work, workPath) &&
    isLeaseHolderAlive(entry) &&
    !isLeaseClosedForCleanup(entry)
  );
}
function hasMatchingWorkLease(workPath, token) {
  if (typeof token !== 'string' || !token.trim()) return false;
  return withRegistryLock(() => hasMatchingWorkLeaseUnsafe(workPath, token));
}
function resolveDefaultSourceModelPath(sourcePath) {
  const rawDefaultModel = path.join(sourcePath, sourceAssets[0]);
  assertNoSymlinkEscapeInAncestors(sourcePath, rawDefaultModel);
  const resolvedModel = realOrAncestor(rawDefaultModel);
  if (!sameOrInsidePath(sourcePath, resolvedModel)) {
    throw new Error(`Mobile runtime default resource escapes source tree: ${sourceAssets[0]}`);
  }
  return resolvedModel;
}
function validateWorkDisjointness(workInput, options = {}) {
  const {source = '', modelFile = '', extraProtected = []} = options;
  let sourcePath = '';
  if (typeof source === 'string' && source.trim()) {
    sourcePath = realOrAncestor(normalizeSafePath(source, 'Source directory'));
    assertDisjointWorkRoot(sourcePath, workInput);
  }
  const workPath = normalizeWorkLockRoot(workInput);
  if (typeof modelFile === 'string' && modelFile.trim()) {
    const modelPath = realOrAncestor(normalizeSafePath(modelFile, 'Model file'));
    assertDisjointWorkRoot(modelPath, workPath);
  } else if (sourcePath) {
    const rawDefaultModel = path.join(sourcePath, sourceAssets[0]);
    if (fs.lstatSync(rawDefaultModel, {throwIfNoEntry: false})) {
      const modelPath = resolveDefaultSourceModelPath(sourcePath);
      assertDisjointWorkRoot(modelPath, workPath);
    }
  }
  for (const protectedRoot of [...getWorkProtectedRoots(), ...(extraProtected || [])]) {
    if (protectedRoot && String(protectedRoot).trim()) {
      const protPath = realOrAncestor(normalizeSafePath(String(protectedRoot), 'Protected directory'));
      assertDisjointWorkRoot(protPath, workPath);
    }
  }
  return workPath;
}
export function acquireWorkLock(work, token, options = {}) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error('Work lock token must be specified');
  }
  const workPath = validateWorkDisjointness(work, options);
  const ownerPid = resolveOwnerPid(options.ownerPid, process.pid);
  const requireClean = options.requireClean === true;
  const createdAt = Date.now();
  return withRegistryLock((regDir) => {
    const existingEntries = readWorkLeases(regDir);
    const liveEntries = [];
    const staleLockOps = [];
    for (const entry of existingEntries) {
      if (!entry || typeof entry.work !== 'string' || typeof entry.token !== 'string') continue;
      if (!isLeaseRecordReclaimable(entry)) {
        liveEntries.push(entry);
        continue;
      }
      const staleLockPath = `${entry.work}.lock`;
      const {exists: staleExists, data: staleData, malformed: staleMalformed} = readLockMetadata(staleLockPath);
      if (
        staleExists &&
        !staleMalformed &&
        staleData &&
        workLockDataMatchesPath(staleLockPath, staleData) &&
        staleData.token === entry.token
      ) {
        if (isReclaimableWorkLockFile(staleLockPath, staleData)) {
          staleLockOps.push({ lockPath: staleLockPath, action: 'remove' });
        } else {
          const merged = { ...entry };
          const staleOwner = staleData.ownerPid ?? staleData.pid;
          if (isProcessAlive(staleOwner)) merged.ownerPid = staleOwner;
          if (staleData.drainFailed) merged.drainFailed = staleData.drainFailed;
          if (staleData.drainReason) merged.drainReason = staleData.drainReason;
          if (staleData.state !== undefined) merged.state = staleData.state;
          if (staleData.cleaning !== undefined) merged.cleaning = staleData.cleaning;
          if (staleData.cleaningStartedAt !== undefined) merged.cleaningStartedAt = staleData.cleaningStartedAt;
          if (staleData.cleaningRequired !== undefined) merged.cleaningRequired = staleData.cleaningRequired;
          if (staleData.cleaningFailed !== undefined) merged.cleaningFailed = staleData.cleaningFailed;
          if (staleData.cleaningReason !== undefined) merged.cleaningReason = staleData.cleaningReason;
          if (staleData.cleaningFailedAt !== undefined) merged.cleaningFailedAt = staleData.cleaningFailedAt;
          if (staleData.cleaned !== undefined) merged.cleaned = staleData.cleaned;
          if (staleData.cleanedAt !== undefined) merged.cleanedAt = staleData.cleanedAt;
          if (Array.isArray(staleData.inFlightExecs) && staleData.inFlightExecs.length > 0) {
            merged.inFlightExecs = [...staleData.inFlightExecs];
          }
          if (Array.isArray(staleData.childPids) && staleData.childPids.length > 0) {
            merged.childPids = [...staleData.childPids];
          }
          if (typeof staleData.pgid === 'number' && Number.isInteger(staleData.pgid) && staleData.pgid > 0) {
            merged.pgid = staleData.pgid;
          }
          liveEntries.push(merged);
        }
      }
    }
    if (liveEntries.length !== existingEntries.length || staleLockOps.length > 0) {
      commitWorkLeaseTransaction({ regDir, nextEntries: liveEntries, lockOps: staleLockOps });
    }

    for (const entry of liveEntries) {
      const reason = getLeaseUnreclaimableReason(entry);
      if (sameResolvedPath(entry.work, workPath)) {
        throw new Error(`Work directory lock already held (${reason}): ${workPath}.lock`);
      }
      if (sameOrInsidePath(entry.work, workPath) || sameOrInsidePath(workPath, entry.work)) {
        throw new Error(`Work directory ${workPath} overlaps active build lease: ${entry.work} (${reason})`);
      }
    }

    const reclaimLockOps = [];
    const fsRoot = stripWinExtendedPrefix(path.parse(workPath).root);
    let cur = path.dirname(workPath);
    while (cur && !sameResolvedPath(cur, fsRoot)) {
      const ancLockPath = `${cur}.lock`;
      const {exists: ancExists, data: ancData} = readLockMetadata(ancLockPath);
      if (ancExists) {
        if (isReclaimableWorkLockFile(ancLockPath, ancData)) {
          reclaimLockOps.push({ lockPath: ancLockPath, action: 'remove' });
        } else {
          const mismatch = ancData?.owner === 'whaleisle-mobile-work' && !workLockDataMatchesPath(ancLockPath, ancData)
            ? `lock path mismatch (${ancData.work})`
            : '';
          const ancReason = getLeaseUnreclaimableReason(ancData) || mismatch;
          throw new Error(`Work directory ${workPath} overlaps existing ancestor lock${ancReason ? ` (${ancReason})` : ''}: ${ancLockPath}`);
        }
      }
      const next = path.dirname(cur);
      if (next === cur) break;
      cur = next;
    }

    const THIRD_PARTY_NON_JSON_LOCK_BASENAMES = new Set([
      'yarn.lock',
      'cargo.lock',
      'uv.lock',
      'bun.lock',
      'poetry.lock',
      'gemfile.lock',
      'podfile.lock',
      'pdm.lock',
      'mix.lock',
    ]);
    const THIRD_PARTY_JSON_LOCK_BASENAMES = new Set([
      'composer.lock',
      'flake.lock',
    ]);
    const WHALEISLE_LOCK_HINT_KEYS = [
      'owner', 'work', 'token', 'ownerPid', 'pid', 'pgid',
      'childPids', 'inFlightExecs', 'drainFailed', 'drainReason',
      'cleaning', 'cleaningRequired', 'cleaningFailed', 'cleaningReason', 'cleaned', 'state',
    ];
    const isSafeThirdPartyJsonLock = (lowerName, parsed, hasSiblingWorkDir) => {
      if (hasSiblingWorkDir || !THIRD_PARTY_JSON_LOCK_BASENAMES.has(lowerName) || !isPlainJsonObject(parsed)) {
        return false;
      }
      if (WHALEISLE_LOCK_HINT_KEYS.some((k) => k in parsed)) {
        return false;
      }
      if (lowerName === 'composer.lock') {
        if (typeof parsed['content-hash'] !== 'string' || !parsed['content-hash'].trim()) return false;
        if (!Array.isArray(parsed.packages) || !parsed.packages.every((p) => isPlainJsonObject(p))) return false;
        if (parsed['packages-dev'] !== undefined && (!Array.isArray(parsed['packages-dev']) || !parsed['packages-dev'].every((p) => isPlainJsonObject(p)))) {
          return false;
        }
        if (parsed._readme !== undefined && (!Array.isArray(parsed._readme) || !parsed._readme.every((s) => typeof s === 'string'))) {
          return false;
        }
        return true;
      }
      if (lowerName === 'flake.lock') {
        if (!isPlainJsonObject(parsed.nodes) || !Object.values(parsed.nodes).every((n) => isPlainJsonObject(n))) {
          return false;
        }
        if (typeof parsed.root !== 'string' || !parsed.root.trim() || !Object.prototype.hasOwnProperty.call(parsed.nodes, parsed.root)) {
          return false;
        }
        if (!Number.isInteger(parsed.version) || parsed.version <= 0) {
          return false;
        }
        return true;
      }
      return false;
    };
    const workDirSt = fs.lstatSync(workPath, {throwIfNoEntry: false});
    if (workDirSt && !workDirSt.isSymbolicLink() && workDirSt.isDirectory()) {
      const walkDescLocks = (dir) => {
        for (const entry of fs.readdirSync(dir, {withFileTypes: true})) {
          const full = path.join(dir, entry.name);
          const eSt = fs.lstatSync(full, {throwIfNoEntry: false});
          if (!eSt) continue;
          const isLockName = entry.name.toLowerCase().endsWith('.lock');
          if (eSt.isSymbolicLink()) {
            if (isLockName) {
              throw new Error(`Work directory ${workPath} contains symbolic-link lock file: ${full}`);
            }
            continue;
          }
          if (eSt.isDirectory()) {
            if (isLockName) {
              throw new Error(`Work directory ${workPath} overlaps directory-shaped lock entry: ${full}`);
            }
            walkDescLocks(full);
            continue;
          }
          if (!isLockName) continue;
          const {data: descData, malformed: descMalformed} = readLockMetadata(full);
          if (descMalformed) {
            throw new Error(`Work directory ${workPath} overlaps malformed descendant work lock: ${full}`);
          }
          const lowerName = entry.name.toLowerCase();
          const hasSiblingWorkDir = Boolean(fs.lstatSync(full.slice(0, -5), {throwIfNoEntry: false}));
          if (!descData) {
            let isSafeThirdPartyLock = false;
            if (THIRD_PARTY_NON_JSON_LOCK_BASENAMES.has(lowerName) && !hasSiblingWorkDir) {
              try {
                const raw = fs.readFileSync(full, 'utf8');
                isSafeThirdPartyLock = !raw.includes('whaleisle-mobile-work');
              } catch {
                isSafeThirdPartyLock = false;
              }
            }
            if (isSafeThirdPartyLock) continue;
            throw new Error(`Work directory ${workPath} overlaps unreadable or corrupted descendant lock: ${full}`);
          }
          if (isPlainJsonObject(descData) && descData.owner === 'whaleisle-mobile-work') {
            if (isReclaimableWorkLockFile(full, descData)) {
              reclaimLockOps.push({ lockPath: full, action: 'remove' });
            } else {
              const mismatch = !workLockDataMatchesPath(full, descData) ? `lock path mismatch (${descData.work})` : '';
              const descReason = getLeaseUnreclaimableReason(descData) || mismatch;
              throw new Error(`Work directory ${workPath} overlaps existing descendant lock${descReason ? ` (${descReason})` : ''}: ${full}`);
            }
          } else if (isSafeThirdPartyJsonLock(lowerName, descData, hasSiblingWorkDir)) {
            continue;
          } else {
            throw new Error(`Work directory ${workPath} overlaps malformed descendant work lock (unexpected schema or owner): ${full}`);
          }
        }
      };
      walkDescLocks(workPath);
    }

    const lockPath = `${workPath}.lock`;
    const lockAcquirePath = `${lockPath}.acquire`;
    const lockParent = path.dirname(lockPath);
    fs.mkdirSync(lockParent, {recursive: true});

    withOSHandleLock(lockAcquirePath, 'Work directory lock', 5000, () => {
      const finalLockOps = [...reclaimLockOps];
      const {exists: selfExists, data: selfData} = readLockMetadata(lockPath);
      if (selfExists && isReclaimableWorkLockFile(lockPath, selfData)) {
        finalLockOps.push({ lockPath, action: 'remove' });
      } else if (selfExists) {
        const mismatch = selfData?.owner === 'whaleisle-mobile-work' && !workLockDataMatchesPath(lockPath, selfData)
          ? `lock path mismatch (${selfData.work})`
          : '';
        const selfReason = getLeaseUnreclaimableReason(selfData) || mismatch;
        throw new Error(`Work directory lock already held${selfReason ? ` (${selfReason})` : ''}: ${lockPath}`);
      }

      const tmpPrefix = `${path.basename(lockPath)}.tmp.`;
      if (fs.existsSync(lockParent)) {
        for (const entry of fs.readdirSync(lockParent, {withFileTypes: true})) {
          if (!entry.name.startsWith(tmpPrefix) || entry.isSymbolicLink() || !entry.isFile()) continue;
          const rest = entry.name.slice(tmpPrefix.length);
          const dot = rest.indexOf('.');
          if (dot <= 0) continue;
          const pidNum = Number(rest.slice(0, dot));
          if (Number.isInteger(pidNum) && pidNum > 0 && !isProcessAlive(pidNum)) {
            fs.rmSync(path.join(lockParent, entry.name), {force: true});
          }
        }
      }

      const lockPayload = JSON.stringify({
        owner: 'whaleisle-mobile-work',
        token,
        pid: ownerPid,
        work: workPath,
        createdAt,
        ...(requireClean ? { cleaningRequired: true, cleaned: false } : {}),
      }) + '\n';
      const nextLeaseEntry = {
        token,
        work: workPath,
        ownerPid,
        createdAt,
        ...(requireClean ? { cleaningRequired: true, cleaned: false } : {}),
      };
      finalLockOps.push({ lockPath, action: 'create', nextContent: lockPayload });
      commitWorkLeaseTransaction({
        regDir,
        nextEntries: [...liveEntries, nextLeaseEntry],
        lockOps: finalLockOps,
      });
    });
    return lockPath;
  });
}
function assertLeaseRecordsCleanForUnlock(workPath, data, matchingEntries, { requireMatchingLease = false, allowUncleaned = false } = {}) {
  const lockMatches = Boolean(
    data &&
    data.owner === 'whaleisle-mobile-work' &&
    typeof data.work === 'string' &&
    sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
  );
  if (requireMatchingLease && (!lockMatches || !Array.isArray(matchingEntries) || matchingEntries.length === 0)) {
    throw new Error(`Work directory lock token is missing, mismatched, or expired: ${workPath}`);
  }
  const aliveChildren = [];
  const seenAlive = new Set();
  for (const rec of [data, ...matchingEntries]) {
    if (!rec || typeof rec !== 'object') continue;
    if (rec.drainFailed) {
      throw new Error(`Refusing to unlock or clean work directory ${workPath}: previous process drain failed (${rec.drainReason || 'unknown'})`);
    }
    if (rec.cleaningFailed) {
      throw new Error(`Refusing to unlock work directory ${workPath}: directory cleanup failed (${rec.cleaningReason || 'unknown'})`);
    }
    if (!allowUncleaned && rec.cleaningRequired === true && rec.cleaned !== true) {
      throw new Error(`Refusing to unlock work directory ${workPath}: directory cleanup did not complete (cleaningRequired not cleared)`);
    }
    if (!allowUncleaned && (rec.cleaning === true || rec.state === 'cleaning') && rec.cleaningRequired !== false && rec.cleaned !== true) {
      throw new Error(`Refusing to unlock work directory ${workPath}: directory cleanup did not complete (cleaned !== true)`);
    }
    if (Array.isArray(rec.inFlightExecs) && rec.inFlightExecs.length > 0) {
      throw new Error(`Refusing to unlock or clean work directory ${workPath}: unconfirmed in-flight work transactions remain (${rec.inFlightExecs.join(', ')})`);
    }
    if (typeof rec.pgid === 'number' && Number.isInteger(rec.pgid) && rec.pgid > 0 && isProcessGroupAlive(rec.pgid)) {
      throw new Error(`Refusing to release work lock ${workPath}: process group ${rec.pgid} still alive`);
    }
    if (Array.isArray(rec.childPids)) {
      for (const pid of rec.childPids) {
        if (Number.isInteger(pid) && pid > 0 && pid !== process.pid && isProcessAlive(pid) && !seenAlive.has(pid)) {
          seenAlive.add(pid);
          aliveChildren.push(pid);
        }
      }
    }
  }
  if (aliveChildren.length > 0) {
    throw new Error(`Refusing to release work lock ${workPath}: tracked child PIDs still alive (${aliveChildren.join(', ')})`);
  }
}
export function assertWorkLeaseDrained(work, token) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error('Work lock token must be specified');
  }
  const workPath = normalizeWorkLockRoot(work);
  const lockPath = `${workPath}.lock`;
  withRegistryLock((regDir) => {
    const checkAction = () => {
      const {data} = readLockMetadata(lockPath);
      const validData = (
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
      ) ? data : null;
      const entries = readWorkLeases(regDir);
      const matchingEntries = entries.filter((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      assertLeaseRecordsCleanForUnlock(workPath, validData, matchingEntries, { requireMatchingLease: true, allowUncleaned: true });
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, checkAction);
    } else {
      throw new Error(`Work directory lock parent does not exist: ${lockPath}`);
    }
  });
}
export function beginWorkCleanup(work, token, { requireClean = true } = {}) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error('Work lock token must be specified');
  }
  const workPath = normalizeWorkLockRoot(work);
  const lockPath = `${workPath}.lock`;
  withRegistryLock((regDir) => {
    const cleanupAction = () => {
      const {data} = readLockMetadata(lockPath);
      const validData = (
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
      ) ? data : null;
      const entries = readWorkLeases(regDir);
      const matchingEntries = entries.filter((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      assertLeaseRecordsCleanForUnlock(workPath, validData, matchingEntries, { requireMatchingLease: true, allowUncleaned: true });
      const hasRequiredClean = validData.cleaningRequired === true || matchingEntries.some((e) => e.cleaningRequired === true);
      if (!requireClean && hasRequiredClean) {
        throw new Error(`Refusing --drain-only cleanup transition for work directory requiring cleanup: ${workPath}`);
      }
      const cleaningAt = Date.now();
      const applyCleaningFields = (rec) => {
        const mustClean = Boolean(requireClean) || rec.cleaningRequired === true;
        return {
          ...rec,
          state: 'cleaning',
          cleaning: true,
          cleaningStartedAt: rec.cleaningStartedAt ?? cleaningAt,
          cleaningRequired: mustClean,
          cleaned: mustClean ? (rec.cleaned === true) : Boolean(rec.cleaned),
          cleaningFailed: false,
        };
      };
      const nextEntries = entries.map((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ) ? applyCleaningFields(entry) : entry);
      const nextLock = applyCleaningFields(validData);
      commitLeaseAndLockUpdate({ regDir, nextEntries, lockPath, nextLock });
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, cleanupAction);
    } else {
      throw new Error(`Work directory lock parent does not exist: ${lockPath}`);
    }
  });
}
export function releaseWorkLock(work, token) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error('Work lock token must be specified');
  }
  const workPath = normalizeWorkLockRoot(work);
  const lockPath = `${workPath}.lock`;
  withRegistryLock((regDir) => {
    const acquireAction = () => {
      const {exists: lockExists, data, malformed: lockMalformed} = readLockMetadata(lockPath);
      if (lockExists && lockMalformed) {
        throw new Error(`Refusing to release corrupted or malformed work lock: ${lockPath}`);
      }
      const validData = (
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
      ) ? data : null;
      const entries = readWorkLeases(regDir);
      const matchingEntries = entries.filter((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      assertLeaseRecordsCleanForUnlock(workPath, validData, matchingEntries, { requireMatchingLease: false, allowUncleaned: false });
      const remaining = entries.filter((entry) => !(
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      commitLeaseAndLockUpdate({
        regDir,
        nextEntries: remaining.length !== entries.length ? remaining : null,
        lockPath: validData ? lockPath : '',
        removeLock: Boolean(validData),
      });
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, acquireAction);
    } else {
      acquireAction();
    }
  });
}
function tryEnterExistingWorkLease(workPath, token, opId, { requireEnter = false } = {}) {
  if (typeof token !== 'string' || !token.trim()) {
    if (requireEnter) {
      throw new Error(`Work directory lock token is invalid or expired: ${workPath}`);
    }
    return false;
  }
  const lockPath = `${workPath}.lock`;
  return withRegistryLock((regDir) => {
    const attemptEnter = () => {
      const entries = readWorkLeases(regDir);
      const {exists: lockExists, data} = readLockMetadata(lockPath);
      const matchingEntries = entries.filter((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      const lockTokenMatches = Boolean(
        lockExists &&
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
      );
      if (matchingEntries.length === 0 && !lockTokenMatches) {
        if (requireEnter) {
          throw new Error(`Work directory lock token is invalid or expired: ${workPath}`);
        }
        return false;
      }
      const activeEntryOk = matchingEntries.length > 0 && matchingEntries.every((e) => isLeaseHolderAlive(e) && !isLeaseClosedForCleanup(e));
      const activeLockOk = lockTokenMatches && isLeaseHolderAlive(data) && !isLeaseClosedForCleanup(data);
      if (!activeEntryOk || !activeLockOk) {
        throw new Error(`Work directory lock token is invalid, expired, or cleaning: ${workPath}`);
      }
      const nextEntries = entries.map((entry) => {
        if (!entry || entry.token !== token || typeof entry.work !== 'string' || !sameResolvedPath(entry.work, workPath)) {
          return entry;
        }
        const cur = Array.isArray(entry.inFlightExecs) ? entry.inFlightExecs.filter((id) => typeof id === 'string' && id) : [];
        const next = cur.includes(opId) ? cur : [...cur, opId];
        return { ...entry, inFlightExecs: next };
      });
      const curLockOps = Array.isArray(data.inFlightExecs) ? data.inFlightExecs.filter((id) => typeof id === 'string' && id) : [];
      const nextLockOps = curLockOps.includes(opId) ? curLockOps : [...curLockOps, opId];
      const updatedLock = { ...data, inFlightExecs: nextLockOps };
      commitLeaseAndLockUpdate({ regDir, nextEntries, lockPath, nextLock: updatedLock });
      return true;
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      return withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, attemptEnter);
    }
    if (requireEnter) {
      throw new Error(`Work directory lock parent does not exist: ${lockPath}`);
    }
    return false;
  });
}

function withWorkLease(workPath, fn, lockOptions = {}) {
  const envToken = (process.env.WHALEISLE_MOBILE_WORK_LOCK_TOKEN || '').trim();
  if (envToken) {
    const opId = `op-${crypto.randomBytes(8).toString('hex')}`;
    if (tryEnterExistingWorkLease(workPath, envToken, opId, { requireEnter: false })) {
      try {
        return fn();
      } finally {
        markWorkLeaseExecInFlight(workPath, envToken, opId, 'remove');
      }
    }
  }
  const token = crypto.randomBytes(16).toString('hex');
  acquireWorkLock(workPath, token, {...lockOptions, ownerPid: process.pid});
  try {
    return fn();
  } finally {
    releaseWorkLock(workPath, token);
  }
}
function mutateWorkLeaseState(workPath, token, mutator, { requireMatch = true, allowCleaning = false } = {}) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error(`Work directory lock token is missing or invalid: ${workPath}`);
  }
  const lockPath = `${workPath}.lock`;
  withRegistryLock((regDir) => {
    const updateBody = () => {
      const entries = readWorkLeases(regDir);
      let matchedLease = false;
      const isClosedBlocking = (rec) => !allowCleaning && isLeaseClosedForCleanup(rec);
      const nextEntries = entries.map((entry) => {
        if (!entry || entry.token !== token || typeof entry.work !== 'string' || !sameResolvedPath(entry.work, workPath)) {
          return entry;
        }
        if (requireMatch && (!isLeaseHolderAlive(entry) || isClosedBlocking(entry))) {
          return entry;
        }
        matchedLease = true;
        return mutator({ ...entry });
      });

      const {data} = readLockMetadata(lockPath);
      const lockMatches = Boolean(
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath) &&
        (!requireMatch || (isLeaseHolderAlive(data) && !isClosedBlocking(data)))
      );

      if (requireMatch && (!matchedLease || !lockMatches)) {
        throw new Error(`Work directory lock token is missing, mismatched, or expired: ${workPath}`);
      }
      commitLeaseAndLockUpdate({
        regDir,
        nextEntries: matchedLease ? nextEntries : null,
        lockPath: lockMatches ? lockPath : '',
        nextLock: lockMatches ? mutator({ ...data }) : null,
      });
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, updateBody);
    } else if (requireMatch) {
      throw new Error(`Work directory lock parent does not exist: ${lockPath}`);
    } else {
      updateBody();
    }
  });
}
function updateWorkLeaseChild(workPath, token, childPid, pgid, action) {
  if (!Number.isInteger(childPid) || childPid <= 0) {
    if (action === 'add') {
      throw new Error(`Invalid child PID for work lease registration: ${childPid}`);
    }
    return;
  }
  mutateWorkLeaseState(workPath, token, (rec) => {
    const curChildren = Array.isArray(rec.childPids) ? rec.childPids.filter((p) => Number.isInteger(p) && p > 0) : [];
    let nextChildren;
    let nextPgid = rec.pgid;
    if (action === 'add') {
      nextChildren = curChildren.includes(childPid) ? curChildren : [...curChildren, childPid];
      if (Number.isInteger(pgid) && pgid > 0) nextPgid = pgid;
    } else {
      nextChildren = curChildren.filter((p) => p !== childPid);
      if (nextChildren.length === 0) nextPgid = undefined;
    }
    const updated = { ...rec, childPids: nextChildren };
    if (nextPgid !== undefined) updated.pgid = nextPgid;
    else delete updated.pgid;
    return updated;
  }, { requireMatch: action === 'add' });
}
function markWorkLeaseExecInFlight(workPath, token, execId, action) {
  if (!execId) return;
  mutateWorkLeaseState(workPath, token, (rec) => {
    const cur = Array.isArray(rec.inFlightExecs) ? rec.inFlightExecs.filter((id) => typeof id === 'string' && id) : [];
    const next = action === 'add'
      ? (cur.includes(execId) ? cur : [...cur, execId])
      : cur.filter((id) => id !== execId);
    const updated = { ...rec };
    if (next.length > 0) updated.inFlightExecs = next;
    else delete updated.inFlightExecs;
    return updated;
  }, { requireMatch: action === 'add' });
}
function markWorkLeaseDrainFailed(workPath, token, reason) {
  mutateWorkLeaseState(workPath, token, (rec) => ({
    ...rec,
    drainFailed: true,
    drainReason: String(reason || 'Process tree drain did not complete'),
  }), { requireMatch: false });
}
function isOwnedRegularFileWithSHA(rootReal, relPath, expectedHex) {
  if (typeof relPath !== 'string' || !relPath || path.isAbsolute(relPath) || relPath.split(/[\\/]/).includes('..')) {
    return false;
  }
  if (!isHexSHA256(expectedHex)) return false;
  const candidate = safeChild(rootReal, relPath);
  assertNoSymlinkEscapeInAncestors(rootReal, candidate);
  const st = fs.lstatSync(candidate, {throwIfNoEntry: false});
  if (!st || !st.isFile() || st.isSymbolicLink()) return false;
  return sha(candidate).toLowerCase() === expectedHex.toLowerCase();
}
function buildWorkProvenanceChecks(prov) {
  if (
    !prov ||
    !isHexSHA256(prov.lockSHA256) ||
    !isHexSHA256(prov.managerSHA256) ||
    !Array.isArray(prov.assets) ||
    prov.assets.length === 0
  ) {
    throw new Error('Invalid source-provenance.json');
  }
  const checks = [
    ['vendor/chisacode-remote/package-lock.json', 'SHA256', prov.lockSHA256],
    ['src/main/dshd-remote.js', 'SHA256', prov.managerSHA256],
  ];
  for (const asset of prov.assets) {
    if (
      !asset ||
      typeof asset.stagedPath !== 'string' ||
      !isHexSHA256(asset.sha256) ||
      !Number.isInteger(asset.bytes) ||
      asset.bytes <= 0
    ) {
      throw new Error('Invalid provenance asset entry');
    }
    checks.push([asset.stagedPath, 'SHA256_BYTES', `${asset.sha256}:${asset.bytes}`]);
  }
  return checks;
}
function verifyOwnedOrFreshWorkDirHandle(workPath) {
  validatePlatformDeleterTimeoutEnvs();
  const info = resolveHandleDeleteDirParts(workPath);
  if (info.missing) return;
  const { absDir, parentReal, baseName } = info;
  if (process.platform === 'win32') {
    const b64 = (s) => Buffer.from(s, 'utf8').toString('base64');
    const inspectResp = callWinOwnedDirDeleter(`BEGIN\t${b64(parentReal)}\t${b64(baseName)}\t${b64(WORK_OWNERSHIP_MARKER)}`);
    if (inspectResp === 'MISSING') return;
    if (inspectResp.startsWith('MARKER:')) {
      let validMarker = false;
      try {
        const markerRaw = Buffer.from(inspectResp.slice('MARKER:'.length), 'base64').toString('utf8');
        const marker = JSON.parse(markerRaw);
        validMarker = Boolean(marker && marker.owner === 'whaleisle-mobile-runtime' && marker.format === 1);
      } catch {
        validMarker = false;
      } finally {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
      }
      if (!validMarker) {
        throw new Error(`Refusing to delete existing unowned non-empty work directory: ${absDir}`);
      }
      return;
    }
    if (inspectResp.startsWith('NO_MARKER:')) {
      let entries = [];
      try {
        entries = JSON.parse(Buffer.from(inspectResp.slice('NO_MARKER:'.length), 'base64').toString('utf8'));
      } finally {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
      }
      if (entries.length === 0) return;
      const hasProv = entries.some((e) => e && !e.isDir && !e.isReparse && e.name === 'source-provenance.json');
      if (!hasProv) {
        throw new Error(`Refusing to delete existing unowned non-empty work directory: ${absDir}`);
      }
      const provResp = callWinOwnedDirDeleter(`BEGIN\t${b64(parentReal)}\t${b64(baseName)}\t${b64('source-provenance.json')}`);
      if (provResp === 'MISSING') return;
      if (!provResp.startsWith('MARKER:')) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete existing unowned non-empty work directory: ${absDir}`);
      }
      let checks;
      try {
        const prov = JSON.parse(Buffer.from(provResp.slice('MARKER:'.length), 'base64').toString('utf8'));
        checks = buildWorkProvenanceChecks(prov);
      } catch (provErr) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete existing unowned non-empty work directory (${provErr?.message || provErr}): ${absDir}`);
      }
      const checkArgs = checks.flatMap(([rel, chkMode, chkVal]) => [b64(rel), b64(chkMode), b64(chkVal)]);
      callWinOwnedDirDeleter(`VERIFY_PROV\t${b64('source-provenance.json')}\t${checkArgs.join('\t')}`);
      return;
    }
    try { callWinOwnedDirDeleter('ABORT'); } catch {}
    throw new Error(`Unexpected inspection response from Windows handle deleter: ${inspectResp}`);
  }
  runPosixOwnedDirDeleter({ parentReal, baseName, mode: 'work-inspect-prov', markerName: WORK_OWNERSHIP_MARKER, allowEmpty: true, absDir });
}
function verifyDestOwnershipIdentity(destReal, manifest, build) {
  if (!build || typeof build !== 'object') {
    throw new Error('Missing mobile node-build metadata');
  }
  supportedPlatform(build.platform);
  if (typeof build.arch !== 'string' || !build.arch.trim() || !isHexSHA256(build.nodeSHA256)) {
    throw new Error('Invalid mobile Node build identity');
  }
  if (!manifest || typeof manifest !== 'object' || ![1, 2, 3].includes(manifest.format) || !manifest.files || typeof manifest.files !== 'object') {
    throw new Error('Invalid mobile staging manifest');
  }
  if ((manifest.format === 2 || manifest.format === 3) && (manifest.platform !== build.platform || manifest.arch !== build.arch)) {
    throw new Error('Mobile staging platform mismatch');
  }
  if (!fs.statSync(safeChild(destReal, shellFiles[0]), {throwIfNoEntry: false})?.isFile()) {
    throw new Error(`Mobile runtime resource missing: ${shellFiles[0]}`);
  }
  if (!isOwnedRegularFileWithSHA(destReal, shellFiles[0], manifest.files[shellFiles[0]])) {
    throw new Error(`Mobile runtime identity file tampered: ${shellFiles[0]}`);
  }
  if (manifest.format === 3) {
    if (
      !Object.hasOwn(installedHostVersions, manifest.profile) ||
      !['node', 'electron'].includes(build.runtime) ||
      manifest.harnessPeer?.path !== '../deepseek-harness' ||
      typeof manifest.nodePath !== 'string'
    ) {
      throw new Error('Mobile Node build provenance mismatch');
    }
    if (!fs.statSync(safeChild(destReal, manifest.nodePath), {throwIfNoEntry: false})?.isFile()) {
      throw new Error(`Mobile runtime resource missing: ${manifest.nodePath}`);
    }
    if (
      typeof manifest.files[manifest.nodePath] !== 'string' ||
      manifest.files[manifest.nodePath].toLowerCase() !== build.nodeSHA256.toLowerCase() ||
      !isOwnedRegularFileWithSHA(destReal, manifest.nodePath, build.nodeSHA256)
    ) {
      throw new Error('Mobile Node build provenance mismatch');
    }
    return;
  }
  if (!fs.statSync(safeChild(destReal, 'node-build.json'), {throwIfNoEntry: false})?.isFile()) {
    throw new Error('Mobile runtime resource missing: node-build.json');
  }
  const nodeRel = `node/${nodeRelative(build.platform)}`;
  if (!fs.statSync(safeChild(destReal, nodeRel), {throwIfNoEntry: false})?.isFile()) {
    throw new Error(`Mobile runtime resource missing: ${nodeRel}`);
  }
  if (
    !isOwnedRegularFileWithSHA(destReal, 'node-build.json', manifest.files['node-build.json']) ||
    typeof manifest.files[nodeRel] !== 'string' ||
    manifest.files[nodeRel].toLowerCase() !== build.nodeSHA256.toLowerCase() ||
    !isOwnedRegularFileWithSHA(destReal, nodeRel, build.nodeSHA256)
  ) {
    throw new Error('Mobile Node build provenance mismatch');
  }
}
function assertOwnedOrFreshDestDir(destPath) {
  const st = fs.lstatSync(destPath, {throwIfNoEntry: false});
  if (!st) return;
  if (st.isSymbolicLink() || !st.isDirectory()) {
    throw new Error(`Refusing symbolic-link or non-directory destination directory: ${destPath}`);
  }
  const entries = fs.readdirSync(destPath);
  if (entries.length === 0) return;
  const destReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(destPath)));
  const manifestPath = path.join(destReal, 'staging-manifest.json');
  const buildPath = path.join(destReal, 'node-build.json');
  const mSt = fs.lstatSync(manifestPath, {throwIfNoEntry: false});
  const bSt = fs.lstatSync(buildPath, {throwIfNoEntry: false});
  if (mSt && mSt.isFile() && !mSt.isSymbolicLink() && bSt && bSt.isFile() && !bSt.isSymbolicLink()) {
    try {
      const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
      const build = JSON.parse(fs.readFileSync(buildPath, 'utf8'));
      verifyDestOwnershipIdentity(destReal, manifest, build);
      return;
    } catch {}
  }
  throw new Error(`Refusing to replace existing unowned non-empty destination directory: ${destPath}`);
}
function validateSourceSymlinks(from, to, workRoot, filter, sourceBoundRoot = from) {
  const srcBoundReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(sourceBoundRoot)));
  const srcRoot = resolveNonSymlinkCanonicalPath(from);
  assertNoSymlinkEscapeInAncestors(srcBoundReal, srcRoot);
  const realSrcRoot = realOrAncestor(srcRoot);
  if (!sameOrInsidePath(srcBoundReal, realSrcRoot)) {
    throw new Error(`Resolved source subtree escapes verified source root (${srcBoundReal}): ${from}`);
  }
  const dstRoot = resolveNonSymlinkCanonicalPath(to);
  const workReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(workRoot)));
  assertNoSymlinkEscapeInAncestors(workReal, dstRoot);
  const walk = (srcCur, dstCur) => {
    if (filter && !filter(srcCur)) return;
    const st = fs.lstatSync(srcCur);
    if (st.isSymbolicLink()) {
      const link = fs.readlinkSync(srcCur);
      const lexicalTarget = path.isAbsolute(link)
        ? resolveNonSymlinkCanonicalPath(link)
        : stripWinExtendedPrefix(path.resolve(path.dirname(srcCur), link));
      if (!sameOrInsidePath(srcRoot, lexicalTarget) && !(path.isAbsolute(link) && sameOrInsidePath(realSrcRoot, lexicalTarget))) {
        throw new Error(`Source dependency link escapes target subtree (${from}): ${srcCur} -> ${link}`);
      }
      const realTarget = realOrAncestor(lexicalTarget);
      if (!sameOrInsidePath(realSrcRoot, realTarget) || !sameOrInsidePath(srcBoundReal, realTarget)) {
        throw new Error(`Resolved dependency link escapes target subtree (${from}): ${srcCur} -> ${link}`);
      }
      assertNoSymlinkEscapeInAncestors(workReal, path.dirname(dstCur));
      return;
    }
    if (st.isDirectory()) {
      for (const name of fs.readdirSync(srcCur)) {
        walk(path.join(srcCur, name), path.join(dstCur, name));
      }
    }
  };
  walk(srcRoot, dstRoot);
}
function copy(from, to, filter, workRoot = to, sourceBoundRoot = from) {
  const fromAbs = resolveNonSymlinkCanonicalPath(from);
  const fromReal = realOrAncestor(fromAbs);
  const toAbs = resolveNonSymlinkCanonicalPath(to);
  const rootAbs = realOrAncestor(stripWinExtendedPrefix(path.resolve(workRoot)));
  assertNoSymlinkEscapeInAncestors(rootAbs, toAbs);
  validateSourceSymlinks(fromAbs, toAbs, rootAbs, filter, sourceBoundRoot);
  fs.mkdirSync(path.dirname(toAbs), {recursive:true});
  const toReal = realOrAncestor(toAbs);

  // Copy explicitly rather than calling Node's filtered fs.cpSync: on Windows,
  // Node's filtered fallback calls symlinkSync on directory junctions without
  // 'junction' and fails with EPERM, while also keeping link targets bounded.
  function copyTree(srcCur, dstCur) {
    if (filter && !filter(srcCur)) return;
    assertNoSymlinkEscapeInAncestors(rootAbs, path.dirname(dstCur));
    const st = fs.lstatSync(srcCur);
    if (st.isSymbolicLink()) {
      const link = fs.readlinkSync(srcCur);
      let isDirTarget = false;
      try {
        isDirTarget = fs.statSync(srcCur).isDirectory();
      } catch {}
      fs.mkdirSync(path.dirname(dstCur), {recursive: true});
      if (path.isAbsolute(link)) {
        const linkAbs = resolveNonSymlinkCanonicalPath(link);
        let relative = path.relative(fromAbs, linkAbs);
        if (relative.startsWith('..' + path.sep) || relative === '..' || path.isAbsolute(relative)) {
          const relFromReal = path.relative(fromReal, linkAbs);
          if (!relFromReal.startsWith('..' + path.sep) && relFromReal !== '..' && !path.isAbsolute(relFromReal)) {
            relative = relFromReal;
          } else {
            throw new Error(`External dependency link cannot be staged: ${srcCur}`);
          }
        }
        const resolved = stripWinExtendedPrefix(path.resolve(toAbs, relative));
        if (!sameOrInsidePath(toReal, realOrAncestor(resolved))) {
          throw new Error(`Relocated dependency link escapes staged subtree: ${srcCur} -> ${link}`);
        }
        assertNoSymlinkEscapeInAncestors(toReal, path.dirname(resolved));
        if (process.platform === 'win32' && isDirTarget) {
          fs.symlinkSync(resolved, dstCur, 'junction');
        } else {
          fs.symlinkSync(path.relative(path.dirname(dstCur), resolved), dstCur, isDirTarget ? 'dir' : undefined);
        }
      } else {
        const resolved = stripWinExtendedPrefix(path.resolve(path.dirname(dstCur), link));
        if (!sameOrInsidePath(toReal, realOrAncestor(resolved))) {
          throw new Error(`Relative dependency link escapes staged subtree: ${srcCur} -> ${link}`);
        }
        assertNoSymlinkEscapeInAncestors(toReal, path.dirname(resolved));
        if (process.platform === 'win32' && isDirTarget) {
          try {
            fs.symlinkSync(link, dstCur, 'dir');
          } catch {
            fs.symlinkSync(resolved, dstCur, 'junction');
          }
        } else {
          fs.symlinkSync(link, dstCur, isDirTarget ? 'dir' : undefined);
        }
      }
      return;
    }
    if (st.isDirectory()) {
      fs.mkdirSync(dstCur, {recursive: true});
      for (const name of fs.readdirSync(srcCur)) {
        copyTree(path.join(srcCur, name), path.join(dstCur, name));
      }
      return;
    }
    fs.mkdirSync(path.dirname(dstCur), {recursive: true});
    fs.copyFileSync(srcCur, dstCur);
    if (process.platform !== 'win32') {
      fs.chmodSync(dstCur, st.mode & 0o777);
    }
  }
  copyTree(fromAbs, toAbs);
}
export function prepare(source, work, modelFile = '', extraProtected = []) {
  const sourcePath = realOrAncestor(normalizeSafePath(source, 'Source directory'));
  const workPath = assertDisjointWorkRoot(sourcePath, work);
  const hasModelFile = typeof modelFile === 'string' && modelFile.trim() !== '';
  const modelPath = hasModelFile
    ? realOrAncestor(normalizeSafePath(modelFile, 'Model file'))
    : resolveDefaultSourceModelPath(sourcePath);
  assertDisjointWorkRoot(modelPath, workPath);
  for (const protectedRoot of [...getWorkProtectedRoots(), ...extraProtected]) {
    if (protectedRoot && String(protectedRoot).trim()) {
      const protPath = realOrAncestor(normalizeSafePath(String(protectedRoot), 'Protected directory'));
      assertDisjointWorkRoot(protPath, workPath);
    }
  }
  return withWorkLease(workPath, () => {
    verifyOwnedOrFreshWorkDirHandle(workPath);
    if (!fs.statSync(modelPath, {throwIfNoEntry:false})?.isFile()) {
      throw new Error(`Mobile runtime resource missing: ${sourceAssets[0]}. Supply the verified local model using -SileroVadFile or WHALEISLE_SILERO_VAD_FILE.`);
    }
    if (fs.statSync(modelPath).size !== assetPin.bytes || sha(modelPath) !== assetPin.sha256) {
      throw new Error('Silero VAD model checksum mismatch; expected the pinned original asset. Source/work trees were not modified.');
    }
    assertFiles(sourcePath, [...shellFiles, 'mobile/web/index.html', 'scripts/bundle-chisacode-mobile-client.mjs',
      'vendor/chisacode-remote/package.json', 'vendor/chisacode-remote/package-lock.json']);
    // A fresh work tree prevents stale dist/native outputs from qualifying as a build.
    removeOwnedWorkDir(workPath, { allowEmpty: true, allowVerifiedProvenance: true });
    fs.mkdirSync(workPath, {recursive:true});
    fs.writeFileSync(path.join(workPath, WORK_OWNERSHIP_MARKER), JSON.stringify({
      owner: 'whaleisle-mobile-runtime',
      format: 1,
      pid: process.pid,
    }, null, 2));
    for (const f of shellFiles) copy(path.join(sourcePath,f), path.join(workPath,f), undefined, workPath, sourcePath);
    copy(path.join(sourcePath,'mobile/web'), path.join(workPath,'mobile/web'), undefined, workPath, sourcePath);
    copy(path.join(sourcePath,'scripts/bundle-chisacode-mobile-client.mjs'), path.join(workPath,'scripts/bundle-chisacode-mobile-client.mjs'), undefined, workPath, sourcePath);
    copy(path.join(sourcePath,'vendor/chisacode-remote'), path.join(workPath,'vendor/chisacode-remote'),
      p => !['node_modules','.git','.tmp','dist'].includes(path.basename(p)), workPath, sourcePath);
    copy(modelPath, path.join(workPath, sourceAssets[0]), undefined, workPath, modelPath);
    const supplements = [];
    const qrPath='vendor/chisacode-remote/packages/server/src/share/QRCode.ts';
    const qrDest = path.join(workPath, qrPath);
    assertNoSymlinkEscapeInAncestors(workPath, qrDest);
    if(!fs.existsSync(qrDest)) {
      const anchor=path.join(workPath,'vendor/chisacode-remote/packages/server/src/server/pairing-qr.ts');
      assertNoSymlinkEscapeInAncestors(workPath, anchor);
      const original=fileURLToPath(new URL('./mobile-runtime-source/QRCode.ts',import.meta.url));
      if(sha(anchor)!=='dccaf9a9b2d992cfe40e7e816aa6f3c27bf093e9b7bf8aca9fa1630eaa03737d' || sha(original)!=='fc57907f2bbd8797c8ed9f3cb8b2f7d2d413f4bc30e2e56b4e7869206603fcf0') throw new Error('Missing QRCode source does not match the pinned supported snapshot');
      copy(original, qrDest, undefined, workPath, original);
      supplements.push({path:qrPath,repository:'https://github.com/ChisaAlter/WhaleIsle',commit:'90465b67ec16765631d54c195af19d9ff3c3a770',sha256:sha(original),reason:'Missing original shared source; importing pairing-qr.ts matches the fixed source byte-for-byte.'});
    }
    const provDest = path.join(workPath,'source-provenance.json');
    assertNoSymlinkEscapeInAncestors(workPath, provDest);
    const pkg = JSON.parse(fs.readFileSync(path.join(workPath,'vendor/chisacode-remote/package.json')));
    fs.writeFileSync(provDest, JSON.stringify({
      repository:pkg.repository, version:pkg.version, sourceSupplements:supplements,
      lockSHA256:sha(path.join(workPath,'vendor/chisacode-remote/package-lock.json')),
      managerSHA256:sha(path.join(workPath,'src/main/dshd-remote.js')),
      assets: [{...assetPin, suppliedVia: hasModelFile ? 'explicit-local-file' : 'source-snapshot', stagedPath: sourceAssets[0]}],
    },null,2));
  });
}
// Use the official JS API: esbuild/bin/esbuild can become a native ELF/Mach-O
// executable after install, so passing that entry to `node` is not portable.
export function bundle(work) {
  const workPath = normalizeWorkLockRoot(work);
  return withWorkLease(workPath, () => {
    const nm=path.join(workPath,'vendor/chisacode-remote/node_modules');
    const require=createRequire(path.join(workPath,'vendor/chisacode-remote/package.json'));
    require('esbuild').buildSync({entryPoints:[path.join(workPath,'mobile/web/chisacode/entry.mjs')],
      outfile:path.join(workPath,'mobile/web/chisacode/daemon-client.bundle.js'),bundle:true,
      format:'esm',platform:'browser',target:'es2022',sourcemap:true,nodePaths:[nm]});
  });
}
export function record(work) {
  const workPath = normalizeWorkLockRoot(work);
  return withWorkLease(workPath, () => {
    const require=createRequire(path.join(workPath,'vendor/chisacode-remote/package.json'));
    const Database=require('better-sqlite3');
    const db=new Database(':memory:');
    try {db.prepare('select 1').get();} finally {db.close();}
    require('node-pty'); // Load the binding, never create a terminal/process.
    fs.writeFileSync(path.join(workPath,'node-build.json'),JSON.stringify({platform:process.platform,
      arch:process.arch,node:process.version,abi:process.versions.modules,nodeSHA256:sha(process.execPath)},null,2));
  });
}
export function composeHarnessScope(root, stageBoundRoot = root) {
  const boundReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(stageBoundRoot)));
  const rootReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(root)));
  assertNoSymlinkEscapeInAncestors(boundReal, rootReal);
  const names=required.filter(f=>f.startsWith('vendor/deepseek-harness/node_modules/@deepseek-ai/')).map(f=>f.split('/')[4]);
  const packages=new Map();
  for(const category of fs.readdirSync(path.join(rootReal,'packages'))) {
    const dir=path.join(rootReal,'packages',category);
    if(fs.lstatSync(dir).isSymbolicLink() || !fs.statSync(dir).isDirectory()) continue;
    for(const name of fs.readdirSync(dir)) {
      const packageDir=path.join(dir,name), manifest=path.join(packageDir,'package.json');
      if(!fs.lstatSync(packageDir).isSymbolicLink() && fs.statSync(manifest,{throwIfNoEntry:false})?.isFile()) packages.set(JSON.parse(fs.readFileSync(manifest)).name,packageDir);
    }
  }
  for(const name of names) {
    const link=path.join(rootReal,'node_modules/@deepseek-ai',name);
    assertNoSymlinkEscapeInAncestors(boundReal, path.dirname(link));
    const entryPath = path.join(link, 'lib', 'index.js');
    if(fs.existsSync(entryPath)) {
      const realPkg = realOrAncestor(stripWinExtendedPrefix(path.resolve(link)));
      const realEntry = realOrAncestor(stripWinExtendedPrefix(path.resolve(entryPath)));
      if (!sameOrInsidePath(rootReal, realPkg) || !sameOrInsidePath(rootReal, realEntry) || !sameOrInsidePath(boundReal, realEntry)) {
        throw new Error(`Resolved Harness package escapes target subtree (${root}): ${link}`);
      }
      const entryStat = fs.statSync(realEntry, {throwIfNoEntry: false});
      if (!entryStat || !entryStat.isFile()) {
        throw new Error(`Harness package entry is not a regular file: ${entryPath}`);
      }
      continue;
    }
    const source=packages.get('@deepseek-ai/'+name);
    if(!source) throw new Error(`Built Harness package missing: ${name}`);
    assertNoSymlinkEscapeInAncestors(rootReal, source);
    assertFiles(source,['lib/index.js']);
    if(fs.lstatSync(link,{throwIfNoEntry:false})) throw new Error(`Incomplete existing Harness package link: ${name}`);
    fs.mkdirSync(path.dirname(link),{recursive:true});
    assertNoSymlinkEscapeInAncestors(boundReal, path.dirname(link));
    fs.symlinkSync(path.relative(path.dirname(link),source),link,process.platform==='win32'?'junction':undefined);
  }
}
function writeStageTx(txPath, record) {
  const tmpTx = `${txPath}.tmp.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
  fs.writeFileSync(tmpTx, JSON.stringify(record, null, 2) + '\n');
  fs.renameSync(tmpTx, txPath);
}

function writeStageMarkerFile(dirPath, markerName, txId, destReal) {
  const dirReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(dirPath)));
  const markerPath = safeChild(dirReal, markerName);
  assertNoSymlinkEscapeInAncestors(dirReal, markerPath);
  const tmpMarkerPath = safeChild(dirReal, `${markerName}.tmp.${process.pid}.${crypto.randomBytes(4).toString('hex')}`);
  assertNoSymlinkEscapeInAncestors(dirReal, tmpMarkerPath);
  const payload = JSON.stringify({
    owner: STAGE_TX_OWNER,
    format: 1,
    txId,
    dest: destReal,
    pid: process.pid,
    createdAt: Date.now(),
  }, null, 2) + '\n';
  let fd;
  try {
    fd = fs.openSync(tmpMarkerPath, 'wx');
    fs.writeFileSync(fd, payload);
    fs.closeSync(fd);
    fd = undefined;
    fs.renameSync(tmpMarkerPath, markerPath);
  } catch (err) {
    if (fd !== undefined) {
      try {
        fs.closeSync(fd);
      } catch {}
    }
    fs.rmSync(tmpMarkerPath, {force: true});
    throw err;
  }
}

function writeStageCandidateMarker(dirPath, txId, destReal) {
  writeStageMarkerFile(dirPath, STAGE_CANDIDATE_MARKER, txId, destReal);
}

function writeStageBackupCleanupMarker(dirPath, txId, destReal) {
  writeStageMarkerFile(dirPath, STAGE_BACKUP_CLEANUP_MARKER, txId, destReal);
}

function isOwnedDirWithMarker(dirPath, markerName, destReal, txId) {
  const st = fs.lstatSync(dirPath, {throwIfNoEntry: false});
  if (!st || st.isSymbolicLink() || !st.isDirectory()) return false;
  const dirReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(dirPath)));
  const markerPath = path.join(dirReal, markerName);
  const mSt = fs.lstatSync(markerPath, {throwIfNoEntry: false});
  if (!mSt || !mSt.isFile() || mSt.isSymbolicLink()) return false;
  try {
    const marker = JSON.parse(fs.readFileSync(markerPath, 'utf8'));
    return Boolean(
      marker &&
      marker.owner === STAGE_TX_OWNER &&
      marker.format === 1 &&
      marker.txId === txId &&
      typeof marker.dest === 'string' &&
      sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(marker.dest))), destReal)
    );
  } catch {
    return false;
  }
}

function isOwnedBackupCleanupDir(dirPath, destReal, txId) {
  return isOwnedDirWithMarker(dirPath, STAGE_BACKUP_CLEANUP_MARKER, destReal, txId);
}

const MOBILE_WIN_OWNED_DIR_DELETER_PS = String.raw`
$ErrorActionPreference = 'Stop'
$cs = @'
using System;
using System.Collections.Generic;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Threading;

public static class MobileWinOwnedDirDeleter {
    [StructLayout(LayoutKind.Sequential)]
    public struct UNICODE_STRING {
        public ushort Length, MaximumLength;
        public IntPtr Buffer;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct OBJECT_ATTRIBUTES {
        public int Length;
        public IntPtr RootDirectory, ObjectName;
        public uint Attributes;
        public IntPtr SecurityDescriptor, SecurityQualityOfService;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct IO_STATUS_BLOCK {
        public IntPtr Status, Information;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct BY_HANDLE_FILE_INFORMATION {
        public uint FileAttributes;
        public System.Runtime.InteropServices.ComTypes.FILETIME CreationTime, LastAccessTime, LastWriteTime;
        public uint VolumeSerialNumber, FileSizeHigh, FileSizeLow, NumberOfLinks, FileIndexHigh, FileIndexLow;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct FILE_DISPOSITION_INFO {
        [MarshalAs(UnmanagedType.U1)]
        public bool DeleteFile;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct FILE_BASIC_INFO {
        public long CreationTime, LastAccessTime, LastWriteTime, ChangeTime;
        public uint FileAttributes;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct FILE_FULL_DIR_INFO {
        public uint NextEntryOffset, FileIndex;
        public long CreationTime, LastAccessTime, LastWriteTime, ChangeTime, EndOfFile, AllocationSize;
        public uint FileAttributes, FileNameLength, EaSize;
        public char FileName;
    }
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern IntPtr CreateFileW(string name, uint access, uint share, IntPtr sec, uint disp, uint flags, IntPtr tmpl);
    [DllImport("ntdll.dll")]
    public static extern uint NtOpenFile(out IntPtr handle, uint access, ref OBJECT_ATTRIBUTES oa, out IO_STATUS_BLOCK iosb, uint share, uint opts);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool GetFileInformationByHandle(IntPtr h, out BY_HANDLE_FILE_INFORMATION info);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool GetFileInformationByHandleEx(IntPtr h, int cls, IntPtr buf, uint sz);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool SetFileInformationByHandle(IntPtr h, int cls, IntPtr buf, uint sz);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool ReadFile(IntPtr h, byte[] buf, uint toRead, out uint read, IntPtr overlapped);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern uint GetFinalPathNameByHandleW(IntPtr h, StringBuilder buf, uint len, uint flags);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern IntPtr OpenProcess(uint access, bool inherit, uint pid);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern uint WaitForSingleObject(IntPtr h, uint ms);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool CloseHandle(IntPtr h);

    private static IntPtr hParent = IntPtr.Zero;
    private static IntPtr hRoot = IntPtr.Zero;
    private static IntPtr hMarker = IntPtr.Zero;
    private static BY_HANDLE_FILE_INFORMATION rootInfo;
    private static BY_HANDLE_FILE_INFORMATION markerInfo;

    private static void CloseIfValid(ref IntPtr h) {
        if (h != IntPtr.Zero && h != new IntPtr(-1)) {
            CloseHandle(h);
        }
        h = IntPtr.Zero;
    }

    public static void Abort() {
        CloseIfValid(ref hMarker);
        CloseIfValid(ref hRoot);
        CloseIfValid(ref hParent);
    }

    private static string StripExtended(string p) {
        if (p.StartsWith(@"\\?\UNC\", StringComparison.OrdinalIgnoreCase)) return @"\\" + p.Substring(8);
        if (p.StartsWith(@"\\?\")) return p.Substring(4);
        return p;
    }

    private static string GetFinalPath(IntPtr h) {
        var sb = new StringBuilder(32768);
        uint n = GetFinalPathNameByHandleW(h, sb, (uint)sb.Capacity, 0);
        if (n == 0 || n >= sb.Capacity) throw new IOException("GetFinalPathNameByHandleW failed: " + Marshal.GetLastWin32Error());
        return StripExtended(sb.ToString());
    }

    private static uint TryOpenRel(IntPtr parent, string name, uint access, uint share, uint opts, out IntPtr handle) {
        handle = IntPtr.Zero;
        if (string.IsNullOrEmpty(name) || name == "." || name == ".." || name.IndexOfAny(new char[] { '\\', '/' }) >= 0) {
            throw new IOException("Invalid relative entry name: " + name);
        }
        IntPtr strBuf = Marshal.StringToHGlobalUni(name);
        IntPtr usBuf = Marshal.AllocHGlobal(Marshal.SizeOf(typeof(UNICODE_STRING)));
        try {
            var us = new UNICODE_STRING { Length = (ushort)(name.Length * 2), MaximumLength = (ushort)(name.Length * 2 + 2), Buffer = strBuf };
            Marshal.StructureToPtr(us, usBuf, false);
            var oa = new OBJECT_ATTRIBUTES { Length = Marshal.SizeOf(typeof(OBJECT_ATTRIBUTES)), RootDirectory = parent, ObjectName = usBuf, Attributes = 0x40u };
            IO_STATUS_BLOCK iosb;
            return NtOpenFile(out handle, access, ref oa, out iosb, share, opts);
        } finally {
            Marshal.FreeHGlobal(usBuf);
            Marshal.FreeHGlobal(strBuf);
        }
    }

    private static IntPtr OpenRel(IntPtr parent, string name, uint access, uint share, uint opts) {
        IntPtr h;
        uint st = TryOpenRel(parent, name, access, share, opts, out h);
        if (st != 0) throw new IOException("NtOpenFile failed 0x" + st.ToString("X8") + " for " + name);
        return h;
    }

    private static void DeleteByHandle(IntPtr h, uint attrs) {
        if ((attrs & 0x1u) != 0) {
            int bsz = Marshal.SizeOf(typeof(FILE_BASIC_INFO));
            IntPtr bptr = Marshal.AllocHGlobal(bsz);
            try {
                uint nextAttrs = attrs & ~0x1u;
                if (nextAttrs == 0) nextAttrs = 0x80u;
                var basic = new FILE_BASIC_INFO { FileAttributes = nextAttrs };
                Marshal.StructureToPtr(basic, bptr, false);
                if (!SetFileInformationByHandle(h, 0, bptr, (uint)bsz)) throw new IOException("ClearReadOnly failed: " + Marshal.GetLastWin32Error());
            } finally { Marshal.FreeHGlobal(bptr); }
        }
        int sz = Marshal.SizeOf(typeof(FILE_DISPOSITION_INFO));
        IntPtr ptr = Marshal.AllocHGlobal(sz);
        try {
            Marshal.WriteByte(ptr, 0, 1);
            if (!SetFileInformationByHandle(h, 4, ptr, (uint)sz)) throw new IOException("FileDispositionInfo failed: " + Marshal.GetLastWin32Error());
        } finally { Marshal.FreeHGlobal(ptr); }
    }

    private sealed class DirEntryItem {
        public string Name;
        public uint Attrs;
    }

    private static List<DirEntryItem> ListRel(IntPtr hd) {
        var list = new List<DirEntryItem>();
        int bufSz = 65536;
        IntPtr buf = Marshal.AllocHGlobal(bufSz);
        int nameOff = (int)Marshal.OffsetOf(typeof(FILE_FULL_DIR_INFO), "FileName");
        try {
            int cls = 15; // FileFullDirectoryRestartInfo
            while (true) {
                if (!GetFileInformationByHandleEx(hd, cls, buf, (uint)bufSz)) {
                    int err = Marshal.GetLastWin32Error();
                    if (err == 18 || err == 2) break;
                    throw new IOException("GetFileInformationByHandleEx failed: " + err);
                }
                cls = 14; // FileFullDirectoryInfo
                int off = 0;
                while (true) {
                    var info = (FILE_FULL_DIR_INFO)Marshal.PtrToStructure(new IntPtr(buf.ToInt64() + off), typeof(FILE_FULL_DIR_INFO));
                    string name = Marshal.PtrToStringUni(new IntPtr(buf.ToInt64() + off + nameOff), (int)(info.FileNameLength / 2));
                    if (name != "." && name != "..") {
                        list.Add(new DirEntryItem { Name = name, Attrs = info.FileAttributes });
                    }
                    if (info.NextEntryOffset == 0) break;
                    off += (int)info.NextEntryOffset;
                }
            }
        } finally { Marshal.FreeHGlobal(buf); }
        return list;
    }

    private static byte[] ReadHandleAll(IntPtr h) {
        using (var ms = new MemoryStream()) {
            byte[] chunk = new byte[16384];
            uint nRead;
            while (true) {
                if (!ReadFile(h, chunk, (uint)chunk.Length, out nRead, IntPtr.Zero)) {
                    throw new IOException("ReadFile failed: " + Marshal.GetLastWin32Error());
                }
                if (nRead == 0) break;
                ms.Write(chunk, 0, (int)nRead);
                if (ms.Length > 16 * 1024 * 1024) throw new IOException("Ownership marker exceeds 16 MiB");
            }
            return ms.ToArray();
        }
    }

    private static void CleanDirRel(IntPtr hd, string skipName) {
        foreach (var item in ListRel(hd)) {
            if (!string.IsNullOrEmpty(skipName) && string.Equals(item.Name, skipName, StringComparison.OrdinalIgnoreCase)) continue;
            IntPtr hc = OpenRel(hd, item.Name, 0x00110181u, 3u, 0x00200020u);
            try {
                BY_HANDLE_FILE_INFORMATION cfi;
                if (!GetFileInformationByHandle(hc, out cfi)) throw new IOException("GetFileInformationByHandle(child) failed: " + Marshal.GetLastWin32Error());
                if ((cfi.FileAttributes & 0x400u) != 0) {
                    DeleteByHandle(hc, cfi.FileAttributes);
                } else if ((cfi.FileAttributes & 0x10u) != 0) {
                    CleanDirRel(hc, null);
                    DeleteByHandle(hc, cfi.FileAttributes);
                } else {
                    DeleteByHandle(hc, cfi.FileAttributes);
                }
            } finally { CloseHandle(hc); }
        }
        foreach (var rem in ListRel(hd)) {
            if (!string.IsNullOrEmpty(skipName) && string.Equals(rem.Name, skipName, StringComparison.OrdinalIgnoreCase)) continue;
            throw new IOException("Unexpected leftover entry after handle cleanup: " + rem.Name);
        }
    }

    private static void VerifyPinnedRoot() {
        BY_HANDLE_FILE_INFORMATION cur;
        if (!GetFileInformationByHandle(hRoot, out cur)) throw new IOException("Root handle verification failed: " + Marshal.GetLastWin32Error());
        if (cur.VolumeSerialNumber != rootInfo.VolumeSerialNumber || cur.FileIndexHigh != rootInfo.FileIndexHigh || cur.FileIndexLow != rootInfo.FileIndexLow) {
            throw new IOException("Owned cleanup directory identity changed");
        }
    }

    public static string BeginInspect(string parentReal, string baseName, string markerName) {
        Abort();
        IntPtr hp = CreateFileW(parentReal, 0x00100001u, 7u, IntPtr.Zero, 3u, 0x02200000u, IntPtr.Zero);
        if (hp == new IntPtr(-1)) {
            int err = Marshal.GetLastWin32Error();
            if (err == 2 || err == 3) return "MISSING";
            throw new IOException("CreateFileW(parent) failed: " + err);
        }
        hParent = hp;
        BY_HANDLE_FILE_INFORMATION pfi;
        if (!GetFileInformationByHandle(hParent, out pfi)) throw new IOException("Parent handle info failed: " + Marshal.GetLastWin32Error());
        if ((pfi.FileAttributes & 0x400u) != 0 || (pfi.FileAttributes & 0x10u) == 0) {
            throw new IOException("Cleanup parent directory is symlink or non-directory");
        }
        string finalParent = GetFinalPath(hParent);
        if (!string.Equals(finalParent.TrimEnd('\\'), parentReal.TrimEnd('\\'), StringComparison.OrdinalIgnoreCase)) {
            throw new IOException("Cleanup parent realpath mismatch");
        }

        IntPtr hr;
        uint st = TryOpenRel(hParent, baseName, 0x00110181u, 3u, 0x00200021u, out hr);
        if (st == 0xC0000034u || st == 0xC000003Au) {
            Abort();
            return "MISSING";
        }
        if (st == 0xC0000103u || st == 0xC0000275u) {
            Abort();
            throw new IOException("Refusing to delete symlink or non-directory cleanup root");
        }
        if (st != 0) {
            Abort();
            throw new IOException("NtOpenFile(root) failed: 0x" + st.ToString("X8"));
        }
        hRoot = hr;
        if (!GetFileInformationByHandle(hRoot, out rootInfo)) throw new IOException("Root handle info failed: " + Marshal.GetLastWin32Error());
        if ((rootInfo.FileAttributes & 0x400u) != 0 || (rootInfo.FileAttributes & 0x10u) == 0) {
            throw new IOException("Refusing to delete symlink or non-directory cleanup root");
        }
        string finalRoot = GetFinalPath(hRoot);
        string expectedFinalRoot = Path.Combine(finalParent, baseName);
        if (!string.Equals(finalRoot.TrimEnd('\\'), expectedFinalRoot.TrimEnd('\\'), StringComparison.OrdinalIgnoreCase)) {
            throw new IOException("Cleanup directory realpath diverged from parent path");
        }

        IntPtr hm;
        uint mst = TryOpenRel(hRoot, markerName, 0x00110181u, 3u, 0x00200020u, out hm);
        if (mst == 0xC0000034u) {
            var entries = ListRel(hRoot);
            var sb = new StringBuilder();
            sb.Append("[");
            for (int i = 0; i < entries.Count; i++) {
                if (i > 0) sb.Append(",");
                var e = entries[i];
                bool isDir = (e.Attrs & 0x10u) != 0;
                bool isReparse = (e.Attrs & 0x400u) != 0;
                sb.Append("{\"name\":\"").Append(e.Name.Replace("\\", "\\\\").Replace("\"", "\\\"")).Append("\",\"isDir\":").Append(isDir ? "true" : "false").Append(",\"isReparse\":").Append(isReparse ? "true" : "false").Append("}");
            }
            sb.Append("]");
            return "NO_MARKER:" + Convert.ToBase64String(Encoding.UTF8.GetBytes(sb.ToString()));
        }
        if (mst != 0) throw new IOException("NtOpenFile(marker) failed: 0x" + mst.ToString("X8"));
        hMarker = hm;
        if (!GetFileInformationByHandle(hMarker, out markerInfo)) throw new IOException("Marker handle info failed: " + Marshal.GetLastWin32Error());
        if ((markerInfo.FileAttributes & 0x410u) != 0) throw new IOException("Refusing non-regular or symlink ownership marker");
        if (markerInfo.NumberOfLinks != 1) throw new IOException("Ownership marker failed link-count verification");
        byte[] rawMarker = ReadHandleAll(hMarker);
        return "MARKER:" + Convert.ToBase64String(rawMarker);
    }

    public static void CommitMarker(string markerName) {
        try {
            VerifyPinnedRoot();
            CleanDirRel(hRoot, markerName);
            VerifyPinnedRoot();
            DeleteByHandle(hMarker, markerInfo.FileAttributes);
            CloseIfValid(ref hMarker);
            VerifyPinnedRoot();
            DeleteByHandle(hRoot, rootInfo.FileAttributes);
        } finally {
            Abort();
        }
    }

    public static void CommitEmpty(HashSet<string> allowedNames) {
        try {
            VerifyPinnedRoot();
            foreach (var item in ListRel(hRoot)) {
                if (allowedNames == null || !allowedNames.Contains(item.Name)) {
                    throw new IOException("Refusing unvalidated entry appeared before empty cleanup commit: " + item.Name);
                }
                IntPtr hc = OpenRel(hRoot, item.Name, 0x00110181u, 3u, 0x00200020u);
                try {
                    BY_HANDLE_FILE_INFORMATION cfi;
                    if (!GetFileInformationByHandle(hc, out cfi)) throw new IOException("Entry handle info failed: " + Marshal.GetLastWin32Error());
                    if ((cfi.FileAttributes & 0x410u) != 0 || cfi.NumberOfLinks != 1) {
                        throw new IOException("Refusing unexpected non-regular entry in empty cleanup dir: " + item.Name);
                    }
                    DeleteByHandle(hc, cfi.FileAttributes);
                } finally { CloseHandle(hc); }
            }
            if (ListRel(hRoot).Count != 0) throw new IOException("Directory not empty before root removal");
            VerifyPinnedRoot();
            DeleteByHandle(hRoot, rootInfo.FileAttributes);
        } finally {
            Abort();
        }
    }

    private static void VerifyRelProvenanceEntry(string relPath, string mode, string expectedVal) {
        if (string.IsNullOrEmpty(relPath) || string.IsNullOrEmpty(expectedVal)) {
            throw new IOException("Invalid provenance verification target");
        }
        string[] rawParts = relPath.Split(new char[] { '/', '\\' });
        var parts = new List<string>();
        foreach (string s in rawParts) {
            if (string.IsNullOrEmpty(s) || s == "." || s == "..") {
                throw new IOException("Invalid provenance relative path: " + relPath);
            }
            parts.Add(s);
        }
        IntPtr cur = hRoot;
        var openedDirs = new List<IntPtr>();
        IntPtr hFile = IntPtr.Zero;
        try {
            for (int i = 0; i < parts.Count - 1; i++) {
                IntPtr sub = OpenRel(cur, parts[i], 0x00100081u, 7u, 0x00200021u);
                openedDirs.Add(sub);
                BY_HANDLE_FILE_INFORMATION dfi;
                if (!GetFileInformationByHandle(sub, out dfi)) throw new IOException("Provenance dir info failed: " + Marshal.GetLastWin32Error());
                if ((dfi.FileAttributes & 0x400u) != 0 || (dfi.FileAttributes & 0x10u) == 0) {
                    throw new IOException("Refusing symlink or non-directory in provenance path: " + relPath);
                }
                cur = sub;
            }
            hFile = OpenRel(cur, parts[parts.Count - 1], 0x00100081u, 7u, 0x00200020u);
            BY_HANDLE_FILE_INFORMATION ffi;
            if (!GetFileInformationByHandle(hFile, out ffi)) throw new IOException("Provenance file info failed: " + Marshal.GetLastWin32Error());
            if ((ffi.FileAttributes & 0x410u) != 0 || ffi.NumberOfLinks != 1) {
                throw new IOException("Refusing non-regular or multi-linked provenance file: " + relPath);
            }
            string expectedHex = expectedVal;
            if (mode == "SHA256_BYTES") {
                int sepIdx = expectedVal.IndexOf(':');
                if (sepIdx <= 0 || sepIdx >= expectedVal.Length - 1) {
                    throw new IOException("Invalid SHA256_BYTES expectation for " + relPath);
                }
                expectedHex = expectedVal.Substring(0, sepIdx);
                ulong expectedBytes;
                if (!ulong.TryParse(expectedVal.Substring(sepIdx + 1), out expectedBytes) || expectedBytes == 0) {
                    throw new IOException("Invalid expected size for " + relPath);
                }
                ulong actualBytes = (((ulong)ffi.FileSizeHigh) << 32) | ffi.FileSizeLow;
                if (actualBytes != expectedBytes) {
                    throw new IOException("Provenance byte-size mismatch for " + relPath);
                }
            } else if (mode != "SHA256") {
                throw new IOException("Unsupported provenance check mode: " + mode);
            }
            using (var sha = SHA256.Create()) {
                byte[] buf = new byte[65536];
                uint nRead;
                while (true) {
                    if (!ReadFile(hFile, buf, (uint)buf.Length, out nRead, IntPtr.Zero)) {
                        throw new IOException("Provenance ReadFile failed: " + Marshal.GetLastWin32Error());
                    }
                    if (nRead == 0) break;
                    sha.TransformBlock(buf, 0, (int)nRead, null, 0);
                }
                sha.TransformFinalBlock(new byte[0], 0, 0);
                var sbHex = new StringBuilder(64);
                foreach (byte b in sha.Hash) sbHex.Append(b.ToString("x2"));
                if (!string.Equals(sbHex.ToString(), expectedHex, StringComparison.OrdinalIgnoreCase)) {
                    throw new IOException("Provenance SHA-256 mismatch for " + relPath);
                }
            }
        } finally {
            CloseIfValid(ref hFile);
            for (int i = openedDirs.Count - 1; i >= 0; i--) {
                IntPtr d = openedDirs[i];
                CloseIfValid(ref d);
            }
        }
    }

    public static void CommitProvenance(string markerName, List<string[]> checks) {
        try {
            VerifyPinnedRoot();
            if (checks == null || checks.Count == 0) throw new IOException("Missing provenance file checks");
            foreach (var item in checks) {
                VerifyRelProvenanceEntry(item[0], item[1], item[2]);
            }
            CommitMarker(markerName);
        } finally {
            Abort();
        }
    }

    public static void VerifyProvenanceOnly(List<string[]> checks) {
        try {
            VerifyPinnedRoot();
            if (checks == null || checks.Count == 0) throw new IOException("Missing provenance file checks");
            foreach (var item in checks) {
                VerifyRelProvenanceEntry(item[0], item[1], item[2]);
            }
        } finally {
            Abort();
        }
    }

    public static void Loop(uint parentPid) {
        IntPtr hOwner = OpenProcess(0x00100000u, false, parentPid);
        if (hOwner != IntPtr.Zero) {
            Thread w = new Thread(() => {
                try { WaitForSingleObject(hOwner, 0xFFFFFFFFu); } finally { CloseHandle(hOwner); }
                Abort();
                Environment.Exit(0);
            });
            w.IsBackground = true;
            w.Start();
        }
        Console.Out.WriteLine("READY");
        Console.Out.Flush();
        string line;
        while ((line = Console.In.ReadLine()) != null) {
            string[] parts = line.Split('\t');
            string reqId = (parts.Length >= 3 && parts[0] == "REQ" && !string.IsNullOrEmpty(parts[1])) ? parts[1] : "0";
            string resp;
            try {
                if (parts.Length < 3 || parts[0] != "REQ" || string.IsNullOrEmpty(parts[1])) {
                    throw new IOException("Malformed request envelope");
                }
                string cmd = parts[2];
                if (cmd == "BEGIN") {
                    string pReal = Encoding.UTF8.GetString(Convert.FromBase64String(parts[3]));
                    string bName = Encoding.UTF8.GetString(Convert.FromBase64String(parts[4]));
                    string mName = Encoding.UTF8.GetString(Convert.FromBase64String(parts[5]));
                    resp = "OK:" + BeginInspect(pReal, bName, mName);
                } else if (cmd == "COMMIT_MARKER") {
                    string mName = Encoding.UTF8.GetString(Convert.FromBase64String(parts[3]));
                    CommitMarker(mName);
                    resp = "OK:DONE";
                } else if (cmd == "COMMIT_PROV" || cmd == "VERIFY_PROV") {
                    string mName = Encoding.UTF8.GetString(Convert.FromBase64String(parts[3]));
                    var checks = new List<string[]>();
                    for (int i = 4; i + 2 < parts.Length; i += 3) {
                        string rel = Encoding.UTF8.GetString(Convert.FromBase64String(parts[i]));
                        string chkMode = Encoding.UTF8.GetString(Convert.FromBase64String(parts[i + 1]));
                        string chkVal = Encoding.UTF8.GetString(Convert.FromBase64String(parts[i + 2]));
                        checks.Add(new string[] { rel, chkMode, chkVal });
                    }
                    if (cmd == "VERIFY_PROV") {
                        VerifyProvenanceOnly(checks);
                        resp = "OK:VERIFIED";
                    } else {
                        CommitProvenance(mName, checks);
                        resp = "OK:DONE";
                    }
                } else if (cmd == "COMMIT_EMPTY") {
                    var allowed = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
                    for (int i = 3; i < parts.Length; i++) {
                        if (!string.IsNullOrEmpty(parts[i])) {
                            allowed.Add(Encoding.UTF8.GetString(Convert.FromBase64String(parts[i])));
                        }
                    }
                    CommitEmpty(allowed);
                    resp = "OK:DONE";
                } else if (cmd == "ABORT") {
                    Abort();
                    resp = "OK:ABORTED";
                } else {
                    Abort();
                    resp = "ERR:" + Convert.ToBase64String(Encoding.UTF8.GetBytes("Unknown command: " + cmd));
                }
            } catch (Exception ex) {
                Abort();
                resp = "ERR:" + Convert.ToBase64String(Encoding.UTF8.GetBytes(ex.Message));
            }
            Console.Out.WriteLine("RESP\t" + reqId + "\t" + resp);
            Console.Out.Flush();
        }
        Abort();
    }
}
'@
Add-Type -TypeDefinition $cs
[MobileWinOwnedDirDeleter]::Loop([uint32]__PARENT_PID__)
`;

const WIN_OWNED_DIR_DELETE_WORKER = `
const { parentPort, workerData } = require('node:worker_threads');
const { spawn } = require('node:child_process');

const sab = workerData.sab;
const ctrl = new Int32Array(sab);
const sharedBuf = Buffer.from(sab, 32);

const reportWorkerError = (err, reqSeq = 0) => {
  const msg = Buffer.from(String(err && err.message ? err.message : err), 'utf8');
  const len = Math.min(msg.length, sharedBuf.length);
  msg.copy(sharedBuf, 0, 0, len);
  Atomics.store(ctrl, 2, Number.isInteger(reqSeq) && reqSeq > 0 ? reqSeq : 0);
  Atomics.store(ctrl, 1, len);
  Atomics.store(ctrl, 0, 2);
  Atomics.notify(ctrl, 0);
};
process.on('uncaughtException', (err) => reportWorkerError(err, 0));

try {
  const bootstrap = '$b=[Console]::In.ReadLine(); &([scriptblock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($b))))';
  const ps = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-Command', bootstrap], {
    stdio: ['pipe', 'pipe', 'pipe'],
    windowsHide: true,
  });
  Atomics.store(ctrl, 3, Number.isInteger(ps.pid) && ps.pid > 0 ? ps.pid : 0);
  ps.unref();
  let outBuf = '';
  let errBuf = '';
  const waiters = [];
  const lines = [];
  ps.stdout.on('data', (chunk) => {
    outBuf += chunk.toString('utf8');
    while (true) {
      const nl = outBuf.indexOf('\\n');
      if (nl < 0) break;
      const line = outBuf.slice(0, nl).trim();
      outBuf = outBuf.slice(nl + 1);
      if (!line) continue;
      if (waiters.length > 0) waiters.shift().resolve(line);
      else lines.push(line);
    }
  });
  ps.stderr.on('data', (chunk) => { errBuf += chunk.toString('utf8'); });
  const failAll = (msg) => {
    while (waiters.length > 0) waiters.shift().reject(new Error(msg));
  };
  ps.once('close', (code) => failAll('Win owned-dir deleter exited (' + code + '): ' + errBuf.trim()));
  ps.once('error', (err) => failAll(err.message));

  const nextResp = () => {
    if (lines.length > 0) return Promise.resolve(lines.shift());
    return new Promise((resolve, reject) => waiters.push({ resolve, reject }));
  };
  const sendCmd = (cmdLine) => {
    ps.stdin.write(cmdLine + '\\n');
    return nextResp();
  };
  const decodeResp = (line, expectedReqId) => {
    if (!line.startsWith('RESP\\t')) {
      return { ok: false, seq: 0, error: new Error('Unexpected deleter response: ' + line) };
    }
    const secondTab = line.indexOf('\\t', 5);
    if (secondTab <= 5) {
      return { ok: false, seq: 0, error: new Error('Malformed deleter response envelope: ' + line) };
    }
    const respIdNum = Number(line.slice(5, secondTab));
    if (!Number.isInteger(respIdNum) || respIdNum <= 0 || respIdNum !== expectedReqId) {
      return {
        ok: false,
        seq: 0,
        error: new Error('Stale or mismatched Windows deleter response seq (expected ' + expectedReqId + ', got ' + line.slice(5, secondTab) + ')'),
      };
    }
    const body = line.slice(secondTab + 1);
    if (body.startsWith('ERR:')) {
      const msgB64 = body.slice(4);
      let decoded = '';
      try { decoded = Buffer.from(msgB64, 'base64').toString('utf8'); } catch {}
      return { ok: false, seq: respIdNum, error: new Error(decoded || body) };
    }
    if (body.startsWith('OK:')) {
      return { ok: true, seq: respIdNum, payload: body.slice(3) };
    }
    return { ok: false, seq: 0, error: new Error('Unexpected deleter response body: ' + line) };
  };

  ps.stdin.write(Buffer.from(workerData.psCode, 'utf8').toString('base64') + '\\n');

  (async () => {
    const ready = await nextResp();
    if (ready !== 'READY') throw new Error('Win deleter failed to start: ' + ready + ' ' + errBuf);
    parentPort.on('message', async (req) => {
      const reqId = Number(req && req.reqId);
      try {
        if (req && req.shutdown) {
          try { ps.kill(); } catch {}
          return;
        }
        const parsed = decodeResp(await sendCmd(req.cmd), reqId);
        if (!parsed.ok) {
          reportWorkerError(parsed.error, parsed.seq);
          return;
        }
        const enc = Buffer.from(parsed.payload, 'utf8');
        if (enc.length > sharedBuf.length) {
          reportWorkerError(new Error('Deleter response exceeded shared buffer capacity (' + enc.length + ')'), 0);
          return;
        }
        enc.copy(sharedBuf, 0);
        Atomics.store(ctrl, 2, parsed.seq);
        Atomics.store(ctrl, 1, enc.length);
        Atomics.store(ctrl, 0, 1);
        Atomics.notify(ctrl, 0);
      } catch (err) {
        reportWorkerError(err, 0);
      }
    });
    Atomics.store(ctrl, 0, 1);
    Atomics.notify(ctrl, 0);
  })().catch((err) => reportWorkerError(err, 0));
} catch (err) {
  reportWorkerError(err, 0);
}
`;

export function parseWinDeleterResponseLine(line, expectedReqId) {
  if (typeof line !== 'string' || !line.startsWith('RESP\t')) {
    throw new Error(`Unexpected deleter response: ${line}`);
  }
  const secondTab = line.indexOf('\t', 5);
  if (secondTab <= 5) {
    throw new Error(`Malformed deleter response envelope: ${line}`);
  }
  const respIdNum = Number(line.slice(5, secondTab));
  if (!Number.isInteger(respIdNum) || respIdNum <= 0 || respIdNum !== expectedReqId) {
    throw new Error(`Stale or mismatched Windows deleter response seq (expected ${expectedReqId}, got ${line.slice(5, secondTab)})`);
  }
  const body = line.slice(secondTab + 1);
  if (body.startsWith('ERR:')) {
    const msgB64 = body.slice(4);
    let decoded = '';
    try { decoded = Buffer.from(msgB64, 'base64').toString('utf8'); } catch {}
    throw new Error(decoded || body);
  }
  if (body.startsWith('OK:')) {
    return { reqId: respIdNum, payload: body.slice(3) };
  }
  throw new Error(`Unexpected deleter response body: ${line}`);
}

function getPositiveTimeoutEnvMs(envKey, defaultMs) {
  const raw = process.env[envKey];
  if (typeof raw !== 'string' || !raw.trim()) return defaultMs;
  const parsed = Number(raw.trim());
  if (!Number.isInteger(parsed) || parsed <= 0) {
    throw new Error(`Invalid positive integer milliseconds in ${envKey}: ${raw}`);
  }
  return parsed;
}
function validatePlatformDeleterTimeoutEnvs() {
  if (process.platform === 'win32') {
    return {
      callTimeoutMs: getPositiveTimeoutEnvMs('WHALEISLE_MOBILE_WIN_DELETER_TIMEOUT_MS', 60000),
      initTimeoutMs: getPositiveTimeoutEnvMs('WHALEISLE_MOBILE_WIN_DELETER_INIT_TIMEOUT_MS', 20000),
    };
  }
  return {
    posixTimeoutMs: getPositiveTimeoutEnvMs('WHALEISLE_MOBILE_POSIX_DELETER_TIMEOUT_MS', 60000),
  };
}

const winDeleterUnreapedPids = new Set();
let winDeleterUnreapedReason = '';

function listWinDescendantPids(rootPid) {
  if (process.platform !== 'win32' || !Number.isInteger(rootPid) || rootPid <= 0) {
    return { ok: true, pids: [] };
  }
  const psScript = [
    `$root=${rootPid};`,
    `$procs=@(Get-CimInstance Win32_Process -ErrorAction Stop | Select-Object ProcessId,ParentProcessId);`,
    `$seen=New-Object 'System.Collections.Generic.HashSet[int]';`,
    `$q=New-Object 'System.Collections.Generic.Queue[int]';`,
    `$q.Enqueue($root); [void]$seen.Add($root);`,
    `$out=New-Object 'System.Collections.Generic.List[int]';`,
    `while($q.Count -gt 0){`,
    `  $cur=$q.Dequeue();`,
    `  foreach($p in $procs){`,
    `    if([int]$p.ParentProcessId -eq $cur -and $seen.Add([int]$p.ProcessId)){`,
    `      [void]$out.Add([int]$p.ProcessId);`,
    `      $q.Enqueue([int]$p.ProcessId);`,
    `    }`,
    `  }`,
    `}`,
    `$out | ForEach-Object { $_ }`,
  ].join(' ');
  const res = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', psScript], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: 5000,
  });
  if (res.error || res.status !== 0) {
    return {
      ok: false,
      pids: [],
      error: res.stderr?.trim() || res.error?.message || `exit ${res.status}`,
    };
  }
  const pids = String(res.stdout || '')
    .split(/\r?\n/)
    .map((line) => Number(line.trim()))
    .filter((n) => Number.isInteger(n) && n > 0 && n !== rootPid);
  return { ok: true, pids };
}

export function reapWinDeleterProcessTree(rootPid, deps = {}) {
  const platform = deps.platform ?? process.platform;
  const listDescendants = deps.listDescendants ?? listWinDescendantPids;
  const runTaskkill = deps.runTaskkill ?? ((pid) => spawnSync('taskkill', ['/PID', String(pid), '/T', '/F'], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: 5000,
  }));
  const killPid = deps.killPid ?? ((pid) => process.kill(pid, 'SIGKILL'));
  const isAlive = deps.isAlive ?? isProcessAlive;
  const sleepMs = deps.sleepMs ?? syncSleepMs;
  const pollTimeoutMs = Number.isFinite(deps.pollTimeoutMs) ? deps.pollTimeoutMs : 10000;
  const pollIntervalMs = Number.isFinite(deps.pollIntervalMs) ? deps.pollIntervalMs : 50;
  const nowFn = deps.nowFn ?? Date.now;
  const recordGlobalPoison = deps.recordGlobalPoison !== false;
  const onBeforeKill = deps.onBeforeKill;

  if (!Number.isInteger(rootPid) || rootPid <= 0) {
    return { ok: true, trackedPids: [], stillAlive: [], taskkillOk: true, descOk: true, reason: '' };
  }

  let descRes = { ok: true, pids: [] };
  if (platform === 'win32') {
    try {
      const r = listDescendants(rootPid);
      descRes = r && typeof r === 'object' ? { ok: Boolean(r.ok), pids: Array.isArray(r.pids) ? r.pids : [], error: r.error || '' } : { ok: false, pids: [], error: 'invalid descendant result' };
    } catch (err) {
      descRes = { ok: false, pids: [], error: err?.message || String(err) };
    }
  }
  const trackedSet = new Set([rootPid, ...descRes.pids.filter((p) => Number.isInteger(p) && p > 0)]);

  let taskkillOk = true;
  let taskkillErr = '';
  if (platform === 'win32') {
    let tkRes;
    try {
      tkRes = runTaskkill(rootPid);
    } catch (err) {
      tkRes = { error: err, status: null, stderr: '' };
    }
    const status = tkRes?.status;
    taskkillOk = Boolean(!tkRes?.error && (status === 0 || (status === 128 && !isAlive(rootPid))));
    if (!taskkillOk) {
      taskkillErr = String(tkRes?.stderr || tkRes?.error?.message || `taskkill exit ${status ?? 'unknown'}`).trim();
    }
  }

  if (typeof onBeforeKill === 'function') {
    try { onBeforeKill(); } catch {}
  }

  for (const pid of trackedSet) {
    if (isAlive(pid)) {
      try { killPid(pid); } catch {}
    }
  }

  const deadline = nowFn() + Math.max(0, pollTimeoutMs);
  let stillAlive = [...trackedSet].filter((pid) => isAlive(pid));
  while (stillAlive.length > 0 && nowFn() < deadline) {
    sleepMs(pollIntervalMs);
    stillAlive = [...trackedSet].filter((pid) => isAlive(pid));
  }

  let reason = '';
  if (stillAlive.length > 0) {
    reason = `Windows deleter process tree did not exit (alive PIDs: ${stillAlive.join(', ')}${taskkillErr ? `; ${taskkillErr}` : ''})`;
  } else if (!taskkillOk && !descRes.ok) {
    reason = `Windows deleter tree termination and descendant enumeration both failed (${taskkillErr}; ${descRes.error || 'unknown'})`;
  }

  if (recordGlobalPoison) {
    for (const pid of stillAlive) {
      winDeleterUnreapedPids.add(pid);
    }
    if (!taskkillOk && !descRes.ok) {
      winDeleterUnreapedReason = reason;
    }
  }

  return {
    ok: stillAlive.length === 0 && !(!taskkillOk && !descRes.ok),
    trackedPids: [...trackedSet],
    stillAlive,
    taskkillOk,
    descOk: descRes.ok,
    reason,
  };
}

function terminateWinDeleterState(state, psPid) {
  reapWinDeleterProcessTree(psPid, {
    onBeforeKill: () => {
      try { state?.worker?.postMessage({ shutdown: true }); } catch {}
      try { state?.worker?.terminate(); } catch {}
    },
  });
}

let winDeleterState = null;
let winDeleterReqSeq = 0;
let winDeleterExitHookRegistered = false;
function callWinOwnedDirDeleter(cmd) {
  for (const pid of [...winDeleterUnreapedPids]) {
    if (!isProcessAlive(pid)) {
      winDeleterUnreapedPids.delete(pid);
    }
  }
  if (winDeleterUnreapedPids.size > 0 || winDeleterUnreapedReason) {
    const aliveList = [...winDeleterUnreapedPids].join(', ');
    throw new Error(
      `Refusing Windows handle deleter due to unreaped helper process tree${aliveList ? ` (alive PIDs: ${aliveList})` : ''}${winDeleterUnreapedReason ? `: ${winDeleterUnreapedReason}` : ''}`
    );
  }
  const { callTimeoutMs, initTimeoutMs } = validatePlatformDeleterTimeoutEnvs();
  if (!winDeleterState) {
    const sab = new SharedArrayBuffer(4 * 1024 * 1024);
    const ctrl = new Int32Array(sab);
    const worker = new Worker(WIN_OWNED_DIR_DELETE_WORKER, {
      eval: true,
      execArgv: [],
      workerData: {
        sab,
        psCode: MOBILE_WIN_OWNED_DIR_DELETER_PS.replace('__PARENT_PID__', String(process.pid)),
      },
    });
    worker.on('error', () => {});
    worker.unref();
    const waitRes = Atomics.wait(ctrl, 0, 0, initTimeoutMs);
    const st = Atomics.load(ctrl, 0);
    if (waitRes === 'timed-out' || st !== 1) {
      const len = Atomics.load(ctrl, 1);
      const msg = len > 0 ? Buffer.from(sab, 32, len).toString('utf8') : `init wait=${waitRes}`;
      const psPid = Atomics.load(ctrl, 3);
      terminateWinDeleterState({ worker }, psPid);
      throw new Error(`Failed to initialize Windows handle deleter: ${msg}`);
    }
    winDeleterState = { sab, ctrl, worker };
    if (!winDeleterExitHookRegistered) {
      winDeleterExitHookRegistered = true;
      process.once('exit', () => {
        const cur = winDeleterState;
        if (!cur) return;
        const psPid = Atomics.load(cur.ctrl, 3);
        try { cur.worker.postMessage({ shutdown: true }); } catch {}
        try { cur.worker.terminate(); } catch {}
        if (Number.isInteger(psPid) && psPid > 0) {
          try { process.kill(psPid, 'SIGKILL'); } catch {}
        }
      });
    }
  }
  const activeState = winDeleterState;
  const { sab, ctrl, worker } = activeState;
  winDeleterReqSeq = winDeleterReqSeq >= 0x7fffffff ? 1 : winDeleterReqSeq + 1;
  const reqId = winDeleterReqSeq;
  Atomics.store(ctrl, 2, 0);
  Atomics.store(ctrl, 1, 0);
  Atomics.store(ctrl, 0, 0);
  worker.postMessage({ reqId, cmd: `REQ\t${reqId}\t${cmd}` });
  const waitRes = Atomics.wait(ctrl, 0, 0, callTimeoutMs);
  const st = Atomics.load(ctrl, 0);
  const respSeq = Atomics.load(ctrl, 2);
  const len = Atomics.load(ctrl, 1);
  const payload = len > 0 ? Buffer.from(sab, 32, len).toString('utf8') : '';
  const isNormalAppError = waitRes !== 'timed-out' && st === 2 && respSeq === reqId;
  if (waitRes === 'timed-out' || (st !== 1 && !isNormalAppError) || respSeq !== reqId) {
    const psPid = Atomics.load(ctrl, 3);
    if (winDeleterState === activeState) {
      winDeleterState = null;
    }
    terminateWinDeleterState(activeState, psPid);
    if (waitRes === 'timed-out') {
      throw new Error(payload || `Windows handle deleter timed out after ${callTimeoutMs}ms`);
    }
    throw new Error(payload || `Windows handle deleter protocol/worker failure (wait=${waitRes}, status=${st}, expectedSeq=${reqId}, gotSeq=${respSeq})`);
  }
  if (st !== 1) {
    throw new Error(payload || `Windows handle deleter failed (status=${st})`);
  }
  return payload;
}

const POSIX_OWNED_DIR_DELETE_PY = `
import hashlib, json, os, re, stat, sys

parent_real, base_name, mode, marker_name, expected_dest_real, tx_id, allow_empty_s = sys.argv[1:8]
allow_empty = allow_empty_s == '1'
o_dir = getattr(os, 'O_DIRECTORY', 0)
o_nofol = getattr(os, 'O_NOFOLLOW', 0)
o_nonblock = getattr(os, 'O_NONBLOCK', 0)

if not base_name or base_name in ('.', '..') or '/' in base_name or '\\\\' in base_name:
    raise RuntimeError(f'Invalid cleanup directory name: {base_name}')

def open_ancestors(real_path):
    parts = [p for p in real_path.split('/') if p]
    fd = os.open('/', os.O_RDONLY | o_dir | o_nofol)
    try:
        for seg in parts:
            nxt = os.open(seg, os.O_RDONLY | o_dir | o_nofol, dir_fd=fd)
            os.close(fd)
            fd = nxt
        return fd
    except Exception:
        os.close(fd)
        raise

def read_reg_fd_bounded(fd, label, max_bytes=16 * 1024 * 1024):
    st = os.fstat(fd)
    if not stat.S_ISREG(st.st_mode) or st.st_nlink != 1:
        raise RuntimeError(f'Target failed regular/link-count check: {label}')
    chunks = []
    total = 0
    while total <= max_bytes:
        chunk = os.read(fd, min(65536, max_bytes + 1 - total))
        if not chunk:
            break
        chunks.append(chunk)
        total += len(chunk)
    raw = b''.join(chunks)
    if len(raw) > max_bytes:
        raise RuntimeError(f'Target exceeds max size: {label}')
    return st, raw

def verify_rel_provenance_entry(root_fd, rel_path, expected_hex=None, expected_bytes=None):
    if not isinstance(rel_path, str) or not rel_path or rel_path.startswith('/') or '\\\\' in rel_path:
        raise RuntimeError(f'Invalid provenance path: {rel_path}')
    parts = rel_path.split('/')
    if any(not p or p in ('.', '..') for p in parts):
        raise RuntimeError(f'Invalid provenance path segment: {rel_path}')
    if not isinstance(expected_hex, str) or not re.fullmatch(r'[0-9a-fA-F]{64}', expected_hex):
        raise RuntimeError(f'Invalid provenance sha256 for {rel_path}')
    if expected_bytes is not None and (not isinstance(expected_bytes, int) or isinstance(expected_bytes, bool) or expected_bytes <= 0):
        raise RuntimeError(f'Invalid expected byte size for {rel_path}')
    dir_fds = []
    cur_fd = root_fd
    file_fd = None
    try:
        for seg in parts[:-1]:
            nxt = os.open(seg, os.O_RDONLY | o_dir | o_nofol, dir_fd=cur_fd)
            dir_fds.append(nxt)
            cur_fd = nxt
        file_fd = os.open(parts[-1], os.O_RDONLY | o_nofol | o_nonblock, dir_fd=cur_fd)
        fst = os.fstat(file_fd)
        if not stat.S_ISREG(fst.st_mode) or fst.st_nlink != 1:
            raise RuntimeError(f'Provenance file failed regular/link-count check: {rel_path}')
        if expected_bytes is not None and fst.st_size != expected_bytes:
            raise RuntimeError(f'Provenance byte-size mismatch for {rel_path}')
        h = hashlib.sha256()
        while True:
            chunk = os.read(file_fd, 65536)
            if not chunk:
                break
            h.update(chunk)
        if h.hexdigest().lower() != expected_hex.lower():
            raise RuntimeError(f'Provenance SHA-256 mismatch for {rel_path}')
    finally:
        if file_fd is not None:
            try: os.close(file_fd)
            except OSError: pass
        for dfd in reversed(dir_fds):
            try: os.close(dfd)
            except OSError: pass

def validate_provenance_fd(root_fd, prov_fd):
    mst, raw = read_reg_fd_bounded(prov_fd, 'source-provenance.json')
    m = json.loads(raw.decode('utf-8'))
    assets = m.get('assets') if isinstance(m, dict) else None
    if not isinstance(m, dict) or not isinstance(assets, list) or len(assets) == 0:
        raise RuntimeError('Refusing directory deletion with mismatched ownership marker metadata: source-provenance.json')
    verify_rel_provenance_entry(root_fd, 'vendor/chisacode-remote/package-lock.json', expected_hex=m.get('lockSHA256'))
    verify_rel_provenance_entry(root_fd, 'src/main/dshd-remote.js', expected_hex=m.get('managerSHA256'))
    for asset in assets:
        if not isinstance(asset, dict):
            raise RuntimeError('Invalid provenance asset entry')
        verify_rel_provenance_entry(
            root_fd,
            asset.get('stagedPath'),
            expected_hex=asset.get('sha256'),
            expected_bytes=asset.get('bytes'),
        )
    return mst

def is_pid_alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except PermissionError:
        return True
    except OSError:
        return False

parent_fd = open_ancestors(parent_real)
root_fd = None
marker_fd = None
try:
    try:
        pst = os.lstat(base_name, dir_fd=parent_fd)
    except FileNotFoundError:
        sys.exit(0)
    if stat.S_ISLNK(pst.st_mode) or not stat.S_ISDIR(pst.st_mode):
        raise RuntimeError(f'Refusing to delete symlink or non-directory cleanup root: {base_name}')
    root_fd = os.open(base_name, os.O_RDONLY | o_dir | o_nofol, dir_fd=parent_fd)
    rst = os.fstat(root_fd)
    if not stat.S_ISDIR(rst.st_mode) or (rst.st_dev, rst.st_ino) != (pst.st_dev, pst.st_ino):
        raise RuntimeError('Owned cleanup directory changed identity while opening')

    if mode == 'work-inspect-prov':
        try:
            marker_fd = os.open(marker_name, os.O_RDONLY | o_nofol | o_nonblock, dir_fd=root_fd)
        except FileNotFoundError:
            marker_fd = None
        if marker_fd is not None:
            mst, raw = read_reg_fd_bounded(marker_fd, marker_name)
            m = json.loads(raw.decode('utf-8'))
            if not (isinstance(m, dict) and m.get('owner') == 'whaleisle-mobile-runtime' and m.get('format') == 1):
                raise RuntimeError(f'Refusing directory deletion with mismatched ownership marker metadata: {marker_name}')
            sys.exit(0)
        if not os.listdir(root_fd):
            sys.exit(0)
        try:
            marker_fd = os.open('source-provenance.json', os.O_RDONLY | o_nofol | o_nonblock, dir_fd=root_fd)
        except FileNotFoundError:
            raise RuntimeError(f'Refusing to delete existing unowned non-empty work directory: {base_name}')
        try:
            validate_provenance_fd(root_fd, marker_fd)
        except Exception as exc:
            raise RuntimeError(f'Refusing to delete existing unowned non-empty work directory ({exc}): {base_name}') from exc
        sys.exit(0)

    unlink_name = marker_name
    try:
        marker_fd = os.open(marker_name, os.O_RDONLY | o_nofol | o_nonblock, dir_fd=root_fd)
    except FileNotFoundError:
        marker_fd = None

    if marker_fd is None and mode == 'work-or-prov':
        try:
            marker_fd = os.open('source-provenance.json', os.O_RDONLY | o_nofol | o_nonblock, dir_fd=root_fd)
            unlink_name = 'source-provenance.json'
        except FileNotFoundError:
            marker_fd = None

    if marker_fd is not None:
        if unlink_name == 'source-provenance.json' or mode == 'work-prov':
            try:
                mst = validate_provenance_fd(root_fd, marker_fd)
            except Exception as exc:
                raise RuntimeError(f'Refusing to delete existing unowned non-empty work directory ({exc}): {base_name}') from exc
        else:
            mst, raw = read_reg_fd_bounded(marker_fd, unlink_name)
            m = json.loads(raw.decode('utf-8'))
            if mode == 'stage':
                dest_val = m.get('dest', '') if isinstance(m, dict) else ''
                valid = (
                    isinstance(m, dict)
                    and m.get('owner') == 'whaleisle-mobile-stage'
                    and m.get('format') == 1
                    and m.get('txId') == tx_id
                    and isinstance(dest_val, str)
                    and bool(dest_val.strip())
                    and os.path.realpath(dest_val) == expected_dest_real
                )
            elif mode in ('work', 'work-or-prov'):
                valid = (
                    isinstance(m, dict)
                    and m.get('owner') == 'whaleisle-mobile-runtime'
                    and m.get('format') == 1
                )
            else:
                raise RuntimeError(f'Unknown cleanup mode: {mode}')
            if not valid:
                raise RuntimeError(f'Refusing directory deletion with mismatched ownership marker metadata: {unlink_name}')

        def clean_fd(dfd, skip_name):
            for name in os.listdir(dfd):
                if skip_name and name == skip_name:
                    continue
                cst = os.lstat(name, dir_fd=dfd)
                if stat.S_ISLNK(cst.st_mode):
                    os.unlink(name, dir_fd=dfd)
                elif stat.S_ISDIR(cst.st_mode):
                    sub_fd = os.open(name, os.O_RDONLY | o_dir | o_nofol, dir_fd=dfd)
                    try:
                        sst = os.fstat(sub_fd)
                        if (sst.st_dev, sst.st_ino) != (cst.st_dev, cst.st_ino):
                            raise RuntimeError(f'Subdirectory changed identity while opening: {name}')
                        clean_fd(sub_fd, None)
                    finally:
                        os.close(sub_fd)
                    after = os.lstat(name, dir_fd=dfd)
                    if (after.st_dev, after.st_ino) != (cst.st_dev, cst.st_ino):
                        raise RuntimeError(f'Subdirectory changed identity before rmdir: {name}')
                    os.rmdir(name, dir_fd=dfd)
                else:
                    os.unlink(name, dir_fd=dfd)

        clean_fd(root_fd, unlink_name)
        left = os.listdir(root_fd)
        if any(x != unlink_name for x in left):
            raise RuntimeError('Unexpected entry remained before marker unlink')
        ma = os.lstat(unlink_name, dir_fd=root_fd)
        if (ma.st_dev, ma.st_ino) != (mst.st_dev, mst.st_ino):
            raise RuntimeError('Ownership marker changed identity before unlink')
        os.close(marker_fd)
        marker_fd = None
        os.unlink(unlink_name, dir_fd=root_fd)
    else:
        if mode == 'work-prov' or not allow_empty:
            raise RuntimeError(f'Refusing to delete directory missing required ownership marker {marker_name}')
        names = os.listdir(root_fd)
        if mode in ('work', 'work-or-prov'):
            if names:
                raise RuntimeError(f'Refusing to delete unowned non-empty work directory missing marker {marker_name}')
        elif mode == 'stage':
            pat = re.compile(r'^\\.whaleisle-stage-candidate\\.json\\.tmp\\.(\\d+)\\.([0-9a-fA-F]+)$')
            for name in names:
                cst = os.lstat(name, dir_fd=root_fd)
                if stat.S_ISLNK(cst.st_mode) or not stat.S_ISREG(cst.st_mode) or cst.st_nlink != 1:
                    raise RuntimeError(f'Refusing unexpected non-regular entry in empty cleanup dir: {name}')
                mt = pat.match(name)
                if not mt or is_pid_alive(int(mt.group(1))):
                    raise RuntimeError(f'Refusing to delete unowned entry in directory missing marker: {name}')
            for name in names:
                cst = os.lstat(name, dir_fd=root_fd)
                if stat.S_ISLNK(cst.st_mode) or not stat.S_ISREG(cst.st_mode) or cst.st_nlink != 1:
                    raise RuntimeError(f'Entry changed type before unlink: {name}')
                os.unlink(name, dir_fd=root_fd)
        else:
            raise RuntimeError(f'Unknown cleanup mode: {mode}')

    if os.listdir(root_fd):
        raise RuntimeError('Cleanup directory still non-empty before rmdir')
    os.close(root_fd)
    root_fd = None
    pa = os.lstat(base_name, dir_fd=parent_fd)
    if (pa.st_dev, pa.st_ino) != (rst.st_dev, rst.st_ino):
        raise RuntimeError('Owned cleanup directory changed identity before rmdir')
    os.rmdir(base_name, dir_fd=parent_fd)
finally:
    if marker_fd is not None:
        try: os.close(marker_fd)
        except OSError: pass
    if root_fd is not None:
        try: os.close(root_fd)
        except OSError: pass
    os.close(parent_fd)
`;

function runPosixOwnedDirDeleter({ parentReal, baseName, mode, markerName, expectedDestReal = '-', txId = '-', allowEmpty, absDir }) {
  const posixTimeoutMs = getPositiveTimeoutEnvMs('WHALEISLE_MOBILE_POSIX_DELETER_TIMEOUT_MS', 60000);
  const pyRes = spawnSync(
    'python3',
    ['-c', POSIX_OWNED_DIR_DELETE_PY, parentReal, baseName, mode, markerName, expectedDestReal, txId, allowEmpty ? '1' : '0'],
    { encoding: 'utf8', timeout: posixTimeoutMs, killSignal: 'SIGKILL' }
  );
  if (pyRes.error || pyRes.status !== 0) {
    const reason = pyRes.error?.code === 'ETIMEDOUT'
      ? `timed out after ${posixTimeoutMs}ms`
      : (pyRes.stderr?.trim() || pyRes.error?.message || `exit ${pyRes.status ?? 'signal:' + pyRes.signal}`);
    throw new Error(`POSIX handle-relative directory deletion failed for ${absDir}: ${reason}`);
  }
}

function isDeadStageMarkerTmpName(name) {
  const prefix = `${STAGE_CANDIDATE_MARKER}.tmp.`;
  if (typeof name !== 'string' || !name.startsWith(prefix)) return false;
  const rest = name.slice(prefix.length);
  const dot = rest.indexOf('.');
  if (dot <= 0) return false;
  const pidNum = Number(rest.slice(0, dot));
  const hex = rest.slice(dot + 1);
  return Number.isInteger(pidNum) && pidNum > 0 && /^[0-9a-f]+$/i.test(hex) && !isProcessAlive(pidNum);
}

function resolveHandleDeleteDirParts(dirPath) {
  const absDir = resolveNonSymlinkCanonicalPath(dirPath);
  const st = fs.lstatSync(absDir, {throwIfNoEntry: false});
  if (!st) return { missing: true, absDir };
  if (st.isSymbolicLink() || !st.isDirectory()) {
    throw new Error(`Refusing to delete symlink or non-directory cleanup root: ${absDir}`);
  }
  const absParent = path.dirname(absDir);
  const baseName = path.basename(absDir);
  const parentReal = realpathNative(absParent);
  const expectedSelfReal = path.join(parentReal, baseName);
  const selfReal = realpathNative(absDir);
  if (!sameResolvedPath(selfReal, expectedSelfReal)) {
    throw new Error(`Refusing cleanup directory whose realpath diverges from parent path: ${absDir}`);
  }
  assertNoSymlinkEscapeInAncestors(parentReal, absDir);
  return { missing: false, absDir, parentReal, baseName };
}

export function removeOwnedDirMarkerLast(dirPath, markerName, { destReal = '', txId = '', allowEmpty = false } = {}) {
  validatePlatformDeleterTimeoutEnvs();
  if (typeof destReal !== 'string' || !destReal.trim() || typeof txId !== 'string' || !txId.trim()) {
    throw new Error(`Refusing unverified marker-last deletion without destReal and txId: ${dirPath}`);
  }
  const expectedDestReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(destReal)));
  const info = resolveHandleDeleteDirParts(dirPath);
  if (info.missing) return;
  const { absDir, parentReal, baseName } = info;

  if (process.platform === 'win32') {
    const b64 = (s) => Buffer.from(s, 'utf8').toString('base64');
    const inspectResp = callWinOwnedDirDeleter(`BEGIN\t${b64(parentReal)}\t${b64(baseName)}\t${b64(markerName)}`);
    if (inspectResp === 'MISSING') return;
    if (inspectResp.startsWith('MARKER:')) {
      let validMarker = false;
      try {
        const markerRaw = Buffer.from(inspectResp.slice('MARKER:'.length), 'base64').toString('utf8');
        const marker = JSON.parse(markerRaw);
        validMarker = Boolean(
          marker &&
          marker.owner === STAGE_TX_OWNER &&
          marker.format === 1 &&
          marker.txId === txId &&
          typeof marker.dest === 'string' &&
          marker.dest.trim() &&
          sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(marker.dest))), expectedDestReal)
        );
      } catch {
        validMarker = false;
      }
      if (!validMarker) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing directory deletion with mismatched ownership marker metadata: ${path.join(absDir, markerName)}`);
      }
      callWinOwnedDirDeleter(`COMMIT_MARKER\t${b64(markerName)}`);
      return;
    }
    if (inspectResp.startsWith('NO_MARKER:')) {
      let entries = [];
      try {
        entries = JSON.parse(Buffer.from(inspectResp.slice('NO_MARKER:'.length), 'base64').toString('utf8'));
      } catch (err) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw err;
      }
      if (!allowEmpty) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete directory missing required ownership marker ${markerName}: ${absDir}`);
      }
      const allDeadTmp = entries.every((e) => e && !e.isDir && !e.isReparse && isDeadStageMarkerTmpName(e.name));
      if (!allDeadTmp) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete non-empty directory missing ownership marker ${markerName}: ${absDir}`);
      }
      callWinOwnedDirDeleter(
        entries.length > 0
          ? `COMMIT_EMPTY\t${entries.map((e) => b64(e.name)).join('\t')}`
          : 'COMMIT_EMPTY'
      );
      return;
    }
    try { callWinOwnedDirDeleter('ABORT'); } catch {}
    throw new Error(`Unexpected inspection response from Windows handle deleter: ${inspectResp}`);
  }

  runPosixOwnedDirDeleter({ parentReal, baseName, mode: 'stage', markerName, expectedDestReal, txId, allowEmpty, absDir });
}

export function removeOwnedWorkDir(workPath, { allowEmpty = true, allowVerifiedProvenance = false } = {}) {
  validatePlatformDeleterTimeoutEnvs();
  const info = resolveHandleDeleteDirParts(workPath);
  if (info.missing) return false;
  const { absDir, parentReal, baseName } = info;

  if (process.platform === 'win32') {
    const b64 = (s) => Buffer.from(s, 'utf8').toString('base64');
    const inspectResp = callWinOwnedDirDeleter(`BEGIN\t${b64(parentReal)}\t${b64(baseName)}\t${b64(WORK_OWNERSHIP_MARKER)}`);
    if (inspectResp === 'MISSING') return false;
    if (inspectResp.startsWith('MARKER:')) {
      let validMarker = false;
      try {
        const markerRaw = Buffer.from(inspectResp.slice('MARKER:'.length), 'base64').toString('utf8');
        const marker = JSON.parse(markerRaw);
        validMarker = Boolean(marker && marker.owner === 'whaleisle-mobile-runtime' && marker.format === 1);
      } catch {
        validMarker = false;
      }
      if (!validMarker) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete existing unowned work directory with invalid marker: ${absDir}`);
      }
      callWinOwnedDirDeleter(`COMMIT_MARKER\t${b64(WORK_OWNERSHIP_MARKER)}`);
      return true;
    }
    if (inspectResp.startsWith('NO_MARKER:')) {
      let entries = [];
      try {
        entries = JSON.parse(Buffer.from(inspectResp.slice('NO_MARKER:'.length), 'base64').toString('utf8'));
      } catch (err) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw err;
      }
      if (entries.length === 0) {
        if (!allowEmpty) {
          try { callWinOwnedDirDeleter('ABORT'); } catch {}
          throw new Error(`Refusing to delete work directory missing ownership marker: ${absDir}`);
        }
        callWinOwnedDirDeleter('COMMIT_EMPTY');
        return true;
      }
      const hasProv = allowVerifiedProvenance && entries.some((e) => e && !e.isDir && !e.isReparse && e.name === 'source-provenance.json');
      try { callWinOwnedDirDeleter('ABORT'); } catch {}
      if (!hasProv) {
        throw new Error(`Refusing to delete existing unowned non-empty work directory: ${absDir}`);
      }
      const provResp = callWinOwnedDirDeleter(`BEGIN\t${b64(parentReal)}\t${b64(baseName)}\t${b64('source-provenance.json')}`);
      if (provResp === 'MISSING') return false;
      if (!provResp.startsWith('MARKER:')) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete existing unowned non-empty work directory: ${absDir}`);
      }
      let checks = [];
      try {
        const prov = JSON.parse(Buffer.from(provResp.slice('MARKER:'.length), 'base64').toString('utf8'));
        checks = buildWorkProvenanceChecks(prov);
      } catch (provErr) {
        try { callWinOwnedDirDeleter('ABORT'); } catch {}
        throw new Error(`Refusing to delete existing unowned non-empty work directory (${provErr?.message || provErr}): ${absDir}`);
      }
      const checkArgs = checks.flatMap(([rel, chkMode, chkVal]) => [b64(rel), b64(chkMode), b64(chkVal)]);
      callWinOwnedDirDeleter(`COMMIT_PROV\t${b64('source-provenance.json')}\t${checkArgs.join('\t')}`);
      return true;
    }
    try { callWinOwnedDirDeleter('ABORT'); } catch {}
    throw new Error(`Unexpected inspection response from Windows handle deleter: ${inspectResp}`);
  }

  runPosixOwnedDirDeleter({
    parentReal,
    baseName,
    mode: allowVerifiedProvenance ? 'work-or-prov' : 'work',
    markerName: WORK_OWNERSHIP_MARKER,
    allowEmpty,
    absDir,
  });
  return true;
}

export function cleanWorkDirectory(work, token, { parent = '', prefix = '' } = {}) {
  if (typeof token !== 'string' || !token.trim()) {
    throw new Error('Work lock token must be specified');
  }
  const workPath = normalizeWorkLockRoot(work);
  if ((typeof parent === 'string' && parent.trim()) || (typeof prefix === 'string' && prefix.trim())) {
    if (typeof parent !== 'string' || !parent.trim() || typeof prefix !== 'string' || !prefix.trim()) {
      throw new Error('Work cleanup boundary check requires both parent and prefix when either is specified');
    }
    const parentReal = realOrAncestor(normalizeSafePath(parent, 'Cleanup parent directory'));
    const workParentReal = realOrAncestor(path.dirname(workPath));
    if (!sameResolvedPath(workParentReal, parentReal) || !path.basename(workPath).startsWith(prefix)) {
      throw new Error(`Cleanup requires an owned directory prefixed with "${prefix}" under ${parentReal}: ${workPath}`);
    }
  }
  const lockPath = `${workPath}.lock`;
  return withRegistryLock((regDir) => {
    const cleanAction = () => {
      const {data} = readLockMetadata(lockPath);
      const validData = (
        data &&
        data.owner === 'whaleisle-mobile-work' &&
        data.token === token &&
        typeof data.work === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(data.work))), workPath)
      ) ? data : null;
      const entries = readWorkLeases(regDir);
      const matchingEntries = entries.filter((entry) => (
        entry &&
        entry.token === token &&
        typeof entry.work === 'string' &&
        sameResolvedPath(entry.work, workPath)
      ));
      assertLeaseRecordsCleanForUnlock(workPath, validData, matchingEntries, { requireMatchingLease: true, allowUncleaned: true });
      if (!isLeaseClosedForCleanup(validData) || !matchingEntries.every((e) => isLeaseClosedForCleanup(e))) {
        throw new Error(`Refusing work directory cleanup before beginWorkCleanup transition: ${workPath}`);
      }
      const markCleanupResult = (failed, reasonMsg = '') => {
        const now = Date.now();
        const patchRec = (rec) => {
          if (failed) {
            return {
              ...rec,
              cleaned: false,
              cleaningFailed: true,
              cleaningReason: reasonMsg || 'Work directory cleanup failed',
              cleaningFailedAt: now,
            };
          }
          const updated = {
            ...rec,
            cleaned: true,
            cleanedAt: now,
            cleaningFailed: false,
          };
          delete updated.cleaningReason;
          delete updated.cleaningFailedAt;
          return updated;
        };
        const nextEntries = entries.map((entry) => (
          entry &&
          entry.token === token &&
          typeof entry.work === 'string' &&
          sameResolvedPath(entry.work, workPath)
        ) ? patchRec(entry) : entry);
        commitLeaseAndLockUpdate({
          regDir,
          nextEntries,
          lockPath,
          nextLock: patchRec(validData),
        });
      };
      try {
        removeOwnedWorkDir(workPath, { allowEmpty: true, allowVerifiedProvenance: false });
        if (fs.lstatSync(workPath, {throwIfNoEntry: false})) {
          throw new Error(`Owned work directory still exists after handle-relative removal: ${workPath}`);
        }
      } catch (err) {
        try { markCleanupResult(true, err?.message || String(err)); } catch {}
        throw err;
      }
      markCleanupResult(false);
      return { work: workPath, cleaned: true };
    };
    if (fs.existsSync(path.dirname(lockPath))) {
      return withOSHandleLock(`${lockPath}.acquire`, 'Work directory lock', 5000, cleanAction);
    }
    throw new Error(`Work directory lock parent does not exist: ${lockPath}`);
  });
}

function isDeadStageMarkerTmpEntry(entry) {
  return Boolean(entry && !entry.isSymbolicLink() && entry.isFile() && isDeadStageMarkerTmpName(entry.name));
}

function isOwnedStageCandidateDir(dirPath, destReal, txId, {allowEmpty = false} = {}) {
  const st = fs.lstatSync(dirPath, {throwIfNoEntry: false});
  if (!st || st.isSymbolicLink() || !st.isDirectory()) return false;
  const dirReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(dirPath)));
  const markerPath = path.join(dirReal, STAGE_CANDIDATE_MARKER);
  const mSt = fs.lstatSync(markerPath, {throwIfNoEntry: false});
  if (mSt) {
    if (!mSt.isFile() || mSt.isSymbolicLink()) return false;
    try {
      const marker = JSON.parse(fs.readFileSync(markerPath, 'utf8'));
      return Boolean(
        marker &&
        marker.owner === STAGE_TX_OWNER &&
        marker.format === 1 &&
        marker.txId === txId &&
        typeof marker.dest === 'string' &&
        sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(marker.dest))), destReal)
      );
    } catch {
      return false;
    }
  }
  if (!allowEmpty) return false;
  const entries = fs.readdirSync(dirReal, {withFileTypes: true});
  return entries.length === 0 || entries.every(isDeadStageMarkerTmpEntry);
}

function isOwnedStagedRuntimeDir(dirPath) {
  const st = fs.lstatSync(dirPath, {throwIfNoEntry: false});
  if (!st || st.isSymbolicLink() || !st.isDirectory()) return false;
  const dirReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(dirPath)));
  const manifestPath = path.join(dirReal, 'staging-manifest.json');
  const buildPath = path.join(dirReal, 'node-build.json');
  const mSt = fs.lstatSync(manifestPath, {throwIfNoEntry: false});
  const bSt = fs.lstatSync(buildPath, {throwIfNoEntry: false});
  if (!mSt || !mSt.isFile() || mSt.isSymbolicLink() || !bSt || !bSt.isFile() || bSt.isSymbolicLink()) {
    return false;
  }
  try {
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    const build = JSON.parse(fs.readFileSync(buildPath, 'utf8'));
    verifyDestOwnershipIdentity(dirReal, manifest, build);
    return true;
  } catch {
    return false;
  }
}

function resolveStrictSiblingDir(destReal, candidatePath, suffixMarker) {
  if (candidatePath === undefined || candidatePath === null || candidatePath === '') return '';
  if (typeof candidatePath !== 'string' || !candidatePath.trim()) {
    throw new Error(`Invalid stage transaction sibling path for ${suffixMarker}`);
  }
  const parentReal = realOrAncestor(path.dirname(destReal));
  const resolved = stripWinExtendedPrefix(path.resolve(candidatePath));
  if (!sameResolvedPath(realOrAncestor(path.dirname(resolved)), parentReal)) {
    throw new Error(`Stage transaction path escapes destination parent: ${candidatePath}`);
  }
  if (!path.basename(resolved).startsWith(`${path.basename(destReal)}${suffixMarker}`)) {
    throw new Error(`Stage transaction path has unexpected prefix for ${suffixMarker}: ${candidatePath}`);
  }
  const st = fs.lstatSync(resolved, {throwIfNoEntry: false});
  if (!st) return '';
  if (st.isSymbolicLink() || !st.isDirectory()) {
    throw new Error(`Refusing non-directory or link sibling in stage transaction: ${resolved}`);
  }
  return resolved;
}

function stripLinkPrefixAndResolve(rawLink, baseDir) {
  let cleaned = rawLink;
  if (process.platform === 'win32') {
    if (/^\\\?\?\\UNC\\[^\\]+\\[^\\]+/i.test(cleaned)) cleaned = '\\\\' + cleaned.slice(8);
    else if (/^\\\?\?\\[A-Za-z]:\\/.test(cleaned)) cleaned = cleaned.slice(4);
  }
  const resolved = path.isAbsolute(cleaned) ? path.resolve(cleaned) : path.resolve(baseDir, cleaned);
  return stripWinExtendedPrefix(resolved);
}

function relativeInsidePath(root, target) {
  if (!sameOrInsidePath(root, target)) return null;
  let rel = path.relative(root, target);
  if (process.platform === 'win32' && (rel.startsWith('..' + path.sep) || rel === '..' || path.isAbsolute(rel))) {
    rel = path.relative(root.toLowerCase(), target.toLowerCase());
  }
  if (rel.startsWith('..' + path.sep) || rel === '..' || path.isAbsolute(rel)) return null;
  return rel;
}

export function verifyBackupForDest(backupPath, destPath) {
  const bSt = fs.lstatSync(backupPath, {throwIfNoEntry: false});
  if (!bSt || bSt.isSymbolicLink() || !bSt.isDirectory()) {
    throw new Error(`Backup path is not a regular directory: ${backupPath}`);
  }
  const backupReal = realpathNative(backupPath);
  const destReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(destPath)));
  assertFiles(backupReal, ['node-build.json', 'staging-manifest.json']);
  const build = JSON.parse(fs.readFileSync(path.join(backupReal, 'node-build.json'), 'utf8'));
  const manifest = JSON.parse(fs.readFileSync(path.join(backupReal, 'staging-manifest.json'), 'utf8'));
  verifyDestOwnershipIdentity(backupReal, manifest, build);
  if (manifest.format === 3) {
    return verifyInstalled(backupReal, manifest, build);
  }
  const requiredForBuild = platformRequired(build.platform);
  for (const [f, hash] of Object.entries(manifest.files)) {
    if (path.isAbsolute(f) || f.split('/').includes('..')) {
      throw new Error('Unsafe mobile staging manifest path');
    }
    if (!isOwnedRegularFileWithSHA(backupReal, f, hash)) {
      throw new Error(`Mobile backup changed after build: ${f}`);
    }
  }
  const remappedLinks = [];
  for (const [f, link] of Object.entries(manifest.links || {})) {
    if (path.isAbsolute(f) || f.split('/').includes('..')) {
      throw new Error('Unsafe mobile dependency path');
    }
    const p = safeChild(backupReal, f);
    assertNoSymlinkEscapeInAncestors(backupReal, path.dirname(p));
    const lst = fs.lstatSync(p, {throwIfNoEntry: false});
    if (!lst || !lst.isSymbolicLink() || fs.readlinkSync(p) !== link) {
      throw new Error(`Mobile dependency link changed: ${f}`);
    }
    const normLinkRel = f.split('\\').join('/');
    if (path.isAbsolute(link) || /^\\\?\?\\/i.test(link)) {
      const linkAbs = stripLinkPrefixAndResolve(link, path.dirname(p));
      const relToDest = relativeInsidePath(destReal, linkAbs);
      if (relToDest === null) {
        throw new Error(`Mobile backup dependency escapes staged runtime (${destReal}): ${f} -> ${link}`);
      }
      const relToDestPosix = relToDest.split(path.sep).join('/');
      const inBackupTarget = relToDestPosix ? safeChild(backupReal, relToDestPosix) : backupReal;
      assertNoSymlinkEscapeInAncestors(backupReal, inBackupTarget);
      if (!sameOrInsidePath(backupReal, realOrAncestor(inBackupTarget)) || !fs.statSync(inBackupTarget, {throwIfNoEntry: false})) {
        throw new Error(`Mobile backup dependency target missing inside backup: ${f} -> ${relToDestPosix}`);
      }
      remappedLinks.push([normLinkRel, relToDestPosix]);
    } else {
      const targetAbs = stripLinkPrefixAndResolve(link, path.dirname(p));
      if (!sameOrInsidePath(backupReal, realOrAncestor(targetAbs)) || !fs.statSync(p, {throwIfNoEntry: false})) {
        throw new Error(`Mobile backup dependency escapes backup runtime: ${f}`);
      }
      const relInBackup = relativeInsidePath(backupReal, targetAbs);
      if (relInBackup === null) {
        throw new Error(`Mobile backup dependency escapes backup runtime: ${f}`);
      }
      remappedLinks.push([normLinkRel, relInBackup.split(path.sep).join('/')]);
    }
  }
  for (const reqRel of [...requiredForBuild, 'node-build.json']) {
    if (manifest.files[reqRel]) continue;
    let covered = false;
    for (const [linkRel, targetRel] of remappedLinks) {
      if (!reqRel.startsWith(linkRel + '/')) continue;
      const suffix = reqRel.slice(linkRel.length + 1);
      const remapped = targetRel ? `${targetRel}/${suffix}` : suffix;
      if (manifest.files[remapped] && isOwnedRegularFileWithSHA(backupReal, remapped, manifest.files[remapped])) {
        covered = true;
        break;
      }
    }
    if (!covered) {
      throw new Error(`Untracked mobile resource: ${reqRel}`);
    }
  }
}

function removeOrQuarantineDest(destPath, { destReal, txId, allowEmpty = true, allowStagedRuntime = false } = {}) {
  const st = fs.lstatSync(destPath, {throwIfNoEntry: false});
  if (!st) return;
  if (st.isSymbolicLink() || !st.isDirectory()) {
    throw new Error(`Refusing to remove symlink or non-directory destination: ${destPath}`);
  }
  try {
    const markerPath = path.join(destPath, STAGE_CANDIDATE_MARKER);
    if (!fs.lstatSync(markerPath, {throwIfNoEntry: false}) && allowStagedRuntime && isOwnedStagedRuntimeDir(destPath)) {
      writeStageCandidateMarker(destPath, txId, destReal);
    }
    removeOwnedDirMarkerLast(destPath, STAGE_CANDIDATE_MARKER, { destReal, txId, allowEmpty });
  } catch {}
  if (fs.lstatSync(destPath, {throwIfNoEntry: false})) {
    const failedDest = `${destPath}.failed.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
    fs.renameSync(destPath, failedDest);
  }
}

function assertTxOwnership(tx, txPath, destReal) {
  if (
    !tx ||
    typeof tx !== 'object' ||
    tx.owner !== STAGE_TX_OWNER ||
    tx.format !== 1 ||
    typeof tx.txId !== 'string' ||
    !/^[0-9a-f]{32}$/.test(tx.txId) ||
    typeof tx.dest !== 'string' ||
    !tx.dest.trim() ||
    !sameResolvedPath(realOrAncestor(stripWinExtendedPrefix(path.resolve(tx.dest))), destReal)
  ) {
    throw new Error(`Refusing unowned or mismatched stage transaction: ${txPath}`);
  }
}

function recoverInterruptedStage(destPath, txPath) {
  const destReal = realOrAncestor(stripWinExtendedPrefix(path.resolve(destPath)));
  const txStat = fs.lstatSync(txPath, {throwIfNoEntry: false});
  if (txStat) {
    if (txStat.isSymbolicLink() || !txStat.isFile()) {
      throw new Error(`Refusing non-regular stage transaction file: ${txPath}`);
    }
    let tx = JSON.parse(fs.readFileSync(txPath, 'utf8'));
    assertTxOwnership(tx, txPath, destReal);
    const backupPath = resolveStrictSiblingDir(destReal, tx.backup, '.prev.');
    const candPath = resolveStrictSiblingDir(destReal, tx.candidate, '.staging.');
    const cleanupCandidate = ({allowEmpty = false} = {}) => {
      if (!candPath) return;
      if (!fs.lstatSync(candPath, {throwIfNoEntry: false})) return;
      if (!isOwnedStageCandidateDir(candPath, destReal, tx.txId, {allowEmpty})) {
        throw new Error(`Refusing to delete unowned staging candidate directory: ${candPath}`);
      }
      removeOwnedDirMarkerLast(candPath, STAGE_CANDIDATE_MARKER, { destReal, txId: tx.txId, allowEmpty });
    };
    const cleanupBackup = ({allowEmpty = false} = {}) => {
      if (!backupPath) return;
      const bSt = fs.lstatSync(backupPath, {throwIfNoEntry: false});
      if (!bSt) return;
      if (bSt.isSymbolicLink() || !bSt.isDirectory()) {
        throw new Error(`Refusing to delete non-directory backup directory: ${backupPath}`);
      }
      if (fs.readdirSync(backupPath).length === 0) {
        if (!allowEmpty) {
          throw new Error(`Refusing empty backup directory outside committed cleanup: ${backupPath}`);
        }
        fs.rmdirSync(backupPath);
        return;
      }
      const hasCleanupMarker = isOwnedBackupCleanupDir(backupPath, destReal, tx.txId);
      if (!hasCleanupMarker && !isOwnedStagedRuntimeDir(backupPath)) {
        throw new Error(`Refusing to delete unowned backup directory: ${backupPath}`);
      }
      if (!hasCleanupMarker) {
        writeStageBackupCleanupMarker(backupPath, tx.txId, destReal);
      }
      removeOwnedDirMarkerLast(backupPath, STAGE_BACKUP_CLEANUP_MARKER, { destReal, txId: tx.txId, allowEmpty });
    };
    const isVerifiedDestDir = (dirPath) => {
      const st = fs.lstatSync(dirPath, {throwIfNoEntry: false});
      if (!st || st.isSymbolicLink() || !st.isDirectory()) return false;
      try {
        verify(dirPath);
        return true;
      } catch {
        return false;
      }
    };
    const finishCommittedCleanup = () => {
      const curDestStat = fs.lstatSync(destReal, {throwIfNoEntry: false});
      if (!isVerifiedDestDir(destReal)) {
        if (backupPath) {
          verifyBackupForDest(backupPath, destReal);
          if (curDestStat) {
            if (!isOwnedStageCandidateDir(destReal, destReal, tx.txId, {allowEmpty: true}) && !isOwnedStagedRuntimeDir(destReal)) {
              throw new Error(`Refusing to replace unowned destination during committed recovery: ${destReal}`);
            }
            removeOrQuarantineDest(destReal, { destReal, txId: tx.txId, allowEmpty: true, allowStagedRuntime: true });
          }
          fs.renameSync(backupPath, destReal);
          verify(destReal);
          cleanupCandidate({allowEmpty: true});
          fs.rmSync(path.join(destReal, STAGE_CANDIDATE_MARKER), {force: true});
          fs.rmSync(txPath, {force: true});
          return;
        }
        throw new Error(`Committed stage destination is missing or invalid without backup: ${destReal}`);
      }
      cleanupBackup({allowEmpty: true});
      cleanupCandidate({allowEmpty: true});
      fs.rmSync(path.join(destReal, STAGE_CANDIDATE_MARKER), {force: true});
      fs.rmSync(txPath, {force: true});
    };
    const destStat = fs.lstatSync(destReal, {throwIfNoEntry: false});

    if (tx.state === 'assembling') {
      cleanupCandidate({allowEmpty: true});
      fs.rmSync(txPath, {force: true});
      return;
    }

    if (tx.state === 'committed') {
      finishCommittedCleanup();
      return;
    }

    if (tx.state === 'swapping' || tx.state === 'rolling-back' || tx.state === 'rollback-restored' || tx.state === 'rollback-failed') {
      if (!destStat && backupPath) {
        verifyBackupForDest(backupPath, destReal);
        fs.renameSync(backupPath, destReal);
        verify(destReal);
        cleanupCandidate({allowEmpty: true});
        fs.rmSync(txPath, {force: true});
        return;
      }
      if (destStat && backupPath) {
        let destValid = false;
        if (tx.state === 'swapping' && !destStat.isSymbolicLink() && destStat.isDirectory()) {
          try {
            verify(destReal);
            destValid = true;
          } catch {}
        }
        if (destValid) {
          tx = { ...tx, state: 'committed', updatedAt: Date.now() };
          writeStageTx(txPath, tx);
          finishCommittedCleanup();
          return;
        }
        verifyBackupForDest(backupPath, destReal);
        if (!isOwnedStageCandidateDir(destReal, destReal, tx.txId, {allowEmpty: true}) && !isOwnedStagedRuntimeDir(destReal)) {
          throw new Error(`Refusing to remove unowned destination during stage recovery: ${destReal}`);
        }
        if (tx.state !== 'rolling-back') {
          tx = { ...tx, state: 'rolling-back', updatedAt: Date.now() };
          writeStageTx(txPath, tx);
        }
        removeOrQuarantineDest(destReal, { destReal, txId: tx.txId, allowEmpty: true, allowStagedRuntime: true });
        fs.renameSync(backupPath, destReal);
        verify(destReal);
        cleanupCandidate({allowEmpty: true});
        fs.rmSync(txPath, {force: true});
        return;
      }
      if (destStat && !backupPath) {
        const allowEmptyDest = tx.state === 'rolling-back' || tx.state === 'rollback-failed' || tx.state === 'rollback-restored';
        const destHasThisTxMarker = isOwnedStageCandidateDir(destReal, destReal, tx.txId, {allowEmpty: allowEmptyDest});
        if (tx.state === 'swapping' && isVerifiedDestDir(destReal)) {
          tx = { ...tx, state: 'committed', updatedAt: Date.now() };
          writeStageTx(txPath, tx);
          finishCommittedCleanup();
          return;
        }
        if (
          (tx.state === 'rolling-back' || tx.state === 'rollback-restored' || tx.state === 'rollback-failed') &&
          !destHasThisTxMarker &&
          isOwnedStagedRuntimeDir(destReal) &&
          isVerifiedDestDir(destReal)
        ) {
          cleanupCandidate({allowEmpty: true});
          fs.rmSync(txPath, {force: true});
          return;
        }
        if (
          tx.priorEmpty === true &&
          !destStat.isSymbolicLink() &&
          destStat.isDirectory() &&
          fs.readdirSync(destReal).length === 0
        ) {
          cleanupCandidate({allowEmpty: true});
          fs.rmSync(txPath, {force: true});
          return;
        }
        if (!destHasThisTxMarker) {
          throw new Error(`Refusing to delete unowned destination without backup: ${destReal}`);
        }
        if (tx.state !== 'rolling-back') {
          tx = { ...tx, state: 'rolling-back', updatedAt: Date.now() };
          writeStageTx(txPath, tx);
        }
        removeOrQuarantineDest(destReal, { destReal, txId: tx.txId, allowEmpty: true });
        cleanupCandidate({allowEmpty: true});
        if (tx.priorEmpty === true) {
          fs.mkdirSync(destReal, {recursive: true});
        }
        fs.rmSync(txPath, {force: true});
        return;
      }
      cleanupCandidate({allowEmpty: true});
      if (tx.priorEmpty === true) {
        fs.mkdirSync(destReal, {recursive: true});
      }
      fs.rmSync(txPath, {force: true});
      return;
    }
    throw new Error(`Unsupported stage transaction state (${tx.state ?? 'unknown'}): ${txPath}`);
  }

  // Missing txPath & missing destPath: recover from a unique verified .prev sibling left by a pre-tx kill.
  if (!fs.lstatSync(destReal, {throwIfNoEntry: false}) && fs.existsSync(path.dirname(destReal))) {
    const parent = path.dirname(destReal);
    const prevPrefix = `${path.basename(destReal)}.prev.`;
    const prevCandidates = fs.readdirSync(parent, {withFileTypes: true})
      .filter((e) => e.name.startsWith(prevPrefix) && !e.isSymbolicLink() && e.isDirectory())
      .map((e) => path.join(parent, e.name));
    if (prevCandidates.length === 1) {
      let valid = false;
      try {
        verifyBackupForDest(prevCandidates[0], destReal);
        valid = true;
      } catch {}
      if (valid) {
        fs.renameSync(prevCandidates[0], destReal);
        verify(destReal);
      }
    }
  }
}

export function stage(work, harness, nodeDir, destination) {
  const workPath = realOrAncestor(normalizeSafePath(work, 'Work directory'));
  const harnessPath = realOrAncestor(normalizeSafePath(harness, 'Harness directory'));
  const nodeDirPath = realOrAncestor(normalizeSafePath(nodeDir, 'Node directory'));
  const destPath = assertDisjointWorkRoot(workPath, destination, 'Destination directory');
  const legacyStagingPrefix = `${destPath}.staging`;
  const temp = `${legacyStagingPrefix}.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
  const lockPath = `${destPath}.lock`;
  const txPath = `${destPath}.stage-tx.json`;
  for (const inputRoot of [workPath, harnessPath, nodeDirPath]) {
    assertDisjointWorkRoot(inputRoot, destPath, 'Destination directory');
    assertDisjointWorkRoot(inputRoot, legacyStagingPrefix, 'Staging directory');
    assertDisjointWorkRoot(inputRoot, temp, 'Staging directory');
  }
  for (const protectedRoot of getUpstreamProtectedRoots()) {
    if (protectedRoot && String(protectedRoot).trim()) {
      const protPath = realOrAncestor(normalizeSafePath(String(protectedRoot), 'Protected directory'));
      assertDisjointWorkRoot(protPath, destPath, 'Destination directory');
      assertDisjointWorkRoot(protPath, legacyStagingPrefix, 'Staging directory');
      assertDisjointWorkRoot(protPath, temp, 'Staging directory');
    }
  }
  return withWorkLease(workPath, () => {
    fs.mkdirSync(path.dirname(destPath), {recursive: true});
    return withOSHandleLock(lockPath, 'Mobile runtime staging', 0, () => {
      recoverInterruptedStage(destPath, txPath);
      assertFiles(workPath, [...shellFiles,'mobile/web/index.html','mobile/web/chisacode/daemon-client.bundle.js','node-build.json']);
      assertFiles(harnessPath, ['apps/cli/lib/bin.js']);
      const build = JSON.parse(fs.readFileSync(path.join(workPath,'node-build.json')));
      supportedPlatform(build.platform);
      const node=nodeRelative(build.platform);
      assertFiles(nodeDirPath,[node]);
      if (build.nodeSHA256 !== sha(path.join(nodeDirPath,node)))
        throw new Error('Mobile runtime must use the exact same-platform Node executable used to build its native modules');
      const txId = crypto.randomBytes(16).toString('hex');
      let backup = '';
      let priorEmpty = false;
      let movedToDest = false;
      let committed = false;
      let tempCreated = false;
      let tempRemoved = false;
      const cleanupTemp = () => {
        if (tempCreated && !tempRemoved) {
          removeOwnedDirMarkerLast(temp, STAGE_CANDIDATE_MARKER, { destReal: destPath, txId, allowEmpty: true });
          tempRemoved = true;
        }
      };

      // Phase A: Register assembling candidate, then assemble and self-verify completely inside temp before touching destPath.
      let buildManifest;
      try {
        writeStageTx(txPath, {
          owner: STAGE_TX_OWNER,
          format: 1,
          txId,
          state: 'assembling',
          pid: process.pid,
          dest: destPath,
          backup: '',
          candidate: temp,
          updatedAt: Date.now(),
        });
        fs.mkdirSync(temp);
        tempCreated = true;
        const tempReal = realOrAncestor(temp);
        writeStageCandidateMarker(tempReal, txId, destPath);
        for (const f of shellFiles) copy(path.join(workPath,f), path.join(temp,f), undefined, tempReal, workPath);
        copy(path.join(workPath,'mobile/web'), path.join(temp,'mobile/web'), undefined, tempReal, workPath);
        // Preserve the lockfile workspace topology, dereferencing workspace junctions.
        // Deliberately no production pruning: it can silently remove native optional deps.
        copy(path.join(workPath,'vendor/chisacode-remote'), path.join(temp,'vendor/chisacode-remote'), undefined, tempReal, workPath);
        // CLI test profiles are not runtime inputs; one fixed-source fixture is an
        // intentionally external snapshot link and must not escape the package.
        const cliTests=path.resolve(harnessPath,'apps/cli/tests');
        const harnessDest = path.join(temp,'vendor/deepseek-harness');
        copy(harnessPath, harnessDest, p=>path.resolve(p)!==cliTests, tempReal, harnessPath);
        composeHarnessScope(harnessDest, tempReal);
        copy(nodeDirPath, path.join(temp,'node'), undefined, tempReal, nodeDirPath);
        for (const f of ['source-provenance.json','node-build.json']) copy(path.join(workPath,f), path.join(temp,f), undefined, tempReal, workPath);
        assertFiles(temp,platformRequired(build.platform));
        const pty = path.join(temp,'vendor/chisacode-remote/node_modules/node-pty');
        const ptyName=build.platform==='win32'?'conpty.node':'pty.node';
        const nativePty=['build/Release','build/Debug',`prebuilds/${build.platform}-${build.arch}`].map(dir=>path.join(pty,dir,ptyName)).find(file=>fs.statSync(file,{throwIfNoEntry:false})?.isFile());
        if (!nativePty) throw new Error(`Mobile runtime node-pty native output missing for ${build.platform}-${build.arch}`);
        const files = {}, links = {};
        function scan(dir) {
          for(const e of fs.readdirSync(dir,{withFileTypes:true})) {
            if (dir === temp && e.name === STAGE_CANDIDATE_MARKER) continue;
            const p = path.join(dir,e.name);
            const key=path.relative(temp,p).split(path.sep).join('/');
            if(e.isSymbolicLink()) links[key]=fs.readlinkSync(p);
            else if(e.isDirectory()) scan(p); else files[key] = sha(p);
          }
        }
        scan(temp);
        buildManifest = (manifestLinks) => JSON.stringify({format:2,platform:build.platform,arch:build.arch,files,links:manifestLinks},null,2);
        const tempManifestPath = path.join(temp,'staging-manifest.json');
        assertNoSymlinkEscapeInAncestors(tempReal, tempManifestPath);
        fs.writeFileSync(tempManifestPath, buildManifest(links));
        verify(temp);

        assertOwnedOrFreshDestDir(destPath);

        // Windows directory junctions store absolute targets. Plan all targets first
        // while every link resolves inside temp, then rebind in one batch before rename.
        const destReal = realOrAncestor(destPath);
        const rebindPlan = [];
        for(const [name,link] of Object.entries(links)) {
          if(!path.isAbsolute(link)) continue;
          const linkAbs = stripWinExtendedPrefix(path.resolve(link));
          let relTarget = path.relative(tempReal, linkAbs);
          if (relTarget.startsWith('..'+path.sep) || relTarget === '..' || path.isAbsolute(relTarget)) {
            relTarget = path.relative(temp, linkAbs);
          }
          if (relTarget.startsWith('..'+path.sep) || relTarget === '..' || path.isAbsolute(relTarget)) {
            throw new Error(`Rebased dependency link escapes staged subtree: ${name} -> ${link}`);
          }
          const finalTarget = stripWinExtendedPrefix(path.resolve(destReal, relTarget));
          if (!sameOrInsidePath(destReal, finalTarget)) {
            throw new Error(`Rebased dependency target escapes destination subtree: ${finalTarget}`);
          }
          const tempTarget = path.join(tempReal, relTarget);
          assertNoSymlinkEscapeInAncestors(tempReal, path.dirname(tempTarget));
          const isDir = fs.statSync(tempTarget).isDirectory();
          const item = safeChild(tempReal, name);
          assertNoSymlinkEscapeInAncestors(tempReal, path.dirname(item));
          rebindPlan.push({name, item, finalTarget, isDir});
        }
        for (const {name, item, finalTarget, isDir} of rebindPlan) {
          fs.unlinkSync(item);
          fs.symlinkSync(finalTarget, item, process.platform === 'win32' && isDir ? 'junction' : undefined);
          links[name] = fs.readlinkSync(item);
        }
        if (rebindPlan.length > 0) {
          fs.writeFileSync(tempManifestPath, buildManifest(links));
        }
      } catch (err) {
        cleanupTemp();
        try {
          const curTx = fs.lstatSync(txPath, {throwIfNoEntry: false});
          if (curTx && curTx.isFile() && !curTx.isSymbolicLink()) {
            const parsed = JSON.parse(fs.readFileSync(txPath, 'utf8'));
            if (parsed && parsed.owner === STAGE_TX_OWNER && parsed.txId === txId) {
              fs.rmSync(txPath, {force: true});
            }
          }
        } catch {}
        throw err;
      }

      // Phase B: Atomic swap + verify up to explicit commit point; any failure restores and verifies exact prior state.
      try {
        const destStat = fs.lstatSync(destPath, {throwIfNoEntry: false});
        let destHasFiles = false;
        let destWasEmpty = false;
        if (destStat) {
          destHasFiles = fs.readdirSync(destPath).length > 0;
          destWasEmpty = !destHasFiles;
          if (destHasFiles) {
            backup = `${destPath}.prev.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
          }
        }
        priorEmpty = destWasEmpty;
        writeStageTx(txPath, {
          owner: STAGE_TX_OWNER,
          format: 1,
          txId,
          state: 'swapping',
          pid: process.pid,
          dest: destPath,
          backup,
          priorEmpty,
          candidate: temp,
          updatedAt: Date.now(),
        });
        if (destHasFiles) {
          fs.renameSync(destPath, backup);
        } else if (destWasEmpty) {
          fs.rmdirSync(destPath);
        }
        fs.renameSync(temp, destPath);
        movedToDest = true;
        tempRemoved = true;
        verify(destPath);
        writeStageTx(txPath, {
          owner: STAGE_TX_OWNER,
          format: 1,
          txId,
          state: 'committed',
          pid: process.pid,
          dest: destPath,
          backup,
          priorEmpty,
          candidate: temp,
          updatedAt: Date.now(),
        });
        committed = true;
      } catch (err) {
        if (!committed) {
          const rollbackErrors = [];
          let backupRestored = false;
          if (movedToDest) {
            try {
              writeStageTx(txPath, {
                owner: STAGE_TX_OWNER,
                format: 1,
                txId,
                state: 'rolling-back',
                pid: process.pid,
                dest: destPath,
                backup,
                priorEmpty,
                candidate: temp,
                updatedAt: Date.now(),
              });
            } catch (txErr) {
              rollbackErrors.push(`record rolling-back state failed: ${txErr?.message || txErr}`);
            }
            try {
              removeOwnedDirMarkerLast(destPath, STAGE_CANDIDATE_MARKER, { destReal: destPath, txId, allowEmpty: true });
            } catch (rmErr) {
              rollbackErrors.push(`remove unverified candidate at ${destPath} failed: ${rmErr?.message || rmErr}`);
            }
            if (fs.existsSync(destPath)) {
              const failedDest = `${destPath}.failed.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
              try {
                fs.renameSync(destPath, failedDest);
                rollbackErrors.push(`unverified candidate quarantined at ${failedDest}`);
              } catch (quarantineErr) {
                rollbackErrors.push(`unverified candidate still remains at ${destPath}: ${quarantineErr?.message || quarantineErr}`);
              }
            }
          }
          if (backup && fs.existsSync(backup)) {
            if (fs.existsSync(destPath)) {
              rollbackErrors.push(`rollback skipped restore because ${destPath} is still occupied; known-good backup retained at ${backup}`);
            } else {
              try {
                fs.renameSync(backup, destPath);
                if (!fs.existsSync(destPath) || fs.existsSync(backup)) {
                  rollbackErrors.push(`restore from backup ${backup} to ${destPath} did not complete; backup exists=${fs.existsSync(backup)}`);
                } else {
                  try {
                    verify(destPath);
                    backupRestored = true;
                  } catch (verifyRestoreErr) {
                    rollbackErrors.push(`restored backup verification failed: ${verifyRestoreErr?.message || verifyRestoreErr}`);
                  }
                }
              } catch (restoreErr) {
                rollbackErrors.push(`restore backup ${backup} to ${destPath} failed: ${restoreErr?.message || restoreErr}; known-good backup retained at ${backup}`);
              }
            }
          } else if (!backup && priorEmpty && !fs.lstatSync(destPath, {throwIfNoEntry: false})) {
            try {
              fs.mkdirSync(destPath, {recursive: false});
              backupRestored = true;
            } catch (restoreEmptyErr) {
              rollbackErrors.push(`restore empty destination ${destPath} failed: ${restoreEmptyErr?.message || restoreEmptyErr}`);
            }
          }
          try {
            cleanupTemp();
          } catch (tempErr) {
            rollbackErrors.push(`cleanup temp ${temp} failed: ${tempErr?.message || tempErr}`);
          }
          if (rollbackErrors.length > 0) {
            try {
              writeStageTx(txPath, {
                owner: STAGE_TX_OWNER,
                format: 1,
                txId,
                state: backupRestored ? 'rollback-restored' : 'rollback-failed',
                pid: process.pid,
                dest: destPath,
                backup: backupRestored ? '' : backup,
                priorEmpty,
                candidate: temp,
                rollbackErrors,
                updatedAt: Date.now(),
              });
            } catch {}
            throw new Error(`${err?.message || err}; rollback incomplete (${rollbackErrors.join('; ')})`, {cause: err});
          }
          fs.rmSync(txPath, {force: true});
        }
        throw err;
      }

      // Phase C: Retire verified backup BEFORE removing destPath's candidate ownership marker
      // so interrupted cleanup still recognizes destPath as owned while .prev exists.
      if (backup && fs.lstatSync(backup, {throwIfNoEntry: false})) {
        writeStageBackupCleanupMarker(backup, txId, destPath);
        removeOwnedDirMarkerLast(backup, STAGE_BACKUP_CLEANUP_MARKER, { destReal: destPath, txId, allowEmpty: false });
      }
      fs.rmSync(path.join(destPath, STAGE_CANDIDATE_MARKER), {force: true});
      fs.rmSync(txPath, {force: true});
    });
  });
}
const installedRequired = [
  ...shellFiles, 'mobile/web/index.html', 'mobile/web/chisacode/daemon-client.bundle.js',
  ...['exports','pairing-offer','relay-device-credential-store','relay-pairing-link-store'].map(name => `${server}${name}.js`),
  'vendor/chisacode-remote/node_modules/@chisacode/protocol/dist/connection-offer.js',
  'vendor/chisacode-remote/node_modules/@chisacode/relay/dist/e2ee.js',
  'vendor/chisacode-remote/node_modules/better-sqlite3/build/Release/better_sqlite3.node',
  `${server}speech/providers/local/sherpa/assets/silero_vad.onnx`, 'LICENSE', 'NOTICE',
];
const electronResources = ['icudtl.dat','resources.pak','chrome_100_percent.pak','chrome_200_percent.pak','v8_context_snapshot.bin','snapshot_blob.bin'];
const peerArtifacts = ['apps/cli/lib/bin.js','packages/core/session/lib/index.js','packages/session/session-persistence/lib/index.js'];
function bundledNode(root) {
  return ['node.exe','node/node.exe','node/bin/node'].map(relative => path.join(root,relative)).find(file => fs.statSync(file,{throwIfNoEntry:false})?.isFile());
}
export function probeNative(root, output) {
  root=realpathNative(root);
  const executable=bundledNode(root);
  if(!executable)throw Error('Mobile runtime resource missing: bundled Node');
  const env={...process.env,ELECTRON_RUN_AS_NODE:'1'};
  // Inherited stdio avoids named-pipe restrictions; windowsHide suppresses the
  // Electron-as-Node console as well as the normal Node console.
  const result=spawnSync(executable,[fileURLToPath(new URL('./mobile-runtime-probe.cjs',import.meta.url)),root,path.resolve(output)],{env,stdio:'inherit',windowsHide:true,timeout:30000});
  if(result.error||result.status!==0)throw Error(`Mobile native ABI probe failed: ${result.error?.message||result.status}`);
  const build=JSON.parse(fs.readFileSync(output,'utf8'));
  if(build.platform!==process.platform||build.arch!==process.arch||!['node','electron'].includes(build.runtime)||build.nodeSHA256!==sha(executable))throw Error('Mobile native probe identity mismatch');
  return build;
}
export function recordInstalled(root) {
  root=realpathNative(root);
  assertFiles(root,installedRequired);
  if(fs.existsSync(path.join(root,'staging-manifest.json'))||fs.existsSync(path.join(root,'node-build.json')))throw Error('Record installed mobile runtime only in a fresh unrecorded copy');
  const buildPath=path.join(root,'node-build.json');
  try {
    const build=probeNative(root,buildPath);
    if(build.runtime==='electron')assertFiles(root,electronResources);
    const peer=path.join(path.dirname(root),'deepseek-harness'),harnessArtifacts={};
    for(const relative of peerArtifacts) {const filename=path.join(peer,relative);if(!inside(path.dirname(root),realpathNative(filename)))throw Error('Mobile Host peer escapes vendor graph');harnessArtifacts[relative]=sha(filename);}
    const graph=inventoryGraph(root,['staging-manifest.json','debug.log']);
    const version=JSON.parse(fs.readFileSync(path.join(peer,'package.json'),'utf8')).version;
    const profile=Object.keys(installedHostVersions).find(key=>installedHostVersions[key]===version);
    if(!profile)throw Error('Unsupported installed mobile Host version');
    const manifest={format:3,profile,platform:build.platform,arch:build.arch,nodePath:path.relative(root,bundledNode(root)).split(path.sep).join('/'),files:graph.files,links:graph.links,harnessPeer:{path:'../deepseek-harness',artifacts:harnessArtifacts}};
    fs.writeFileSync(path.join(root,'staging-manifest.json'),JSON.stringify(manifest,null,2)+'\n',{flag:'wx'});
    verify(root);
    return {profile:manifest.profile,runtime:build.runtime,node:build.node,abi:build.abi,files:Object.keys(graph.files).length,links:Object.keys(graph.links).length};
  } catch(error) {
    for(const filename of [buildPath,path.join(root,'staging-manifest.json')])if(fs.existsSync(filename))fs.unlinkSync(filename);
    throw error;
  }
}
export function verifyInstalled(root,manifest,build) {
  if(!Object.hasOwn(installedHostVersions,manifest.profile)||manifest.platform!==build.platform||manifest.arch!==build.arch||!['node','electron'].includes(build.runtime)||!/^v\d+\.\d+\.\d+/.test(build.node)||!/^\d+$/.test(String(build.abi)))throw Error('Unsupported installed mobile runtime identity');
  supportedPlatform(build.platform);
  const executable=safeChild(root,manifest.nodePath);
  if(!manifest.files[manifest.nodePath]||sha(executable)!==build.nodeSHA256)throw Error('Mobile Node build provenance mismatch');
  verifyGraph(root,{schemaVersion:1,files:manifest.files,links:manifest.links},{exclude:['staging-manifest.json','debug.log']});
  assertFiles(root,installedRequired);
  if(build.runtime==='electron') {if(!build.electron)throw Error('Electron mobile runtime is missing its runtime version');assertFiles(root,electronResources);}
  const native=Object.keys(build.nativeArtifacts||{});
  if(!native.some(name=>name.endsWith('better_sqlite3.node'))||!native.some(name=>/(?:conpty|pty)\.node$/.test(name)))throw Error('Mobile runtime has no actual SQLite/PTY ABI load proof');
  for(const [relative,expected] of Object.entries(build.nativeArtifacts))if(manifest.files[relative]!==expected||sha(safeChild(root,relative))!==expected)throw Error(`Mobile native binding proof changed: ${relative}`);
  if(manifest.harnessPeer?.path!=='../deepseek-harness')throw Error('Mobile runtime is missing its exact Host peer');
  const vendor=realpathNative(path.dirname(root)),peer=path.join(vendor,'deepseek-harness');
  if(manifest.profile!=='installed-rc2') {
    if(JSON.parse(fs.readFileSync(path.join(peer,'package.json'),'utf8')).version!==installedHostVersions[manifest.profile])throw Error('Mobile Host version mismatch');
    assertFiles(root,['mobile/web/whale-ui/viewer.html', ...['standalone-runtime','icons','mermaid','three','echarts-core','echarts-full'].map(name=>`mobile/web/whale-ui/assets/${name}.js`)]);
  }
  for(const relative of peerArtifacts) {
    const filename=safeChild(peer,relative);
    if(!inside(vendor,realpathNative(filename))||sha(filename)!==manifest.harnessPeer.artifacts?.[relative])throw Error(`Mobile Host peer changed: ${relative}`);
  }
  return build;
}
export function verify(root) {
  assertFiles(root,['node-build.json','staging-manifest.json']);
  root=realpathNative(root);
  const build = JSON.parse(fs.readFileSync(path.join(root,'node-build.json')));
  const manifest = JSON.parse(fs.readFileSync(path.join(root,'staging-manifest.json')));
  verifyDestOwnershipIdentity(root, manifest, build);
  if(manifest.format===3)return verifyInstalled(root,manifest,build);
  const requiredForBuild=platformRequired(build.platform);
  assertFiles(root,requiredForBuild);
  for(const f of [...requiredForBuild,'node-build.json']) if(!manifest.files[f] && !Object.keys(manifest.links || {}).some(link => f.startsWith(link+'/'))) throw new Error(`Untracked mobile resource: ${f}`);
  for(const [f,hash] of Object.entries(manifest.files)) {
    if(path.isAbsolute(f) || f.split('/').includes('..')) throw new Error('Unsafe mobile staging manifest path');
    assertFiles(root,[f]);
    if(sha(path.join(root,f)) !== hash) throw new Error(`Mobile runtime changed after build: ${f}`);
  }
  for(const [f,link] of Object.entries(manifest.links || {})) {
    if(path.isAbsolute(f) || f.split('/').includes('..')) throw new Error('Unsafe mobile dependency path');
    const p=path.join(root,f);
    if(!fs.lstatSync(p).isSymbolicLink() || fs.readlinkSync(p)!==link) throw new Error(`Mobile dependency link changed: ${f}`);
    const relative=path.relative(realpathNative(root),realpathNative(p));
    if(relative==='..' || relative.startsWith('..'+path.sep) || path.isAbsolute(relative)) throw new Error(`Mobile dependency escapes staged runtime: ${f}`);
  }
}
export function parsePrepareCLIArgs(args) {
  if (!args[0]?.startsWith('--')) {
    if (args.some((arg) => typeof arg === 'string' && arg.startsWith('--'))) {
      throw new Error('Cannot mix positional prepare arguments with -- flags');
    }
    if (args.length < 2 || !String(args[0]).trim() || !String(args[1]).trim()) {
      throw new Error('prepare requires --source and --work flags (or >=2 positional args)');
    }
    return {
      source: args[0],
      work: args[1],
      modelFile: args[2] || '',
      extraProtected: args.slice(3),
    };
  }
  let source = '';
  let work = '';
  let modelFile = '';
  const extraProtected = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    if (!arg.startsWith('--')) {
      throw new Error(`Unexpected positional argument for prepare: ${arg}`);
    }
    const eq = arg.indexOf('=');
    const flag = eq >= 0 ? arg.slice(0, eq) : arg;
    let value = eq >= 0 ? arg.slice(eq + 1) : '';
    if (eq < 0) {
      if (i + 1 >= args.length || args[i + 1].startsWith('--')) {
        throw new Error(`Missing value for ${flag}`);
      }
      value = args[++i];
    }
    if (!value || !String(value).trim()) {
      throw new Error(`Empty value for ${flag}`);
    }
    if (flag === '--source') {
      if (source) throw new Error('Duplicate --source flag');
      source = value;
    } else if (flag === '--work') {
      if (work) throw new Error('Duplicate --work flag');
      work = value;
    } else if (flag === '--model') {
      if (modelFile) throw new Error('Duplicate --model flag');
      modelFile = value;
    } else if (flag === '--protect') {
      extraProtected.push(value);
    } else {
      throw new Error(`Unknown prepare flag: ${flag}`);
    }
  }
  if (!source || !work) {
    throw new Error('prepare requires non-empty --source and --work flags');
  }
  return { source, work, modelFile, extraProtected };
}
export function parseWorkLockCLIArgs(args) {
  let work = '';
  let token = '';
  let source = '';
  let modelFile = '';
  let ownerPid;
  let requireClean;
  let parent = '';
  let prefix = '';
  const extraProtected = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    if (!arg.startsWith('--')) {
      throw new Error(`Unexpected positional argument for work-lock: ${arg}`);
    }
    if (arg === '--require-clean') {
      if (requireClean === false) throw new Error('Conflicting --require-clean and --drain-only flags');
      requireClean = true;
      continue;
    }
    if (arg === '--drain-only') {
      if (requireClean === true) throw new Error('Conflicting --require-clean and --drain-only flags');
      requireClean = false;
      continue;
    }
    const eq = arg.indexOf('=');
    const flag = eq >= 0 ? arg.slice(0, eq) : arg;
    let value = eq >= 0 ? arg.slice(eq + 1) : '';
    if (eq < 0) {
      if (i + 1 >= args.length || args[i + 1].startsWith('--')) {
        throw new Error(`Missing value for ${flag}`);
      }
      value = args[++i];
    }
    if (!value || !String(value).trim()) {
      throw new Error(`Empty value for ${flag}`);
    }
    if (flag === '--work') {
      if (work) throw new Error('Duplicate --work flag');
      work = value;
    } else if (flag === '--token') {
      if (token) throw new Error('Duplicate --token flag');
      token = value;
    } else if (flag === '--source') {
      if (source) throw new Error('Duplicate --source flag');
      source = value;
    } else if (flag === '--model') {
      if (modelFile) throw new Error('Duplicate --model flag');
      modelFile = value;
    } else if (flag === '--protect') {
      extraProtected.push(value);
    } else if (flag === '--owner-pid') {
      if (ownerPid !== undefined) throw new Error('Duplicate --owner-pid flag');
      ownerPid = value;
    } else if (flag === '--parent') {
      if (parent) throw new Error('Duplicate --parent flag');
      parent = value;
    } else if (flag === '--prefix') {
      if (prefix) throw new Error('Duplicate --prefix flag');
      prefix = value;
    } else {
      throw new Error(`Unknown work-lock flag: ${flag}`);
    }
  }
  if (!work || !token) {
    throw new Error('work-lock requires non-empty --work and --token flags');
  }
  return {
    work,
    token,
    source,
    modelFile,
    extraProtected,
    ownerPid,
    requireClean: requireClean === undefined ? true : requireClean,
    requireCleanRaw: requireClean,
    parent,
    prefix,
  };
}
export function parseExecWorkCLIArgs(args) {
  const sep = args.indexOf('--');
  if (sep < 0 || sep >= args.length - 1) {
    throw new Error('exec-work requires `-- <command> [args...]`');
  }
  const flagArgs = args.slice(0, sep);
  const command = args[sep + 1];
  const commandArgs = args.slice(sep + 2);
  let work = '';
  let token = '';
  let source = '';
  let modelFile = '';
  const extraProtected = [];
  for (let i = 0; i < flagArgs.length; i++) {
    const arg = flagArgs[i];
    if (!arg.startsWith('--')) {
      throw new Error(`Unexpected positional argument for exec-work: ${arg}`);
    }
    const eq = arg.indexOf('=');
    const flag = eq >= 0 ? arg.slice(0, eq) : arg;
    let value = eq >= 0 ? arg.slice(eq + 1) : '';
    if (eq < 0) {
      if (i + 1 >= flagArgs.length || flagArgs[i + 1].startsWith('--')) {
        throw new Error(`Missing value for ${flag}`);
      }
      value = flagArgs[++i];
    }
    if (!value || !String(value).trim()) {
      throw new Error(`Empty value for ${flag}`);
    }
    if (flag === '--work') {
      if (work) throw new Error('Duplicate --work flag');
      work = value;
    } else if (flag === '--token') {
      if (token) throw new Error('Duplicate --token flag');
      token = value;
    } else if (flag === '--source') {
      if (source) throw new Error('Duplicate --source flag');
      source = value;
    } else if (flag === '--model') {
      if (modelFile) throw new Error('Duplicate --model flag');
      modelFile = value;
    } else if (flag === '--protect') {
      extraProtected.push(value);
    } else {
      throw new Error(`Unknown exec-work flag: ${flag}`);
    }
  }
  if (!work || !command) {
    throw new Error('exec-work requires --work and a command');
  }
  return { work, token, source, modelFile, extraProtected, command, commandArgs };
}
export function parseWorkChildrenCLIArgs(args) {
  let work = '';
  let token = '';
  const pids = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    if (!arg.startsWith('--')) {
      throw new Error(`Unexpected positional argument for register-work-children: ${arg}`);
    }
    const eq = arg.indexOf('=');
    const flag = eq >= 0 ? arg.slice(0, eq) : arg;
    let value = eq >= 0 ? arg.slice(eq + 1) : '';
    if (eq < 0) {
      if (i + 1 >= args.length || args[i + 1].startsWith('--')) {
        throw new Error(`Missing value for ${flag}`);
      }
      value = args[++i];
    }
    if (!value || !String(value).trim()) {
      throw new Error(`Empty value for ${flag}`);
    }
    if (flag === '--work') {
      if (work) throw new Error('Duplicate --work flag');
      work = value;
    } else if (flag === '--token') {
      if (token) throw new Error('Duplicate --token flag');
      token = value;
    } else if (flag === '--pid') {
      const pidNum = Number(value);
      if (!Number.isInteger(pidNum) || pidNum <= 0) {
        throw new Error(`Invalid child PID for register-work-children: ${value}`);
      }
      pids.push(pidNum);
    } else {
      throw new Error(`Unknown register-work-children flag: ${flag}`);
    }
  }
  if (!work || !token) {
    throw new Error('register-work-children requires non-empty --work and --token flags');
  }
  return { work, token, pids };
}
export function registerWorkChildren(work, token, pids = []) {
  const workPath = normalizeWorkLockRoot(work);
  if (!hasMatchingWorkLease(workPath, token)) {
    throw new Error(`Work directory lock token is invalid or expired: ${workPath}`);
  }
  for (const pid of pids) {
    if (Number.isInteger(pid) && pid > 0) {
      updateWorkLeaseChild(workPath, token, pid, undefined, 'add');
    }
  }
}
async function runExecGate(args) {
  const sep = args.indexOf('--');
  if (sep < 0 || sep >= args.length - 1) {
    throw new Error('_exec-gate requires `-- <command> [args...]`');
  }
  const metaArgs = args.slice(0, sep);
  let gateWork = '';
  let gateToken = '';
  for (let i = 0; i < metaArgs.length; i += 2) {
    if (metaArgs[i] === '--work' && i + 1 < metaArgs.length) gateWork = metaArgs[i + 1];
    else if (metaArgs[i] === '--token' && i + 1 < metaArgs.length) gateToken = metaArgs[i + 1];
    else throw new Error(`Unknown _exec-gate flag: ${metaArgs[i]}`);
  }
  const command = args[sep + 1];
  const commandArgs = args.slice(sep + 2);
  const b = Buffer.alloc(1);
  let released = false;
  let drainedBytes = 0;
  while (drainedBytes < 64) {
    try {
      const n = fs.readSync(3, b, 0, 1, null);
      if (n === 0) break;
      drainedBytes += n;
      if (b[0] === 0x47) {
        released = true;
      }
    } catch (err) {
      if (err && (err.code === 'EAGAIN' || err.code === 'EINTR')) continue;
      break;
    }
  }
  try { fs.closeSync(3); } catch {}
  if (!released) return 1;
  const useShell = process.platform === 'win32' && /\.(?:cmd|bat)$/i.test(command);
  const child = spawn(command, commandArgs, {
    stdio: 'inherit',
    shell: useShell,
    windowsHide: false,
  });
  let innerPid = 0;
  if (gateWork && gateToken && Number.isInteger(child.pid) && child.pid > 0) {
    innerPid = child.pid;
    try {
      updateWorkLeaseChild(gateWork, gateToken, innerPid, undefined, 'add');
    } catch (regErr) {
      try { child.kill('SIGKILL'); } catch {}
      throw new Error(`Failed to register child PID ${innerPid} on work lease ${gateWork}: ${regErr?.message || regErr}`, { cause: regErr });
    }
  }
  try {
    return await new Promise((resolve, reject) => {
      let settled = false;
      const forwardSignal = (sig) => {
        try { child.kill(sig); } catch {}
      };
      const onSigInt = () => forwardSignal('SIGINT');
      const onSigTerm = () => forwardSignal('SIGTERM');
      const cleanupSignals = () => {
        process.off('SIGINT', onSigInt);
        process.off('SIGTERM', onSigTerm);
      };
      process.on('SIGINT', onSigInt);
      process.on('SIGTERM', onSigTerm);
      child.once('error', (err) => {
        if (settled) return;
        settled = true;
        cleanupSignals();
        reject(err);
      });
      child.once('exit', (code, signal) => {
        if (settled) return;
        settled = true;
        cleanupSignals();
        resolve(code ?? (signal ? 1 : 0));
      });
    });
  } finally {
    if (innerPid && gateWork && gateToken) {
      try {
        updateWorkLeaseChild(gateWork, gateToken, innerPid, undefined, 'remove');
      } catch {}
    }
  }
}
function startWinJobHolder(childPid, parentPid, drainTimeoutMs) {
  const psScript = `
$ErrorActionPreference = 'Stop'
$cs = @'
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Threading;

public static class MobileWinJobHolder {
    [StructLayout(LayoutKind.Sequential)]
    public struct IO_COUNTERS {
        public ulong ReadOperationCount, WriteOperationCount, OtherOperationCount, ReadTransferCount, WriteTransferCount, OtherTransferCount;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
        public long PerProcessUserTimeLimit, PerJobUserTimeLimit;
        public uint LimitFlags;
        public UIntPtr MinimumWorkingSetSize, MaximumWorkingSetSize;
        public uint ActiveProcessLimit;
        public UIntPtr Affinity;
        public uint PriorityClass, SchedulingClass;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
        public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
        public IO_COUNTERS IoInfo;
        public UIntPtr ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed;
    }
    [StructLayout(LayoutKind.Sequential)]
    public struct JOBOBJECT_BASIC_ACCOUNTING_INFORMATION {
        public long TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime;
        public uint TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses;
    }
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern IntPtr CreateJobObjectW(IntPtr lpJobAttributes, string lpName);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool SetInformationJobObject(IntPtr hJob, int infoClass, ref JOBOBJECT_EXTENDED_LIMIT_INFORMATION info, uint length);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool QueryInformationJobObject(IntPtr hJob, int infoClass, IntPtr buf, uint len, out uint retLen);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool TerminateJobObject(IntPtr hJob, uint uExitCode);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern IntPtr OpenProcess(uint desiredAccess, bool inheritHandle, uint processId);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern uint WaitForSingleObject(IntPtr handle, uint ms);
    [DllImport("kernel32.dll", SetLastError = true)]
    public static extern bool CloseHandle(IntPtr handle);

    private static uint QueryActiveProcesses(IntPtr job) {
        int sz = Marshal.SizeOf(typeof(JOBOBJECT_BASIC_ACCOUNTING_INFORMATION));
        IntPtr ptr = Marshal.AllocHGlobal(sz);
        try {
            uint ret;
            if (!QueryInformationJobObject(job, 1, ptr, (uint)sz, out ret)) {
                throw new InvalidOperationException("QueryInformationJobObject(Accounting) failed: " + Marshal.GetLastWin32Error());
            }
            var acc = (JOBOBJECT_BASIC_ACCOUNTING_INFORMATION)Marshal.PtrToStructure(ptr, typeof(JOBOBJECT_BASIC_ACCOUNTING_INFORMATION));
            return acc.ActiveProcesses;
        } finally {
            Marshal.FreeHGlobal(ptr);
        }
    }

    private static long[] QueryProcessIds(IntPtr job) {
        int slots = 256;
        while (true) {
            int sz = 8 + slots * IntPtr.Size;
            IntPtr ptr = Marshal.AllocHGlobal(sz);
            try {
                uint ret;
                if (QueryInformationJobObject(job, 3, ptr, (uint)sz, out ret)) {
                    int inList = Marshal.ReadInt32(ptr, 4);
                    var pids = new long[inList];
                    for (int i = 0; i < inList; i++) {
                        pids[i] = Marshal.ReadIntPtr(ptr, 8 + i * IntPtr.Size).ToInt64();
                    }
                    return pids;
                }
                int err = Marshal.GetLastWin32Error();
                if (err == 234) {
                    int assigned = Marshal.ReadInt32(ptr, 0);
                    slots = Math.Max(slots * 2, assigned + 64);
                    continue;
                }
                return new long[0];
            } finally {
                Marshal.FreeHGlobal(ptr);
            }
        }
    }

    private static int WaitZeroActive(IntPtr job, int timeoutMs) {
        Stopwatch sw = Stopwatch.StartNew();
        while (true) {
            uint active = QueryActiveProcesses(job);
            if (active == 0) return 0;
            if (sw.ElapsedMilliseconds >= timeoutMs) return (int)active;
            Thread.Sleep(25);
        }
    }

    public static int Run(uint childPid, uint parentPid, int drainTimeoutMs) {
        IntPtr job = CreateJobObjectW(IntPtr.Zero, null);
        if (job == IntPtr.Zero) throw new InvalidOperationException("CreateJobObjectW failed: " + Marshal.GetLastWin32Error());
        bool jobClosed = false;
        int shuttingDown = 0;
        try {
            var ext = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
            ext.BasicLimitInformation.LimitFlags = 0x2000; // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE (no breakaway allowed)
            if (!SetInformationJobObject(job, 9, ref ext, (uint)Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION)))) {
                throw new InvalidOperationException("SetInformationJobObject failed: " + Marshal.GetLastWin32Error());
            }
            IntPtr hChild = OpenProcess(0x00100101u, false, childPid); // SYNCHRONIZE | PROCESS_SET_QUOTA | PROCESS_TERMINATE
            if (hChild == IntPtr.Zero) {
                throw new InvalidOperationException("OpenProcess(child) failed: " + Marshal.GetLastWin32Error());
            }
            try {
                if (!AssignProcessToJobObject(job, hChild)) {
                    throw new InvalidOperationException("AssignProcessToJobObject failed: " + Marshal.GetLastWin32Error());
                }
            } finally {
                CloseHandle(hChild);
            }
            IntPtr hParent = OpenProcess(0x00100000u, false, parentPid); // SYNCHRONIZE
            if (hParent == IntPtr.Zero) {
                TerminateJobObject(job, 1);
                throw new InvalidOperationException("OpenProcess(parent) failed: " + Marshal.GetLastWin32Error());
            }
            Thread parentWatch = new Thread(() => {
                try {
                    WaitForSingleObject(hParent, 0xFFFFFFFFu);
                } finally {
                    CloseHandle(hParent);
                }
                if (Interlocked.CompareExchange(ref shuttingDown, 1, 0) == 0) {
                    TerminateJobObject(job, 1);
                    CloseHandle(job);
                    Environment.Exit(1);
                }
            });
            parentWatch.IsBackground = true;
            parentWatch.Start();

            Console.Out.WriteLine("ASSIGNED");
            Console.Out.Flush();

            string cmd;
            while ((cmd = Console.In.ReadLine()) != null) {
                cmd = cmd.Trim();
                if (cmd == "TERMINATE") {
                    Interlocked.Exchange(ref shuttingDown, 1);
                    TerminateJobObject(job, 1);
                    int rem = WaitZeroActive(job, 5000);
                    if (rem == 0) {
                        Console.Out.WriteLine("TERMINATED:");
                        Console.Out.Flush();
                        return 0;
                    }
                    long[] alive = QueryProcessIds(job);
                    Console.Out.WriteLine("ALIVE:" + string.Join(",", alive));
                    Console.Out.Flush();
                    return 2;
                }
                if (cmd == "DRAIN") {
                    Interlocked.Exchange(ref shuttingDown, 1);
                    int rem = WaitZeroActive(job, drainTimeoutMs);
                    if (rem == 0) {
                        Console.Out.WriteLine("DRAINED");
                        Console.Out.Flush();
                        return 0;
                    }
                    long[] preTermPids = QueryProcessIds(job);
                    TerminateJobObject(job, 1);
                    int remAfter = WaitZeroActive(job, 5000);
                    if (remAfter == 0) {
                        Console.Out.WriteLine("TERMINATED:" + string.Join(",", preTermPids));
                        Console.Out.Flush();
                        return 0;
                    }
                    long[] alive = QueryProcessIds(job);
                    Console.Out.WriteLine("ALIVE:" + string.Join(",", alive));
                    Console.Out.Flush();
                    return 2;
                }
            }
            if (Interlocked.CompareExchange(ref shuttingDown, 1, 0) == 0) {
                TerminateJobObject(job, 1);
            }
            return 1;
        } finally {
            Interlocked.Exchange(ref shuttingDown, 1);
            if (!jobClosed) {
                CloseHandle(job);
            }
        }
    }
}
'@
Add-Type -TypeDefinition $cs
$code = [MobileWinJobHolder]::Run([uint32]${Number(childPid)}, [uint32]${Number(parentPid)}, [int]${Number(drainTimeoutMs)})
exit $code
`;
  const encoded = Buffer.from(psScript, 'utf16le').toString('base64');
  const holder = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', encoded], {
    stdio: ['pipe', 'pipe', 'pipe'],
    detached: false,
    windowsHide: true,
  });
  let outBuf = '';
  let errBuf = '';
  const lineQueue = [];
  const lineWaiters = [];
  const pushLine = (line) => {
    if (lineWaiters.length > 0) {
      const waiter = lineWaiters.shift();
      waiter.resolve(line);
    } else {
      lineQueue.push(line);
    }
  };
  let exited = false;
  let exitInfo = null;
  const flushWaitersWithError = (err) => {
    while (lineWaiters.length > 0) {
      lineWaiters.shift().reject(err);
    }
  };
  holder.stdout.on('data', (chunk) => {
    outBuf += chunk.toString('utf8');
    while (true) {
      const nl = outBuf.indexOf('\n');
      if (nl < 0) break;
      const line = outBuf.slice(0, nl).trim();
      outBuf = outBuf.slice(nl + 1);
      if (line) pushLine(line);
    }
  });
  holder.stdout.on('end', () => {
    const tail = outBuf.trim();
    outBuf = '';
    if (tail) pushLine(tail);
  });
  holder.stderr.on('data', (chunk) => {
    errBuf += chunk.toString('utf8');
  });
  const exitPromise = new Promise((resolve) => {
    holder.once('close', (code, signal) => {
      exited = true;
      exitInfo = { code, signal };
      flushWaitersWithError(new Error(`Windows Job Object holder exited unexpectedly (code=${code}, signal=${signal}): ${errBuf.trim()}`));
      resolve(exitInfo);
    });
    holder.once('error', (err) => {
      exited = true;
      exitInfo = { code: 1, error: err };
      flushWaitersWithError(err);
      resolve(exitInfo);
    });
  });
  const nextLine = (timeoutMs) => new Promise((resolve, reject) => {
    if (lineQueue.length > 0) {
      resolve(lineQueue.shift());
      return;
    }
    if (exited) {
      reject(new Error(`Windows Job Object holder exited before response: ${errBuf.trim() || exitInfo?.code}`));
      return;
    }
    const timer = setTimeout(() => {
      const idx = lineWaiters.indexOf(entry);
      if (idx >= 0) lineWaiters.splice(idx, 1);
      reject(new Error(`Timed out waiting for Windows Job Object holder: ${errBuf.trim()}`));
    }, timeoutMs);
    const entry = {
      resolve: (val) => { clearTimeout(timer); resolve(val); },
      reject: (err) => { clearTimeout(timer); reject(err); },
    };
    lineWaiters.push(entry);
  });
  return {
    pid: holder.pid || 0,
    ready: () => nextLine(15000).then((line) => {
      if (line !== 'ASSIGNED') {
        throw new Error(`Unexpected Windows Job Object holder status: ${line} ${errBuf.trim()}`);
      }
    }),
    sendCommand: (cmd, timeoutMs) => {
      try {
        holder.stdin.write(`${cmd}\n`);
      } catch (err) {
        return Promise.reject(err);
      }
      return nextLine(timeoutMs);
    },
    kill: () => { try { holder.kill('SIGKILL'); } catch {} },
    waitExit: () => exitPromise,
  };
}
export function matchPosixWorkProcesses(records, { rootPid = 0, pgid = 0, execId = '', token = '', workPath = '', selfPid = process.pid } = {}) {
  const childrenByPpid = new Map();
  for (const r of records || []) {
    if (!r || !Number.isInteger(r.pid) || r.pid <= 0 || r.pid === selfPid) continue;
    if (Number.isInteger(r.ppid) && r.ppid > 0) {
      let arr = childrenByPpid.get(r.ppid);
      if (!arr) {
        arr = [];
        childrenByPpid.set(r.ppid, arr);
      }
      arr.push(r.pid);
    }
  }
  const treePids = new Set();
  if (Number.isInteger(rootPid) && rootPid > 0) {
    const queue = [rootPid];
    while (queue.length > 0) {
      const cur = queue.shift();
      for (const childPid of (childrenByPpid.get(cur) || [])) {
        if (childPid !== selfPid && !treePids.has(childPid)) {
          treePids.add(childPid);
          queue.push(childPid);
        }
      }
    }
  }
  const matched = new Set();
  const execNeedle = execId ? `WHALEISLE_MOBILE_WORK_EXEC_ID=${execId}` : '';
  const hasExactExecEnv = (r) => {
    if (!execNeedle) return false;
    if (Array.isArray(r.envEntries)) {
      return r.envEntries.includes(execNeedle);
    }
    if (typeof r.environ === 'string' && r.environ) {
      return r.environ.split(/[\0\r\n]+/).includes(execNeedle);
    }
    return false;
  };
  for (const r of records || []) {
    if (!r || !Number.isInteger(r.pid) || r.pid <= 0 || r.pid === selfPid) continue;
    if (
      treePids.has(r.pid) ||
      (Number.isInteger(pgid) && pgid > 0 && r.pgid === pgid) ||
      hasExactExecEnv(r)
    ) {
      matched.add(r.pid);
    }
  }
  // Transitive closure over descendants of all provably owned processes (e.g., setsid children that cleared env).
  const closureQueue = [...matched];
  while (closureQueue.length > 0) {
    const cur = closureQueue.shift();
    for (const childPid of (childrenByPpid.get(cur) || [])) {
      if (childPid !== selfPid && !matched.has(childPid)) {
        matched.add(childPid);
        closureQueue.push(childPid);
      }
    }
  }
  return [...matched].sort((a, b) => a - b);
}

export function parseMacKernProcArgs2(buf, optionsOrEndian = os.endianness()) {
  if (!Buffer.isBuffer(buf) || buf.length < 4) return null;
  const isOpts = optionsOrEndian && typeof optionsOrEndian === 'object';
  const endian = isOpts ? (optionsOrEndian.endian || os.endianness()) : (optionsOrEndian || os.endianness());
  const ptrSize = isOpts && Number.isInteger(optionsOrEndian.ptrSize) && optionsOrEndian.ptrSize > 0
    ? optionsOrEndian.ptrSize
    : 8;
  const argc = endian === 'BE' ? buf.readInt32BE(0) : buf.readInt32LE(0);
  if (!Number.isInteger(argc) || argc < 0 || argc > 65536) return null;
  let offset = 4;
  const execNul = buf.indexOf(0, offset);
  if (execNul < 0) return null;
  offset = execNul + 1;
  const execLenWithNul = offset - 4;
  const padMax = (ptrSize - (execLenWithNul % ptrSize)) % ptrSize;
  let skippedPad = 0;
  while (offset < buf.length && skippedPad < padMax && buf[offset] === 0) {
    offset += 1;
    skippedPad += 1;
  }
  for (let i = 0; i < argc; i += 1) {
    const argNul = buf.indexOf(0, offset);
    if (argNul < 0) return null;
    offset = argNul + 1;
  }
  const envEntries = [];
  while (offset < buf.length) {
    while (offset < buf.length && buf[offset] === 0) offset += 1;
    if (offset >= buf.length) break;
    const nextNul = buf.indexOf(0, offset);
    const end = nextNul < 0 ? buf.length : nextNul;
    const entry = buf.subarray(offset, end).toString('utf8');
    if (entry && entry.includes('=')) {
      envEntries.push(entry);
    }
    offset = nextNul < 0 ? buf.length : nextNul + 1;
  }
  return envEntries;
}

function parseLinuxProcStat(rawStat) {
  const rparen = rawStat.lastIndexOf(')');
  if (rparen < 0) return null;
  const pid = Number(rawStat.slice(0, rawStat.indexOf('(')).trim());
  const rest = rawStat.slice(rparen + 1).trim().split(/\s+/);
  if (!Number.isInteger(pid) || pid <= 0 || rest.length < 3) return null;
  const state = rest[0];
  const ppid = Number(rest[1]);
  const pgid = Number(rest[2]);
  const startTime = rest.length >= 20 && /^\d+$/.test(rest[19]) ? BigInt(rest[19]) : null;
  return { pid, state, ppid: Number.isInteger(ppid) ? ppid : 0, pgid: Number.isInteger(pgid) ? pgid : 0, startTime };
}

export function readLinuxProcRecords({
  procRoot = '/proc',
  uid = typeof process.getuid === 'function' ? process.getuid() : -1,
  selfPid = process.pid,
  selfStartTime = undefined,
  readdirSync = fs.readdirSync,
  statSync = fs.statSync,
  readFileSync = fs.readFileSync,
  isAlive = isProcessAlive,
} = {}) {
  const entries = readdirSync(procRoot, {withFileTypes: true});
  const records = [];
  const isGoneErr = (err, pid) => Boolean(err && (err.code === 'ENOENT' || err.code === 'ESRCH')) || !isAlive(pid);
  const joinProc = (...parts) => (procRoot === '/proc' ? path.posix.join(procRoot, ...parts) : path.join(procRoot, ...parts));
  let resolvedSelfStartTime = null;
  if (typeof selfStartTime === 'bigint' || (typeof selfStartTime === 'number' && Number.isInteger(selfStartTime))) {
    resolvedSelfStartTime = BigInt(selfStartTime);
  } else if (Number.isInteger(selfPid) && selfPid > 0) {
    try {
      const selfStat = parseLinuxProcStat(readFileSync(joinProc(String(selfPid), 'stat'), 'utf8'));
      if (selfStat && selfStat.pid === selfPid) {
        resolvedSelfStartTime = selfStat.startTime ?? null;
      }
    } catch {}
  }
  for (const e of entries) {
    const name = typeof e === 'string' ? e : e?.name;
    if (typeof name !== 'string' || !/^\d+$/.test(name)) continue;
    const pid = Number(name);
    if (!Number.isInteger(pid) || pid <= 0 || pid === selfPid) continue;
    let procSt;
    try {
      procSt = statSync(joinProc(name));
    } catch (err) {
      if (isGoneErr(err, pid)) continue;
      throw new Error(`Failed to stat /proc/${name} during work drain check: ${err?.code || err?.message || err}`);
    }
    const procUid = procSt?.uid;
    const sameUid = Number.isInteger(uid) && uid >= 0 && procUid === uid;
    let rawStat;
    try {
      rawStat = readFileSync(joinProc(name, 'stat'), 'utf8');
    } catch (err) {
      if (isGoneErr(err, pid)) continue;
      if (!sameUid && (err?.code === 'EACCES' || err?.code === 'EPERM')) continue;
      throw new Error(`Failed to read /proc/${name}/stat during work drain check: ${err?.code || err?.message || err}`);
    }
    const parsed = parseLinuxProcStat(rawStat);
    if (!parsed) {
      if (sameUid) {
        throw new Error(`Failed to parse /proc/${name}/stat for live same-UID process ${pid}`);
      }
      continue;
    }
    if (parsed.state === 'Z' || parsed.state === 'X') continue;
    let envEntries = [];
    try {
      const rawEnv = readFileSync(joinProc(name, 'environ'), 'utf8');
      envEntries = rawEnv ? rawEnv.split('\0').filter((item) => item.length > 0 && item.includes('=')) : [];
    } catch (err) {
      if (isGoneErr(err, pid)) continue;
      const startedBeforeSelf = (
        resolvedSelfStartTime !== null &&
        parsed.startTime !== null &&
        parsed.startTime < resolvedSelfStartTime
      );
      if ((sameUid && !startedBeforeSelf) || (err?.code !== 'EACCES' && err?.code !== 'EPERM')) {
        throw new Error(`Failed to read /proc/${name}/environ for live pid ${pid}: ${err?.code || err?.message || err}`);
      }
    }
    records.push({ pid: parsed.pid, ppid: parsed.ppid, pgid: parsed.pgid, uid: procUid, envEntries });
  }
  return records;
}

function listPosixProcessesViaProc() {
  return readLinuxProcRecords();
}

const DARWIN_KERN_PROCARGS2_PY = `
import base64, ctypes, ctypes.util, errno, json, os, sys
libc_path = ctypes.util.find_library('c') or '/usr/lib/libSystem.B.dylib'
libc = ctypes.CDLL(libc_path, use_errno=True)
libc.sysctl.argtypes = [ctypes.POINTER(ctypes.c_int), ctypes.c_uint, ctypes.c_void_p, ctypes.POINTER(ctypes.c_size_t), ctypes.c_void_p, ctypes.c_size_t]
libc.sysctl.restype = ctypes.c_int
argmax_mib = (ctypes.c_int * 2)(1, 8)
argmax = ctypes.c_int(0)
argmax_sz = ctypes.c_size_t(ctypes.sizeof(argmax))
max_bytes = 262144
if libc.sysctl(argmax_mib, 2, ctypes.byref(argmax), ctypes.byref(argmax_sz), None, 0) == 0 and argmax.value > 0:
    max_bytes = min(max(argmax.value, 65536), 4 * 1024 * 1024)
ok = {}
errors = {}
for line in sys.stdin:
    s = line.strip()
    if not s:
        continue
    pid = int(s)
    mib = (ctypes.c_int * 3)(1, 49, pid)
    buf_sz = max_bytes
    for _attempt in range(6):
        sz = ctypes.c_size_t(buf_sz)
        buf = ctypes.create_string_buffer(buf_sz)
        ctypes.set_errno(0)
        rc = libc.sysctl(mib, 3, buf, ctypes.byref(sz), None, 0)
        if rc == 0:
            if sz.value >= 4:
                ok[str(pid)] = base64.b64encode(buf.raw[:sz.value]).decode('ascii')
            else:
                errors[str(pid)] = {'code': 'EINVAL', 'errno': errno.EINVAL, 'message': 'KERN_PROCARGS2 returned < 4 bytes'}
            break
        err = ctypes.get_errno()
        if err == errno.ENOMEM and buf_sz < 4 * 1024 * 1024:
            buf_sz = min(buf_sz * 2, 4 * 1024 * 1024)
            continue
        code = 'ESRCH' if err == errno.ESRCH else ('EPERM' if err in (errno.EPERM, errno.EACCES) else f'ERRNO_{err}')
        errors[str(pid)] = {'code': code, 'errno': int(err), 'message': os.strerror(err) if err > 0 else 'sysctl KERN_PROCARGS2 failed'}
        break
sys.stdout.write(json.dumps({'ok': ok, 'errors': errors}))
`;

export function applyDarwinProcArgs2Results(
  records,
  payload,
  {
    myUid = typeof process.getuid === 'function' ? process.getuid() : -1,
    selfPid = process.pid,
    isAlive = isProcessAlive,
    parseArgs2 = parseMacKernProcArgs2,
  } = {}
) {
  const okMap = isPlainJsonObject(payload?.ok) ? payload.ok : (isPlainJsonObject(payload) && !payload.errors ? payload : {});
  const errMap = isPlainJsonObject(payload?.errors) ? payload.errors : {};
  for (const rec of records) {
    if (!rec || !Number.isInteger(rec.pid) || rec.pid === selfPid) continue;
    const pidKey = String(rec.pid);
    const sameUid = Number.isInteger(myUid) && myUid >= 0 && rec.uid === myUid;
    if (Object.prototype.hasOwnProperty.call(okMap, pidKey)) {
      const b64 = okMap[pidKey];
      const parsedEnv = typeof b64 === 'string' && b64.length > 0 ? parseArgs2(Buffer.from(b64, 'base64')) : null;
      if (!parsedEnv) {
        if (sameUid && isAlive(rec.pid)) {
          throw new Error(`Failed to parse KERN_PROCARGS2 for live same-UID pid ${rec.pid}`);
        }
        rec.envEntries = [];
      } else {
        rec.envEntries = parsedEnv;
      }
      continue;
    }
    if (Object.prototype.hasOwnProperty.call(errMap, pidKey)) {
      const errEntry = errMap[pidKey];
      const code = String(errEntry?.code || '');
      if (code !== 'ESRCH' && isAlive(rec.pid)) {
        if (sameUid || code !== 'EPERM') {
          throw new Error(`macOS KERN_PROCARGS2 failed for live pid ${rec.pid} (${code || errEntry?.message || 'unknown'})`);
        }
      }
      continue;
    }
    if (sameUid && isAlive(rec.pid)) {
      throw new Error(`macOS KERN_PROCARGS2 missing result for live same-UID pid ${rec.pid}`);
    }
  }
  return records;
}

export function parsePosixPsOutput(stdout) {
  const records = [];
  for (const line of String(stdout || '').split(/\r?\n/)) {
    const m = line.trim().match(/^(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\S+)$/);
    if (!m) continue;
    const state = m[5];
    if (state.startsWith('Z') || state.startsWith('X')) continue;
    const pid = Number(m[1]);
    records.push({
      pid,
      ppid: Number(m[2]),
      pgid: Number(m[3]),
      uid: Number(m[4]),
      envEntries: [],
    });
  }
  return records;
}

function listPosixProcessesViaPs() {
  const psRes = spawnSync('ps', ['-ax', '-o', 'pid=,ppid=,pgid=,uid=,state='], { encoding: 'utf8', maxBuffer: 16 * 1024 * 1024 });
  if (psRes.error || psRes.status !== 0) {
    throw new Error(`ps process enumeration failed (${psRes.error?.message || `exit ${psRes.status}`})`);
  }
  const records = parsePosixPsOutput(psRes.stdout);
  if (process.platform === 'darwin' && records.length > 0) {
    const pyRes = spawnSync('python3', ['-c', DARWIN_KERN_PROCARGS2_PY], {
      input: records.map((r) => r.pid).join('\n'),
      encoding: 'utf8',
      timeout: 15000,
      killSignal: 'SIGKILL',
      maxBuffer: 32 * 1024 * 1024,
    });
    if (pyRes.error || pyRes.status !== 0) {
      throw new Error(`macOS KERN_PROCARGS2 enumeration failed (${pyRes.stderr?.trim() || pyRes.error?.message || `exit ${pyRes.status}`})`);
    }
    const payload = JSON.parse(pyRes.stdout || '{}');
    applyDarwinProcArgs2Results(records, payload);
  }
  return records;
}

export function findRemainingPosixWorkProcesses({ rootPid = 0, pgid = 0, execId = '', token = '', workPath = '' } = {}) {
  if (process.platform === 'win32') return { ok: true, pids: [] };
  try {
    const records = process.platform === 'linux' ? listPosixProcessesViaProc() : listPosixProcessesViaPs();
    const pids = matchPosixWorkProcesses(records, { rootPid, pgid, execId, token, workPath, selfPid: process.pid });
    return { ok: true, pids };
  } catch (err) {
    return { ok: false, pids: [], error: err?.message || String(err) };
  }
}

export async function execWorkTransaction({ work, token: externalToken = '', source = '', modelFile = '', extraProtected = [], command, commandArgs = [] }) {
  const workPath = normalizeWorkLockRoot(work);
  let effectiveToken = typeof externalToken === 'string' ? externalToken.trim() : '';
  const ownsLease = !effectiveToken;
  const execId = crypto.randomBytes(8).toString('hex');
  if (ownsLease) {
    validateWorkDisjointness(work, { source, modelFile, extraProtected });
    effectiveToken = crypto.randomBytes(16).toString('hex');
    acquireWorkLock(workPath, effectiveToken, { source, modelFile, extraProtected, ownerPid: process.pid });
  } else {
    tryEnterExistingWorkLease(workPath, effectiveToken, execId, { requireEnter: true });
  }
  const envDrainMs = Number(process.env.WHALEISLE_MOBILE_DRAIN_TIMEOUT_MS);
  const drainTimeoutMs = (Number.isInteger(envDrainMs) && envDrainMs > 0) ? envDrainMs : 15000;
  let markedInFlight = !ownsLease;
  let registeredChildPid = 0;
  let registeredPgid;
  let winHolder = null;
  let winHolderPid = 0;
  let winTerminatePromise = null;
  let drainFailed = false;
  let drainConfirmed = false;
  let drainErrorMessage = '';
  let receivedSignal = false;
  let spawnedGate = false;
  let gateChild = null;
  try {
    if (!markedInFlight) {
      markWorkLeaseExecInFlight(workPath, effectiveToken, execId, 'add');
      markedInFlight = true;
    }
    const selfScript = fileURLToPath(import.meta.url);
    const child = spawn(
      process.execPath,
      [selfScript, '_exec-gate', '--work', workPath, '--token', effectiveToken, '--', command, ...commandArgs],
      {
        stdio: ['inherit', 'inherit', 'inherit', 'pipe'],
        detached: process.platform !== 'win32',
        env: {
          ...process.env,
          WHALEISLE_MOBILE_WORK_LOCK_TOKEN: effectiveToken,
          WHALEISLE_MOBILE_WORK_EXEC_ID: execId,
        },
        windowsHide: false,
      }
    );
    spawnedGate = true;
    gateChild = child;
    const gateStream = child.stdio && child.stdio[3];
    if (gateStream && typeof gateStream.on === 'function') {
      gateStream.on('error', () => {});
    }
    const exitPromise = new Promise((resolve, reject) => {
      let settled = false;
      const forwardSignal = (sig) => {
        receivedSignal = true;
        try {
          if (process.platform === 'win32' && winHolder) {
            if (!winTerminatePromise) {
              winTerminatePromise = winHolder.sendCommand('TERMINATE', 7000);
              void winTerminatePromise.catch(() => {});
            }
          } else if (process.platform !== 'win32' && registeredPgid) {
            process.kill(-registeredPgid, sig);
          } else if (registeredChildPid) {
            child.kill(sig);
          }
        } catch {}
      };
      const onSigInt = () => forwardSignal('SIGINT');
      const onSigTerm = () => forwardSignal('SIGTERM');
      const cleanupSignals = () => {
        process.off('SIGINT', onSigInt);
        process.off('SIGTERM', onSigTerm);
      };
      process.on('SIGINT', onSigInt);
      process.on('SIGTERM', onSigTerm);
      child.once('error', (err) => {
        if (settled) return;
        settled = true;
        cleanupSignals();
        reject(err);
      });
      child.once('exit', (code, signal) => {
        if (settled) return;
        settled = true;
        cleanupSignals();
        resolve(code ?? (signal ? 1 : 0));
      });
    });
    if (!Number.isInteger(child.pid) || child.pid <= 0) {
      try { child.kill('SIGKILL'); } catch {}
      throw new Error(`Failed to obtain PID for work transaction process (${command})`);
    }
    registeredChildPid = child.pid;
    registeredPgid = process.platform !== 'win32' ? child.pid : undefined;
    try {
      updateWorkLeaseChild(workPath, effectiveToken, registeredChildPid, registeredPgid, 'add');
    } catch (regErr) {
      try { child.kill('SIGKILL'); } catch {}
      try { child.stdio?.[3]?.destroy(); } catch {}
      throw regErr;
    }

    if (process.platform === 'win32') {
      winHolder = startWinJobHolder(registeredChildPid, process.pid, drainTimeoutMs);
      if (Number.isInteger(winHolder.pid) && winHolder.pid > 0) {
        winHolderPid = winHolder.pid;
        try {
          updateWorkLeaseChild(workPath, effectiveToken, winHolderPid, undefined, 'add');
        } catch (regHolderErr) {
          try { child.kill('SIGKILL'); } catch {}
          try { child.stdio?.[3]?.destroy(); } catch {}
          try { winHolder.kill(); } catch {}
          throw regHolderErr;
        }
      }
      try {
        await winHolder.ready();
      } catch (holderErr) {
        drainFailed = true;
        drainErrorMessage = `Failed to bind Windows Job Object for ${workPath}: ${holderErr?.message || holderErr}`;
        try { child.kill('SIGKILL'); } catch {}
        try { child.stdio?.[3]?.destroy(); } catch {}
        try { winHolder.kill(); } catch {}
        throw new Error(drainErrorMessage, { cause: holderErr });
      }
    }

    if (gateStream && typeof gateStream.end === 'function') {
      try {
        gateStream.end('G');
      } catch {}
    }
    const exitCode = await exitPromise;
    return exitCode;
  } finally {
    if (!spawnedGate) {
      drainConfirmed = true;
    } else if (process.platform === 'win32') {
      if (winHolder && !drainFailed) {
        try {
          const [resp, holderRes] = await Promise.all([
            winTerminatePromise || winHolder.sendCommand(receivedSignal ? 'TERMINATE' : 'DRAIN', drainTimeoutMs + 8000),
            winHolder.waitExit(),
          ]);
          if (resp === 'DRAINED' && holderRes?.code === 0) {
            drainConfirmed = true;
          } else if (resp.startsWith('TERMINATED:') && holderRes?.code === 0) {
            drainConfirmed = true;
            if (!receivedSignal) {
              const terminatedPids = resp.slice('TERMINATED:'.length);
              drainErrorMessage = `Windows process tree exceeded drain timeout (${drainTimeoutMs}ms) and was terminated by Job Object (pids: ${terminatedPids || 'unknown'}) for ${workPath}`;
            }
          } else if (resp.startsWith('ALIVE:')) {
            const aliveList = resp.slice('ALIVE:'.length).split(',').map((s) => Number(s.trim())).filter((n) => Number.isInteger(n) && n > 0);
            for (const apid of aliveList) {
              try {
                updateWorkLeaseChild(workPath, effectiveToken, apid, undefined, 'add');
              } catch {}
            }
            drainFailed = true;
            drainErrorMessage = `Windows process tree remained alive after TerminateJobObject (${aliveList.join(',')}); retaining lease on ${workPath}`;
          } else {
            drainFailed = true;
            drainErrorMessage = `Unexpected Windows Job Object outcome (resp=${resp}, code=${holderRes?.code}); retaining lease on ${workPath}`;
          }
        } catch (winErr) {
          drainFailed = true;
          drainErrorMessage = `Windows Job Object drain failed: ${winErr?.message || winErr}; retaining lease on ${workPath}`;
        }
      } else {
        drainFailed = true;
      }
    } else if (registeredPgid) {
      // Supported POSIX contract: without OS subreaper/cgroup isolation (Windows Job Objects),
      // POSIX drain tracking terminates only provably owned processes via PGID, PPID tree,
      // inherited WHALEISLE_MOBILE_WORK_EXEC_ID env, and their descendants, and fails closed
      // if process enumeration errors or any owned descendant survives cleanup.
      const posixFilter = { rootPid: registeredChildPid, pgid: registeredPgid, execId, token: effectiveToken, workPath };
      const deadline = Date.now() + drainTimeoutMs;
      let scanResult = findRemainingPosixWorkProcesses(posixFilter);
      while (scanResult.ok && (isProcessGroupAlive(registeredPgid) || scanResult.pids.length > 0)) {
        if (Date.now() >= deadline) {
          drainFailed = true;
          try { process.kill(-registeredPgid, 'SIGKILL'); } catch {}
          for (const remPid of scanResult.pids) {
            try { process.kill(remPid, 'SIGKILL'); } catch {}
          }
          await new Promise((r) => setTimeout(r, 50));
          const afterKill = findRemainingPosixWorkProcesses(posixFilter);
          const leakedPids = new Set(afterKill.ok ? afterKill.pids : scanResult.pids);
          for (const lpid of leakedPids) {
            try { updateWorkLeaseChild(workPath, effectiveToken, lpid, registeredPgid, 'add'); } catch {}
          }
          drainErrorMessage = !afterKill.ok
            ? `POSIX process scan failed during drain timeout (${afterKill.error}); retaining lease on ${workPath}`
            : `POSIX process tree (pgid=${registeredPgid}, pids=${[...leakedPids].join(',') || 'active'}) remained alive after child exit; retaining lease on ${workPath}`;
          break;
        }
        await new Promise((r) => setTimeout(r, 25));
        scanResult = findRemainingPosixWorkProcesses(posixFilter);
      }
      if (!scanResult.ok && !drainFailed) {
        drainFailed = true;
        drainErrorMessage = `POSIX process scan failed while confirming drain (${scanResult.error}); retaining lease on ${workPath}`;
      }
      if (!drainFailed) {
        drainConfirmed = true;
      }
    } else {
      drainFailed = true;
    }

    if (drainConfirmed && !drainFailed) {
      if (winHolderPid) {
        try {
          updateWorkLeaseChild(workPath, effectiveToken, winHolderPid, undefined, 'remove');
        } catch {}
      }
      if (registeredChildPid) {
        try {
          updateWorkLeaseChild(workPath, effectiveToken, registeredChildPid, registeredPgid, 'remove');
        } catch {}
      }
      if (markedInFlight) {
        try {
          markWorkLeaseExecInFlight(workPath, effectiveToken, execId, 'remove');
        } catch {}
      }
      if (ownsLease) {
        releaseWorkLock(workPath, effectiveToken);
      }
    } else {
      if (markedInFlight) {
        try {
          markWorkLeaseDrainFailed(workPath, effectiveToken, drainErrorMessage || `Process drain unconfirmed for ${workPath}`);
        } catch {}
      }
      if (gateChild) {
        try { gateChild.stdio?.[3]?.destroy(); } catch {}
      }
    }
    if (drainErrorMessage) {
      throw new Error(drainErrorMessage);
    }
  }
}
if(process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [mode,...args] = process.argv.slice(2);
  if(mode === 'prepare-offline-windows') console.log(JSON.stringify(prepareOfflineWindows(...args),null,2));
  else if(mode === 'prepare') {
    const { source, work, modelFile, extraProtected } = parsePrepareCLIArgs(args);
    prepare(source, work, modelFile, extraProtected);
  }
  else if(mode === 'lock-work') {
    const { work, token, source, modelFile, extraProtected, ownerPid, requireCleanRaw } = parseWorkLockCLIArgs(args);
    if (requireCleanRaw === false) {
      throw new Error('lock-work does not accept --drain-only');
    }
    const defaultOwner = process.ppid > 1 && isProcessAlive(process.ppid) ? process.ppid : process.pid;
    acquireWorkLock(work, token, { source, modelFile, extraProtected, ownerPid: ownerPid ?? defaultOwner, requireClean: requireCleanRaw === true });
  }
  else if(mode === 'unlock-work') {
    const { work, token } = parseWorkLockCLIArgs(args);
    releaseWorkLock(work, token);
  }
  else if(mode === 'assert-work-drained') {
    const { work, token } = parseWorkLockCLIArgs(args);
    assertWorkLeaseDrained(work, token);
  }
  else if(mode === 'begin-work-cleanup') {
    const { work, token, requireClean } = parseWorkLockCLIArgs(args);
    beginWorkCleanup(work, token, { requireClean });
  }
  else if(mode === 'clean-work') {
    const { work, token, parent, prefix } = parseWorkLockCLIArgs(args);
    if (!parent || !prefix) {
      throw new Error('clean-work requires non-empty --parent and --prefix flags');
    }
    cleanWorkDirectory(work, token, { parent, prefix });
  }
  else if(mode === 'register-work-children') {
    const { work, token, pids } = parseWorkChildrenCLIArgs(args);
    registerWorkChildren(work, token, pids);
  }
  else if(mode === 'exec-work') {
    const exitStatus = await execWorkTransaction(parseExecWorkCLIArgs(args));
    if (exitStatus !== 0) process.exitCode = exitStatus;
  }
  else if(mode === '_exec-gate') {
    const gateStatus = await runExecGate(args);
    if (gateStatus !== 0) process.exitCode = gateStatus;
  }
  else if(mode === 'bundle') bundle(...args);
  else if(mode === 'record') record(...args);
  else if(mode === 'stage') stage(...args);
  else if(mode === 'verify') console.log(JSON.stringify(verify(...args) || {verified:true}));
  else if(mode === 'record-installed') console.log(JSON.stringify(recordInstalled(...args),null,2));
  else if(mode === 'probe') console.log(JSON.stringify(probeNative(...args),null,2));
  else throw new Error('Expected prepare-offline-windows, prepare, lock-work, unlock-work, register-work-children, exec-work, bundle, record, stage, verify, record-installed, or probe');
}
