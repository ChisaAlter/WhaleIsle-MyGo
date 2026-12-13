const { spawn } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { loadWorkspaceAuthority, isPathInside } = require('./workspace-authority');

let workspaceAuthority = null;

/** Test seam: pin the trust root (node:test runs outside Electron). */
function setWorkspaceAuthority(authority) {
  workspaceAuthority = authority;
}

/**
 * Authorize a renderer-supplied cwd against the boot workspace and every
 * harness-registered workspace root.
 * @param {unknown} cwd
 * @returns {string | null}
 */
function resolveAuthorizedCwd(cwd) {
  if (workspaceAuthority === null) workspaceAuthority = loadWorkspaceAuthority();
  return workspaceAuthority.resolveAuthorizedCwd(cwd);
}

function asCwd(cwd) {
  return resolveAuthorizedCwd(cwd);
}

/** Resolve a renderer-supplied relative path inside its authorized workspace root. */
function resolveInsideWorkspace(cwd, relativePath) {
  if (workspaceAuthority === null) workspaceAuthority = loadWorkspaceAuthority();
  return workspaceAuthority.resolveInside(cwd, relativePath);
}

/** Wall-clock limit for status/list/read git children. */
const GIT_TIMEOUT_MS = 60_000;
/** Commit timeout: leftover / husky / pre-push may run for minutes. */
const COMMIT_TIMEOUT_MS = 10 * 60_000;
/** Background fetch must not stall the titlebar. */
const FETCH_TIMEOUT_MS = 5_000;
/** Timeout for `gh repo view` / `gh pr list`. */
const GH_TIMEOUT_MS = 30_000;
/** Retained stdout cap; overflow kills the child and sets truncated. */
const GIT_MAX_OUTPUT_BYTES = 2 * 1024 * 1024;
/** Prepared-commit patch cap. */
const PREPARED_COMMIT_PATCH_MAX_OUTPUT_BYTES = 49_000;
/** Range-diff patch cap. */
const RANGE_DIFF_PATCH_MAX_OUTPUT_BYTES = 59_000;
const OUTPUT_TRUNCATED_MARKER = '\n\n[truncated]';

function withTruncationMarker(text, truncated) {
  const raw = String(text || '');
  if (!truncated) return raw;
  return raw.endsWith('[truncated]') ? raw : `${raw}${OUTPUT_TRUNCATED_MARKER}`;
}

/**
 * Env for a git child. Uses the full `process.env` (no
 * `GIT_CEILING_DIRECTORIES`) and strips Electron npm_config_* so leftover
 * / npx do not inherit `electron-skip-binary-download`.
 * @returns {NodeJS.ProcessEnv}
 */
function gitChildEnv() {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (
      /^(npm_config_electron|MAGPIE_|GIT_CONFIG_KEY_|GIT_CONFIG_VALUE_)/i.test(key)
      || /^(GIT_CONFIG_PARAMETERS|GIT_CONFIG_COUNT)$/i.test(key)
    ) {
      delete env[key];
    }
  }
  delete env.ELECTRON_RUN_AS_NODE;
  delete env.GIT_DIR;
  delete env.GIT_WORK_TREE;
  delete env.GIT_INDEX_FILE;
  delete env.GIT_COMMON_DIR;
  delete env.GIT_OBJECT_DIRECTORY;
  delete env.GIT_ALTERNATE_OBJECT_DIRECTORIES;
  // Electron / IDE parents may set a ceiling that hides the workspace repo.
  delete env.GIT_CEILING_DIRECTORIES;
  env.GIT_TERMINAL_PROMPT = '0';
  env.GIT_ASKPASS = '';
  env.GCM_INTERACTIVE = 'never';
  env.SSH_ASKPASS = '';
  env.SSH_ASKPASS_REQUIRE = 'never';
  env.LC_ALL = 'C';
  return env;
}

/**
 * Kill a spawned git/gh child and, on Windows, its whole process tree.
 * `child.kill()` on win32 terminates only the direct process; git routinely
 * has live descendants (hooks, ssh, credential helpers) that would otherwise
 * survive a timeout or output-overflow kill and keep holding index locks.
 * `taskkill /T` walks the tree; `/F` is required because a killed git child
 * does not pump messages. POSIX stays on the default SIGTERM.
 * @param {import('node:child_process').ChildProcess} child
 * @param {{ platform?: NodeJS.Platform, spawnKiller?: typeof spawn }} [options] test seams.
 */
function killProcessTree(child, { platform = process.platform, spawnKiller = spawn } = {}) {
  if (platform === 'win32' && typeof child.pid === 'number') {
    try {
      const killer = spawnKiller('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
        windowsHide: true,
        stdio: 'ignore',
      });
      // taskkill missing or unrunnable → at least kill the direct child.
      killer.on('error', () => { child.kill(); });
      // taskkill ran but failed (access denied, and 128 = tree already gone):
      // SIGTERM the direct child so the git process itself never survives a
      // timeout. Killing an already-dead child is a no-op.
      killer.on('exit', (code) => {
        if (code !== 0) child.kill();
      });
      killer.unref();
      return;
    } catch {
      // Synchronous spawn failure (EPERM and kin); fall through to plain kill.
    }
  }
  child.kill();
}

function run(command, args, cwd, limits = {}) {
  const timeoutMs = limits.timeoutMs ?? GIT_TIMEOUT_MS;
  const maxBytes = limits.maxBytes ?? GIT_MAX_OUTPUT_BYTES;
  return new Promise((resolve) => {
    let settled = false;
    const finish = (result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(result);
    };
    const child = spawn(command, args, {
      cwd,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...gitChildEnv(), ...(limits.env || {}) },
    });
    const stdoutChunks = [];
    const stderrChunks = [];
    let stdoutBytes = 0;
    let stderrBytes = 0;
    let truncated = false;
    let timedOut = false;
    let spawnError = null;
    let streamError = null;
    /** Decode once at a settle point so multibyte sequences split across
     *  chunk boundaries never produce replacement characters. */
    const decode = () => ({
      stdout: Buffer.concat(stdoutChunks).toString('utf8'),
      stderr: Buffer.concat(stderrChunks).toString('utf8'),
    });
    const timer = setTimeout(() => {
      timedOut = true;
      killProcessTree(child);
      // Keep the repository write owner until the child has actually exited.
      // Returning at the kill request would admit another write while this one
      // or its hooks still own Git's index/ref locks.
    }, timeoutMs);
    const onLine = typeof limits.onLine === 'function' ? limits.onLine : null;
    let lineBuf = '';
    const pushLines = (chunk) => {
      if (!onLine) return;
      lineBuf += chunk.toString('utf8');
      const parts = lineBuf.split(/\r?\n/);
      lineBuf = parts.pop() ?? '';
      for (const line of parts) {
        const clean = sanitizeProgressText(line);
        if (clean) onLine(clean);
      }
    };
    child.stdout.on('data', (chunk) => {
      const next = stdoutBytes + chunk.length;
      if (next > maxBytes) {
        const remain = Math.max(0, maxBytes - stdoutBytes);
        if (remain > 0) stdoutChunks.push(chunk.subarray(0, remain));
        stdoutBytes = maxBytes;
        truncated = true;
        killProcessTree(child);
        return;
      }
      stdoutBytes = next;
      stdoutChunks.push(chunk);
      pushLines(chunk);
    });
    child.stderr.on('data', (chunk) => {
      // Bound stderr the same way as stdout.
      const next = stderrBytes + chunk.length;
      if (next > maxBytes) {
        const remain = Math.max(0, maxBytes - stderrBytes);
        if (remain > 0) stderrChunks.push(chunk.subarray(0, remain));
        stderrBytes = maxBytes;
        truncated = true;
        killProcessTree(child);
        return;
      }
      stderrBytes = next;
      stderrChunks.push(chunk);
      pushLines(chunk);
    });
    // Windows can also fail the pipe sockets after spawn rejects its cwd.
    // Wait for close and report the spawn failure once, rather than leaving
    // unhandled ENOTCONN events after the caller has already resumed.
    child.stdout.on('error', error => { streamError = error; });
    child.stderr.on('error', error => { streamError = error; });
    child.on('error', (error) => {
      spawnError = error;
    });
    child.on('close', (code) => {
      if (onLine && lineBuf) {
        const clean = sanitizeProgressText(lineBuf);
        if (clean) onLine(clean);
        lineBuf = '';
      }
      const decoded = decode();
      const error = spawnError || streamError;
      finish({
        code: timedOut || error ? -1 : code ?? 1,
        stdout: decoded.stdout,
        stderr: timedOut ? 'git command timed out' : error ? error.message : decoded.stderr,
        missing: Boolean(spawnError?.code === 'ENOENT'),
        timedOut,
        truncated,
      });
    });
  });
}

/**
 * The single git spawn primitive.
 *
 * Read memoization is deliberately *explicit*: `git.js` threads a read
 * context's `run` seam through the helpers of one refresh. Because no helper
 * resolves a cache implicitly, a write can never be answered from memory and a
 * stale context cannot leak into an unrelated call chain.
 */
/**
 * Well-known Git for Windows install dirs probed when PATH resolution fails.
 * A long-lived parent (Explorer, terminal) keeps the PATH snapshot it started
 * with, so Git installed mid-session stays invisible to spawned children even
 * though it exists on disk.
 */
function gitProbeCandidates() {
  const roots = [process.env.ProgramFiles, process.env['ProgramFiles(x86)']]
    .filter(Boolean)
    .map((dir) => [dir]);
  if (process.env.LOCALAPPDATA) roots.push([process.env.LOCALAPPDATA, 'Programs']);
  return roots.map((parts) => path.join(...parts, 'Git', 'cmd', 'git.exe'));
}

/** Absolute git path confirmed by a fallback probe; null until one hits. */
let probedGitExe = null;

/**
 * Probe the well-known Git install dirs after PATH spawn failed. Returns the
 * cached/absolute path on success, null when none exist.
 */
function probeGitExecutable() {
  if (probedGitExe) return probedGitExe;
  for (const candidate of gitProbeCandidates()) {
    if (fs.existsSync(candidate)) {
      probedGitExe = candidate;
      return candidate;
    }
  }
  return null;
}

/** Test seam: drop the cached fallback path so spawn counting stays clean. */
function resetGitExecutableProbe() {
  probedGitExe = null;
}

const NULL_HOOKS_PATH = process.platform === 'win32' ? 'NUL' : '/dev/null';

const BASE_SAFE_GIT_ARGS = Object.freeze([
  '-c', 'core.fsmonitor=false',
  '-c', 'diff.external=',
  '-c', 'core.sshCommand=false',
  '-c', `core.hooksPath=${NULL_HOOKS_PATH}`,
  '-c', 'filter.lfs.smudge=',
  '-c', 'filter.lfs.clean=',
  '-c', 'filter.lfs.process=',
  '-c', 'filter.lfs.required=false',
]);

const NON_DRIVER_SUBCOMMANDS = new Set([
  'check-ref-format',
  'config',
  'rev-parse',
  'symbolic-ref',
]);

const UNTRUSTED_DRIVER_CONFIG_PATTERN = '^(filter\\..+\\.(clean|smudge|process|required)|diff\\..+\\.(textconv|command))$';

function baseSafeGitArgs() {
  return [...BASE_SAFE_GIT_ARGS];
}

function gitSubcommand(args) {
  if (!Array.isArray(args)) return '';
  for (let i = 0; i < args.length; i++) {
    const token = String(args[i] ?? '');
    if (!token) continue;
    if (token === '--') return '';
    if (token === '-c' || token === '-C' || token === '--git-dir' || token === '--work-tree' || token === '--namespace' || token === '--config-env') {
      i++;
      continue;
    }
    if (token.startsWith('-')) continue;
    return token;
  }
  return '';
}

async function runGitRaw(cwd, args, limits) {
  const result = await run(probedGitExe || 'git', args, cwd, limits);
  if (!result.missing) return describeWindowsWorktreeFailure(cwd, result);
  probedGitExe = null; // PATH spawn failed or a cached fallback path vanished
  const fallback = probeGitExecutable();
  if (!fallback) return result;
  return describeWindowsWorktreeFailure(cwd, await run(fallback, args, cwd, limits), fs.existsSync(fallback));
}

async function untrustedDriverOverrideArgs(cwd, args, limits) {
  const subcommand = gitSubcommand(args);
  if (!subcommand || NON_DRIVER_SUBCOMMANDS.has(subcommand)) return [];
  const probeLimits = limits ? { timeoutMs: limits.timeoutMs, env: limits.env } : undefined;
  const listed = await runGitRaw(
    cwd,
    [...BASE_SAFE_GIT_ARGS, 'config', '--name-only', '--get-regexp', UNTRUSTED_DRIVER_CONFIG_PATTERN],
    probeLimits,
  );
  if (listed.code !== 0 || listed.truncated || !listed.stdout) return [];
  const overrides = [];
  const seen = new Set();
  for (const raw of listed.stdout.split(/\r?\n/)) {
    const key = raw.trim();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    overrides.push('-c', key.toLowerCase().endsWith('.required') ? `${key}=false` : `${key}=`);
  }
  return overrides;
}

async function runGitUncached(cwd, args, limits) {
  const callerArgs = Array.isArray(args) ? args : [];
  const driverOverrides = await untrustedDriverOverrideArgs(cwd, callerArgs, limits);
  const safeArgs = [...BASE_SAFE_GIT_ARGS, ...driverOverrides, ...callerArgs];
  return runGitRaw(cwd, safeArgs, limits);
}

// Git for Windows' mingw_getcwd expands junctions and short names into a fixed
// MAX_PATH buffer in affected versions. Diagnose only an actual failure: a
// newer Git/Node capable of long working directories must remain usable.
function describeWindowsWorktreeFailure(cwd, result, executableExists = false) {
  if (result.code === 0 || process.platform !== 'win32' || typeof cwd !== 'string') return result;
  let physical;
  try { physical = fs.realpathSync.native(cwd); } catch { return result; }
  if (physical.startsWith('\\\\?\\UNC\\')) physical = '\\\\' + physical.slice(8);
  else if (physical.startsWith('\\\\?\\')) physical = physical.slice(4);
  if (physical.length < 260 || !(result.missing && executableExists || /filename too long/i.test(result.stderr || ''))) return result;
  return { ...result, missing: false, unsupportedPath: true,
    stderr: '当前 Git 运行环境无法访问这个过长的实际工作目录；请保留现有目录与创建回执，使用支持该路径的 Git 运行环境后继续。' };
}

function runGit(cwd, args, limits) {
  return runGitUncached(cwd, args, limits);
}

function isCrlfAdviceLine(line) {
  return /LF will be replaced by CRLF|CRLF will be replaced by LF|warning: in the working copy of /i.test(line);
}

function isGitAdviceLine(line) {
  return isCrlfAdviceLine(line) || /^hint:/i.test(line);
}

/**
 * Build the IPC failure dump from a git child.
 * Drops autocrlf warnings. Keeps `hint:` and every other retained line so the
 * titlebar error card can headline one line and expand the rest.
 * @param {{ stderr?: string, stdout?: string }} result
 * @param {string} fallback
 * @returns {string}
 */
function gitFailureMessage(result, fallback) {
  const lines = `${result.stderr || ''}\n${result.stdout || ''}`
    .split(/\r?\n/)
    .map((item) => item.trim())
    .filter(Boolean)
    .filter((line) => !isCrlfAdviceLine(line));
  return lines.length > 0 ? lines.join('\n') : fallback;
}

function sanitizeProgressText(line) {
  const clean = String(line || '').replace(/\u001B\[[0-9;]*[A-Za-z]/g, '').trim();
  if (!clean || isGitAdviceLine(clean)) return '';
  return clean.length > 500 ? `${clean.slice(0, 499)}…` : clean;
}

function inferHookName(line) {
  if (/pre-push/i.test(line)) return 'pre-push';
  if (/pre-commit|lefthook|husky/i.test(line)) return 'pre-commit';
  return null;
}

function fail(message) {
  return { ok: false, message };
}

function ok(extra = {}) {
  return { ok: true, ...extra };
}

/** Ref names git accepts on the command line; blocks option-like and traversal-ish values. */
const REF_NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._/-]*$/;

function safeRefName(ref) {
  const name = String(ref || '').trim();
  if (!name || !REF_NAME_PATTERN.test(name)) return null;
  if (name.includes('..') || name.endsWith('.lock') || name.endsWith('/')) return null;
  return name;
}

module.exports = {
  killProcessTree,
  setWorkspaceAuthority,
  resolveAuthorizedCwd,
  asCwd,
  resolveInsideWorkspace,
  isPathInside,
  GIT_TIMEOUT_MS,
  COMMIT_TIMEOUT_MS,
  FETCH_TIMEOUT_MS,
  GH_TIMEOUT_MS,
  GIT_MAX_OUTPUT_BYTES,
  PREPARED_COMMIT_PATCH_MAX_OUTPUT_BYTES,
  RANGE_DIFF_PATCH_MAX_OUTPUT_BYTES,
  OUTPUT_TRUNCATED_MARKER,
  withTruncationMarker,
  gitChildEnv,
  baseSafeGitArgs,
  probeGitExecutable,
  resetGitExecutableProbe,
  run,
  runGit,
  runGitUncached,
  describeWindowsWorktreeFailure,
  isGitAdviceLine,
  gitFailureMessage,
  sanitizeProgressText,
  inferHookName,
  fail,
  ok,
  REF_NAME_PATTERN,
  safeRefName,
};
